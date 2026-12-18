package dataview

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// refPickerRows is how many rows of the referenced table the picker
// lists at a time.
const refPickerRows = 200

// refPicker chooses the value of a foreign key's cell among the rows of
// the table it points at, which it shows by their key and first columns.
type refPicker struct {
	open     *ui.Signal[bool]
	v        *Viewer
	fk       db.ForeignKey
	row, col int // the cell

	search   *ui.Signal[string]
	searched string
	// columns are the referenced table's, read first; cols and rows those
	// listed, the key first.
	columns []db.Column
	cols    []string
	masked  []bool // the listed columns whose values are hidden
	rows    [][]any
	loading bool
	err     string
	sel     *ui.Signal[int]
	ver     *ui.Signal[uint64]
}

func (p *refPicker) bump() { p.ver.Set(p.ver.Peek() + 1) }

// refOf is the foreign key of one column a column of the rows is, if any.
func (v *Viewer) refOf(col int) (db.ForeignKey, bool) {
	name := v.tableName(col)
	for _, fk := range v.fks {
		if len(fk.Columns) == 1 && fk.Columns[0] == name && len(fk.RefColumns) == 1 {
			return fk, true
		}
	}
	return db.ForeignKey{}, false
}

// pickRef opens the picker on the chosen cell, when it is a foreign key's
// the grid may change.
func (v *Viewer) pickRef() {
	order := v.grid.ViewOrder(&v.src)
	selRow := v.grid.SelRow()
	if selRow < 0 || selRow >= len(order) {
		return
	}
	row, col := order[selRow], v.grid.selCol()
	if fk, ok := v.refOf(col); ok && v.grid.edits != nil && v.grid.columnReadOnly(col) == "" {
		v.openRefPicker(row, col, fk)
	}
}

func (v *Viewer) openRefPicker(row, col int, fk db.ForeignKey) {
	p := &refPicker{
		open:    ui.NewSignal(true),
		v:       v,
		fk:      fk,
		row:     row,
		col:     col,
		search:  ui.NewSignal(""),
		loading: true,
		sel:     ui.NewSignal(0),
		ver:     ui.NewSignal[uint64](0),
	}
	v.a.Dialogs().refPicker.set(p)
	schema := cmp.Or(fk.RefSchema, v.source.Table.Schema)
	poolOf := v.source.Conn.PoolFor(v.source.Database)
	host.BackgroundResetOnPanic(v.a, func() {
		p.loading = false
		p.bump()
	}, func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		d, err := poolOf(ctx)
		var cols []db.Column
		if err == nil {
			cols, err = d.Dialect.Columns(ctx, d.Catalog(), schema, fk.RefTable)
		}
		return func() {
			if err != nil {
				p.loading, p.err = false, err.Error()
				p.bump()
				return
			}
			p.columns = cols
			p.query()
		}
	})
}

// query lists the rows whose key starts with the search, or whose shown
// text columns hold it, ordered by key.
func (p *refPicker) query() {
	v := p.v
	d, e := v.dialect(), v.source.Conn.Config.Engine
	key := p.fk.RefColumns[0]
	p.cols = []string{key}
	var texts []string
	for _, c := range p.columns {
		if c.Name != key && len(p.cols) < 4 {
			p.cols = append(p.cols, c.Name)
			if textType(c.Type) {
				texts = append(texts, c.Name)
			}
		}
	}
	schema := cmp.Or(p.fk.RefSchema, v.source.Table.Schema)
	p.masked = MaskedColumns(v.source.Conn, schema, p.fk.RefTable, p.cols, v.a.Settings().ShowSensitive)
	q := "SELECT " + db.QuoteNames(d, p.cols) + " FROM " + db.QualifiedName(d, schema, p.fk.RefTable)
	search := strings.TrimSpace(p.search.Peek())
	if search != "" {
		conds := []string{db.LikeSQL(e, d.Quote(key), "", search, "%", false)}
		for _, t := range texts {
			conds = append(conds, db.LikeSQL(e, d.Quote(t), "%", search, "%", false))
		}
		q += " WHERE " + strings.Join(conds, " OR ")
	}
	q = db.LimitSQL(e, q+" ORDER BY "+d.Quote(key), " ", refPickerRows)
	p.loading, p.searched = true, search
	p.bump()
	v.queryRows(q, nil, refPickerRows, func(_ []string, rows [][]any, err error) {
		p.loading, p.rows, p.err = false, rows, ""
		p.sel.Set(0)
		if err != nil {
			p.err = err.Error()
		}
		p.bump()
	})
}

