// Package querybuilder is the visual SELECT query builder dialog: it picks
// tables, joins, columns, aggregates, conditions, ordering and limits and
// writes the SQL to copy or open in an editor.
package querybuilder

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Dialog builds a SELECT from tables, columns, conditions and an order
// chosen rather than typed.
type Dialog struct {
	open     *ui.Signal[bool]
	conn     *connection.Conn
	database string
	tables   []*qbTable
	columns  []*qbColumn
	conds    []*qbCond
	any      *ui.Signal[int]
	sorts    []*qbSort
	limit    *ui.Signal[string]
	distinct *ui.Signal[bool]

	schemaTables []db.Object        // the first table's schema's, for a join chosen by hand
	add          *ui.Signal[string] // the candidate chosen to join
	colKeys      widgets.RowKeys
	condKeys     widgets.RowKeys
	sortKeys     widgets.RowKeys
	dismiss      widgets.DismissGuard

	tablesVer *ui.Signal[uint64]
	colsVer   *ui.Signal[uint64]
	condsVer  *ui.Signal[uint64]
	sortsVer  *ui.Signal[uint64]
}

// OpenSignal returns the signal controlling whether the dialog is open.
func (b *Dialog) OpenSignal() *ui.Signal[bool] {
	if b.open == nil {
		b.open = ui.NewSignal(true)
	}
	return b.open
}

// inputs are what the user chose in the builder (widgets.DismissGuard):
// its tables and their columns chosen, as read, and the rest.
func (b *Dialog) inputs() any {
	type table struct {
		schema, name, alias string
		chosen              []string
		left                int
		on                  []qbOn
	}
	type column struct {
		label, agg string
	}
	type sort struct {
		label string
		desc  int
	}
	tables := make([]table, len(b.tables))
	for i, t := range b.tables {
		var chosen []string
		for k, on := range t.chosen {
			if on.Peek() {
				chosen = append(chosen, t.cols[k].Name)
			}
		}
		var ons []qbOn
		if len(t.on) > 0 {
			ons = make([]qbOn, len(t.on))
			for k, o := range t.on {
				ons[k] = o.pair(false)
			}
		}
		tables[i] = table{t.schema, t.name, t.alias, chosen, readSig(t.left, false), ons}
	}
	cols := make([]column, len(b.columns))
	for i, col := range b.columns {
		cols[i] = column{col.label, readSig(col.agg, false)}
	}
	conds := make([]dataview.FilterCond, len(b.conds))
	for i, bc := range b.conds {
		conds[i] = bc.filterCond(false)
	}
	sorts := make([]sort, len(b.sorts))
	for i, s := range b.sorts {
		sorts[i] = sort{readSig(s.label, false), readSig(s.desc, false)}
	}
	return struct {
		tables   []table
		columns  []column
		conds    []dataview.FilterCond
		any      int
		sorts    []sort
		limit    string
		distinct bool
	}{tables, cols, conds, readSig(b.any, false), sorts, readSig(b.limit, false), readSig(b.distinct, false)}
}

// Open builds a query of a table, which can then join others.
func Open(a host.Base, cn *connection.Conn, database string, obj db.Object) *Dialog {
	b := &Dialog{
		open:      ui.NewSignal(true),
		conn:      cn,
		database:  database,
		any:       ui.NewSignal(0),
		limit:     ui.NewSignal("100"),
		distinct:  ui.NewSignal(false),
		add:       ui.NewSignal(""),
		tablesVer: ui.NewSignal[uint64](0),
		colsVer:   ui.NewSignal[uint64](0),
		condsVer:  ui.NewSignal[uint64](0),
		sortsVer:  ui.NewSignal[uint64](0),
	}
	b.addTable(a, obj.Schema, obj.Name, nil)
	poolOf := cn.PoolFor(database)
	a.Background(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		d, err := poolOf(ctx)
		var objs []db.Object
		if err == nil {
			objs, err = d.Dialect.Objects(ctx, d.Catalog(), obj.Schema)
		}
		return func() {
			if err == nil {
				// Tables first, then views: both join.
				b.schemaTables = append(connection.SortedObjects(objs, false), connection.SortedObjects(objs, true)...)
				bumpVer(b.tablesVer)
			}
		}
	})
	return b
}

// addTable adds a table, joined by on, and reads its columns and keys.
func (b *Dialog) addTable(a host.Base, schema, name string, on []qbOn) {
	t := &qbTable{
		schema:  schema,
		name:    name,
		alias:   b.aliasFor(name),
		loading: true,
		left:    ui.NewSignal(0),
	}
	for _, o := range on {
		t.addOn(o)
	}
	b.tables = append(b.tables, t)
	bumpVer(b.tablesVer)
	poolOf := b.conn.PoolFor(b.database)
	host.BackgroundResetOnPanic(a, func() {
		t.loading = false
		bumpVer(b.tablesVer)
	}, func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		d, err := poolOf(ctx)
		var cols []db.Column
		var fks []db.ForeignKey
		var refs []db.Reference
		var fkErr, refErr error
		if err == nil {
			cols, err = d.Dialect.Columns(ctx, d.Catalog(), schema, name)
		}
		if err == nil {
			fks, fkErr = d.Dialect.ForeignKeys(ctx, d.Catalog(), schema, name)
			refs, refErr = d.Dialect.ReferencedBy(ctx, d.Catalog(), schema, name)
		}
		return func() {
			t.loading = false
			if err != nil {
				t.err = err.Error()
				bumpVer(b.tablesVer)
				return
			}
			chosen := make([]*ui.Signal[bool], len(cols))
			for i := range chosen {
				chosen[i] = ui.NewSignal(false)
			}
			t.cols, t.fks, t.refs, t.chosen = cols, fks, refs, chosen
			if fe := cmp.Or(fkErr, refErr); fe != nil {
				t.fkErr = fe.Error()
			}
			if others := b.labels(t); len(t.on) == 0 && len(b.tables) > 1 && len(cols) > 0 && len(others) > 0 {
				// Joined by hand: on its first column, to be chosen.
				t.addOn(qbOn{column: cols[0].Name, other: others[0]})
			}
			bumpVer(b.tablesVer)
		}
	})
}

type sqlPreview struct {
	sql string
	err string
}