// textType reports whether a column's type holds text, which the picker
// searches.
func textType(typ string) bool {
	t := strings.ToLower(typ)
	return slices.ContainsFunc([]string{"char", "text", "string", "clob", "name"}, func(s string) bool { return strings.Contains(t, s) })
}

// choose puts a row's key in the cell.
func (p *refPicker) choose(i int) {
	if i < 0 || i >= len(p.rows) {
		return
	}
	v := p.v
	var value any
	if k := p.rows[i][0]; k != nil {
		value = db.Typed(db.Display(k))
	}
	v.grid.setValue(&v.src, p.row, p.col, value)
	p.open.Set(false)
}

func refPickerView(a Host, p *refPicker) {
	widgets.Dialog(p.open, widgets.DialogLarge, func(panel ui.Element) {
		panel.Style(style.Height(520)).Label("Choose a value")
		var list *ui.ListElement[int, int]
		widgets.DialogHeader(func() {
			widgets.DialogTitle(p.v.src.Cols[p.col].Name+" → "+p.fk.RefTable).Style(style.SingleLine(true), style.Shrink(1))
			in := widgets.SearchBox(p.search, "Search the key or the text, then Enter", 0)
			in.AutoFocus().Style(style.Grow(1))
			widgets.ListKeys(in, p.sel, func() int { return len(p.rows) }, func(i int) {
				if list != nil && list.Valid() {
					list.ScrollTo(i, 0)
				}
			}, 0, func() {
				if strings.TrimSpace(p.search.Peek()) != p.searched {
					p.query()
				} else {
					p.choose(p.sel.Peek())
				}
			})
		})
		ui.Show(func() bool { p.ver.Get(); return p.err != "" }, func() {
			ui.Text(func() string { p.ver.Get(); return p.err }).Style(style.TextColor(style.Palette.Danger), style.Padding(widgets.Space(widgets.SpaceMD), widgets.DialogPad)).Selectable()
		})
		ui.DynamicOn(p.ver.Get, func(uint64) {
			ui.Row().Style(style.Padding(widgets.PadBarY, widgets.DialogPad), style.Gap(widgets.Space(widgets.SpaceMD)), style.NoShrink(true), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 1, 0)).Children(func() {
				for i, name := range p.cols {
					t := ui.Text(name).Style(widgets.FontSize(widgets.TextSmall), style.FontWeight(style.Bold), style.TextColor(widgets.MutedColor()), style.SingleLine(true))
					if i == 0 {
						t.Style(style.Width(140))
					} else {
						t.Style(style.Grow(1), style.Shrink(1))
					}
				}
			})
		})
		items := func() []int {
			p.ver.Get()
			out := make([]int, len(p.rows))
			for i := range out {
				out[i] = i
			}
			return out
		}
		widgets.ChosenRows(func() {
			list = ui.List(items, func(i int) int { return i }, func(i int, _ ui.ListRow) {
				if i >= len(p.rows) {
					return
				}
				ui.Row().Style(style.Padding(widgets.Space(widgets.SpaceXS), widgets.DialogPad), style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
					for j, v := range p.rows[i] {
						text := cellText(db.Display(v), 80)
						switch {
						case v == nil:
							text = "NULL"
						case j < len(p.masked) && p.masked[j]:
							text = MaskedText
						}
						t := ui.Text(text).Style(style.SingleLine(true))
						if j == 0 {
							t.Style(style.Font(widgets.MonoFont), style.Width(140))
						} else {
							t.Style(style.Grow(1), style.Shrink(1), style.TextColor(widgets.MutedColor()))
						}
					}
				})
			}).Select(p.sel).OnActivate(func(i int) {
				p.choose(i)
			})
			list.Dividers(style.Rule{Width: 1, Color: style.Palette.Border}).Style(style.Grow(1)).Label("Rows")
			ui.Show(func() bool { p.ver.Get(); return !p.loading && len(p.rows) == 0 && p.err == "" }, func() {
				ui.Text("No rows match.").Style(style.TextColor(widgets.MutedColor()), style.Padding(widgets.Pad(widgets.SpaceLG)))
			})
		})
		widgets.DialogActions(func() {
			note := "The first " + strconv.Itoa(refPickerRows) + " rows by key are listed."
			ui.Text(note).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.Grow(1))
			ui.Button("Cancel").OnClick(func() {
				p.open.Set(false)
			})
			widgets.OnClick(ui.PrimaryButton("Choose"), func() string {
				p.ver.Get()
				s := p.sel.Get()
				return widgets.When(s < 0 || s >= len(p.rows), "Choose a row first")
			}, func() {
				p.choose(p.sel.Peek())
			})
		})
	})
}