// View mounts the query builder modal.
func (b *Dialog) View(a host.Base) {
	c := ui.Current()
	winSize := c.Size()
	muted := widgets.MutedColor()
	open := b.OpenSignal()

	preview := ui.NewMemo(func() sqlPreview {
		a.TrackConn(b.conn)
		sql, err := b.sqlTracked(true)
		if err != nil {
			return sqlPreview{err: err.Error()}
		}
		return sqlPreview{sql: sql}
	})
	allCols := ui.NewMemoFunc(func() []string {
		readVer(b.tablesVer)
		return b.labels(nil)
	}, slices.Equal)
	sortChoices := ui.NewMemoFunc(func() []string {
		a.TrackConn(b.conn)
		return b.sortChoicesTracked(true)
	}, slices.Equal)

	type sortState struct {
		loading bool
		choices []string
	}
	ui.WatchFunc(func() sortState {
		readVer(b.tablesVer)
		return sortState{
			loading: slices.ContainsFunc(b.tables, func(t *qbTable) bool { return t.loading }),
			choices: sortChoices.Get(),
		}
	}, func(st, _ sortState) {
		if !st.loading {
			b.pruneSorts(st.choices)
		}
	}, func(x, y sortState) bool {
		return x.loading == y.loading && slices.Equal(x.choices, y.choices)
	})

	whyNot := func() string {
		if e := preview.Get().err; e != "" {
			return widgets.FirstLine(e)
		}
		return ""
	}
	closeDialog := func() {
		b.dismiss.AllowClose()
		open.Set(false)
	}

	widgets.Modal(open, widgets.DialogWide, func() {
		// A height of its own, for its sections to scroll in.
		ui.Column().Style(
			style.Height(func() float32 { return min(winSize.Get().Height-60, 860) }),
			style.Gap(widgets.Space(widgets.SpaceSM)),
		).Children(func() {
			widgets.DialogTitle("Build a Query · " + b.conn.Config.Name)
			ui.ScrollView().Style(style.Grow(1)).Children(func() {
				ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceXS)), style.PaddingBottom(widgets.Space(widgets.SpaceSM))).Children(func() {
					ui.Fieldset("Tables", func() {
						b.tablesView(a)
					}).Style(style.Gap(widgets.Space(widgets.SpaceXS)))
					ui.Fieldset("Columns", func() {
						b.columnsView()
					}).Style(style.Gap(widgets.Space(widgets.SpaceXS)))
					ui.Fieldset("Rows where", func() {
						b.condsView(allCols)
					}).Style(style.Gap(widgets.Space(widgets.SpaceXS)))
					ui.Fieldset("Order and limit", func() {
						b.orderView(sortChoices)
					}).Style(style.Gap(widgets.Space(widgets.SpaceXS)))
				})
			})
			ui.ScrollView().Style(
				style.MaxHeight(180),
				style.Radius(widgets.RadiusMedium),
				style.Background(widgets.EditorBgColor()),
				style.BorderWidth(1),
				style.BorderColor(style.Palette.Border),
			).Children(func() {
				ui.Show(
					func() bool { return preview.Get().err != "" },
					func() {
						ui.Text(func() string { return widgets.Sentence(preview.Get().err) }).Style(
							widgets.FontSize(widgets.TextBody),
							style.TextColor(muted),
							style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)),
						)
					},
					func() {
						ui.Text(func() string { return preview.Get().sql }).Style(
							style.Font(widgets.MonoFont),
							widgets.FontSize(widgets.TextSmall),
							style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)),
						).Selectable()
					},
				)
			})
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
				ui.Spacer()
				ui.Button("Cancel").OnClick(func() { open.Set(false) })
				widgets.OnClick(ui.Button("Copy SQL"), whyNot, func() {
					a.WriteClipboard(preview.Peek().sql)
				})
				widgets.OnConfirmUnless(ui.PrimaryButton("Open in Editor"), whyNot, func() {
					a.NewQueryTab(b.conn, b.database, preview.Peek().sql+";\n")
					closeDialog()
				})
			})
		})
	})
	b.dismiss.Keep(open, b.inputs, nil)
}

func (b *Dialog) tablesView(a host.Base) {
	muted := widgets.MutedColor()
	ui.DynamicOn(b.tablesVer.Get, func(uint64) {
		for i, t := range b.tables {
			i, t := i, t
			ui.Column().Key(fmt.Sprintf("qb-table-%p", t)).Style(style.Gap(widgets.Space(widgets.SpaceXS))).Children(func() {
				ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
					ui.Text(t.alias).Style(style.Font(widgets.MonoFont), style.FontWeight(style.Bold))
					ui.Text(t.schema+"."+t.name).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(muted))
					if t.err != "" {
						widgets.FormError(t.err).Style(style.Shrink(1))
					}
					if t.fkErr != "" {
						ui.Text("Couldn't read foreign keys").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(muted)).Tooltip(t.fkErr)
					}
					if i == 0 {
						return
					}
					ui.Segmented(t.left, "Join", "Left Join").Label("Join of " + t.alias)
					ui.Spacer()
					widgets.IconButton(widgets.IconX, "Remove "+t.alias).OnClick(func() {
						b.removeTable(t)
					})
				})
				if i == 0 {
					return
				}
				names := lists.Map(t.cols, func(col db.Column) string { return col.Name })
				others := b.labels(t)
				for k, on := range t.on {
					k, on := k, on
					ui.Row().Key(t.onKeys.Key("on-", k)).Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center), style.Padding(widgets.Pad(0, widgets.SpaceXXL))).Children(func() {
						if k == 0 {
							ui.Text("on").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(muted), style.Width(28))
						} else {
							ui.Text("and").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(muted), style.Width(28))
						}
						ui.Text(t.alias+".").Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall))
						ui.Select(on.column, names).Style(style.Width(180)).Label("Column of " + t.alias)
						ui.Text("=").Style(style.TextColor(muted))
						ui.Select(on.other, others).Style(style.Width(240)).Label("Column it equals")
						widgets.OnClick(
							widgets.IconButton(widgets.IconX, "Remove the condition"),
							widgets.When(len(t.on) == 1, "A join keeps one condition"),
							func() {
								t.removeOn(on)
								bumpVer(b.tablesVer)
							},
						)
					})
				}
				if len(names) > 0 && len(others) > 0 {
					ui.Link("and on another column", "").Style(widgets.FontSize(widgets.TextSmall)).OnClick(func() {
						t.addOn(qbOn{column: names[0], other: others[0]})
						bumpVer(b.tablesVer)
					})
				}
			})
		}
	})

	candsMemo := ui.NewMemoFunc(func() []qbCandidate {
		readVer(b.tablesVer)
		return b.candidates()
	}, func(x, y []qbCandidate) bool {
		if len(x) != len(y) {
			return false
		}
		for i := range x {
			if x[i].label != y[i].label || x[i].schema != y[i].schema || x[i].name != y[i].name || !slices.Equal(x[i].on, y[i].on) {
				return false
			}
		}
		return true
	})
	candLabels := ui.NewMemoFunc(func() []string {
		return lists.Map(candsMemo.Get(), func(cand qbCandidate) string { return cand.label })
	}, slices.Equal)
	ui.WatchFunc(candLabels.Get, func(labels, _ []string) {
		if len(labels) > 0 && !slices.Contains(labels, b.add.Peek()) {
			b.add.Set(labels[0])
		}
	}, slices.Equal)
	ui.Show(func() bool { return len(candLabels.Get()) > 0 }, func() {
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
			ui.Select(b.add, candLabels).Style(style.Width(520), style.Shrink(1), style.MinWidth(0)).Label("Table to join")
			ui.Button("Join").OnClick(func() {
				cands := candsMemo.Peek()
				labels := candLabels.Peek()
				if idx := slices.Index(labels, b.add.Peek()); idx >= 0 {
					cand := cands[idx]
					b.addTable(a, cand.schema, cand.name, cand.on)
				}
			})
		})
	})
}

func (b *Dialog) columnsView() {
	muted := widgets.MutedColor()
	ui.DynamicOn(b.tablesVer.Get, func(uint64) {
		for _, t := range b.tables {
			t := t
			ui.Row().Key(fmt.Sprintf("qb-cols-%p", t)).Style(style.Gap(widgets.Space(widgets.SpaceMD)), style.Wrap(true), style.Align(style.Center)).Children(func() {
				ui.Text(t.alias).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.TextColor(muted), style.Width(120))
				for k, col := range t.cols {
					k, label := k, t.alias+"."+col.Name
					ui.Checkbox(t.chosen[k], col.Name).OnChange(func() {
						b.setChosen(label, t.chosen[k].Peek())
					})
				}
			})
		}
	})
	ui.DynamicOn(b.colsVer.Get, func(uint64) {
		if len(b.columns) == 0 {
			ui.Text("None chosen: every column, *.").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(muted))
			return
		}
		for i, col := range b.columns {
			col := col
			ui.Row().Key(b.colKeys.Key("qb-col-", i)).Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
				ui.Text(col.label).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody), style.Width(260), style.SingleLine(true))
				ui.SelectNamed(col.agg, aggregates, func(v string) string {
					return cmp.Or(v, noAggregate)
				}).Style(style.Width(160)).Label("Aggregate of " + col.label)
				widgets.IconButton(widgets.IconX, "Remove "+col.label).OnClick(func() {
					b.unchoose(col.label)
				})
			})
		}
	})
	ui.Show(func() bool {
		readVer(b.colsVer)
		return slices.ContainsFunc(b.columns, func(col *qbColumn) bool { return readSig(col.agg, true) != "" })
	}, func() {
		ui.Text("With an aggregate, the rows are grouped by the other columns.").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(muted))
	})
}

func (b *Dialog) condsView(allCols *ui.Memo[[]string]) {
	muted := widgets.MutedColor()
	ops := dataview.FilterOpLabels()
	ui.DynamicOn(b.condsVer.Get, func(uint64) {
		for i, bc := range b.conds {
			bc := bc
			ui.Row().Key(b.condKeys.Key("qb-cond-", i)).Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center), style.Wrap(true)).Children(func() {
				ui.Select(bc.column, allCols).Style(style.Width(260), style.Shrink(1), style.MinWidth(0)).Label("Column")
				ui.Select(bc.op, ops).Style(style.Width(150), style.Shrink(1), style.MinWidth(0)).Label("Operator")
				opInfo := func() dataview.FilterOp {
					lbl := bc.op.Get()
					if idx := slices.IndexFunc(dataview.FilterOps, func(o dataview.FilterOp) bool { return o.Label == lbl }); idx >= 0 {
						return dataview.FilterOps[idx]
					}
					return dataview.FilterOps[0]
				}
				ui.Show(func() bool { return opInfo().Values > 0 }, func() {
					ui.TextInput(bc.value).Placeholder(func() string {
						if opInfo().Op == "in" {
							return "a, b, c"
						}
						return "value"
					}).Style(style.Font(widgets.MonoFont), style.Width(200), style.Shrink(1), style.MinWidth(0)).Label("Value")
				})
				ui.Show(func() bool { return opInfo().Values == 2 }, func() {
					ui.Text("and").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(muted))
					ui.TextInput(bc.to).Placeholder("value").Style(style.Font(widgets.MonoFont), style.Width(200), style.Shrink(1), style.MinWidth(0)).Label("Second value")
				})
				widgets.IconButton(widgets.IconX, "Remove the condition").OnClick(func() {
					b.removeCond(bc)
				})
			})
		}
	})
	ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
		ui.Show(func() bool { return len(allCols.Get()) > 0 }, func() {
			widgets.ToolButton(widgets.IconPlus, "Condition", "Add a condition").OnClick(func() {
				if cols := allCols.Peek(); len(cols) > 0 {
					b.addCond(dataview.FilterCond{Column: cols[0], Op: dataview.FilterOps[0].Label})
				}
			})
		})
		ui.Show(func() bool {
			readVer(b.condsVer)
			return len(b.conds) > 1
		}, func() {
			ui.Segmented(b.any, "All", "Any").Label("Rows meeting")
		})
	})
}

func (b *Dialog) orderView(sortChoices *ui.Memo[[]string]) {
	muted := widgets.MutedColor()
	ui.DynamicOn(b.sortsVer.Get, func(uint64) {
		for i, s := range b.sorts {
			s := s
			ui.Row().Key(b.sortKeys.Key("qb-sort-", i)).Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
				ui.Select(s.label, sortChoices).Style(style.Width(260)).Label("Sorted by")
				ui.Segmented(s.desc, "Ascending", "Descending").Label("Direction")
				widgets.IconButton(widgets.IconX, "Remove the order").OnClick(func() {
					b.removeSort(s)
				})
			})
		}
	})
	ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceMD)), style.Align(style.Center)).Children(func() {
		ui.Show(func() bool { return len(sortChoices.Get()) > 0 }, func() {
			widgets.ToolButton(widgets.IconPlus, "Order", "Sort the rows by a column").OnClick(func() {
				if choices := sortChoices.Peek(); len(choices) > 0 {
					b.addSort(choices[0], 0)
				}
			})
		})
		ui.Text("Limit").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(muted))
		ui.TextInput(b.limit).Placeholder("none").Style(style.Width(90)).Label("Limit")
		ui.Checkbox(b.distinct, "Distinct rows")
	})
}
