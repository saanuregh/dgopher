package designer

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The widths of the grid's narrow columns, of a box to tick or a button;
// those of text share the rest of the window by their weights.
const (
	designTickWidth = 52
	designDropWidth = 30
)

// columnsView is the table's columns as a grid, a row each, dense as the
// data grid's: a cell is typed in where it is, and the cells of text take
// the window's width between them.
func (d *Designer) columnsView() {
	c := ui.Current()
	gridLine := func() s.Color { return widgets.PaletteFor(c).GridLine }
	gridHeader := func() s.Color { return widgets.PaletteFor(c).GridHeader }
	hoverBg := s.Dynamic(func() s.Attr { return s.Hover(s.Background(widgets.PaletteFor(c).Hover)) })

	keyFixed := d.fixed() != ""
	r, ok := db.SQL(d.engine)
	autoAllowed, keepsComments := ok && r.HasAutoNumbering(), !ok || r.HasComments()
	gridFont := func() float32 {
		d.a.TrackSettings()
		return widgets.ScaleDIP(c.Theme(), d.a.Settings().GridFontSize())
	}
	rowH := func() float32 {
		d.a.TrackSettings()
		return widgets.RowHeight(widgets.ScaleDIP(c.Theme(), d.a.Settings().GridFontSize()))
	}
	// A cell of the grid: of text, sharing the width by weight, or of a
	// fixed width; a line at its right, as the data grid's cells have.
	cell := func(weight, width float32, fn func()) {
		var size s.Attr
		if width > 0 {
			size = s.Of(s.Width(width), s.Justify(s.Center), s.NoShrink(true))
		} else {
			size = s.Of(s.Grow(weight), s.Shrink(1), s.Basis(0), s.MinWidth(60))
		}
		ui.Row().Style(
			s.Height(rowH), s.Align(s.Center),
			s.BorderColor(gridLine), s.BorderWidth(0, 1, 0, 0),
			size,
		).Children(fn)
	}
	header := func(text string, weight, width float32) {
		cell(weight, width, func() {
			ui.Text(text).Style(widgets.FontSize(widgets.TextSmall), s.FontWeight(600), s.TextColor(widgets.MutedColor()), s.SingleLine(true), s.Padding(widgets.Pad(0, widgets.SpaceSM)))
		})
	}
	// Text typed in a cell: the grid's own look, no box of its own; the
	// cell it is in shows the focus.
	text := func(value *ui.Signal[string], placeholder string, label func() string, mono bool) ui.Element {
		in := ui.TextInputBase(value).Placeholder(placeholder).Style(
			s.FontSize(gridFont), s.Width(s.Fill), s.Height(s.Fill), s.Padding(widgets.Pad(widgets.SpaceXXS, widgets.SpaceSM)),
			s.BorderWidth(1), s.BorderColor(s.Transparent),
			s.Focused(s.BorderColor(s.Palette.Focus), s.Radius(widgets.RadiusSmall)),
		).Label(label)
		if mono {
			in.Style(s.Font(widgets.MonoFont))
		}
		return in
	}
	ui.Column().Style(s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(widgets.RadiusMedium), s.Overflow(s.Clip)).Children(func() {
		ui.Row().Style(s.Background(gridHeader), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			header("Name", 3, 0)
			header("Type", 3, 0)
			header("Null", 0, designTickWidth)
			header("Default", 3, 0)
			header("Key", 0, designTickWidth)
			if autoAllowed {
				header("Auto", 0, designTickWidth)
			}
			if keepsComments {
				header("Comment", 4, 0)
			}
			ui.Box().Style(s.Width(designDropWidth))
		})
		var types []string
		if ok {
			types = r.CommonTypes()
		}
		ui.For(d.cols, func(col *columnRow) int { return col.id }, func(col *columnRow) {
			ui.Row().Style(s.BorderColor(gridLine), s.BorderWidth(0, 0, 1, 0), hoverBg).Children(func() {
				cell(3, 0, func() {
					name := text(col.name, "name", func() string { return "Column name" }, true)
					if col.base.Was != "" {
						name.Tooltip(func() string {
							if col.base.Was != col.name.Get() {
								return "Renamed from " + col.base.Was
							}
							return ""
						})
					}
				})
				cell(3, 0, func() {
					typ := ui.Autocomplete(col.typ, types).Style(
						s.Font(widgets.MonoFont), s.FontSize(gridFont), s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0), s.Padding(widgets.Pad(widgets.SpaceXXS, widgets.SpaceSM)),
						s.Background(s.Transparent), s.BorderWidth(1), s.BorderColor(s.Transparent), s.Radius(widgets.RadiusSmall),
						s.Focused(s.BorderColor(s.Palette.Focus)),
					).Label(func() string { return "Type of " + col.name.Get() })
					if col.base.Generated {
						typ.ReadOnly(true)
						widgets.Unavailable(typ, "Generated column type cannot be changed")
					}
				})
				cell(0, designTickWidth, func() {
					nullWhy := func() string {
						return cmp.Or(
							widgets.When(col.primaryKey.Get(), "Primary key columns cannot be NULL"),
							widgets.When(col.base.Generated, "Generated column nullability is set by its expression"),
						)
					}
					ui.Checkbox(col.nullable, "").Label("Null").
						Disabled(func() bool { return nullWhy() != "" }).
						Tooltip(nullWhy)
				})
				cell(3, 0, func() {
					text(col.def, "none", func() string { return "Default of " + col.name.Get() }, true)
				})
				cell(0, designTickWidth, func() {
					pk := ui.Checkbox(col.primaryKey, "").Label("Primary key").Disabled(keyFixed).OnChange(func() {
						if col.primaryKey.Peek() {
							col.nullable.Set(false) // a key holds no NULL
						}
					})
					if keyFixed {
						pk.Tooltip(d.fixed())
					}
				})
				if autoAllowed {
					cell(0, designTickWidth, func() {
						// Whether an existing column numbers its rows changes in SQL.
						auto := ui.Checkbox(col.autoInc, "").Label("Numbers its rows").Disabled(col.base.Was != "")
						if col.base.Was != "" {
							auto.Tooltip("Auto-numbering cannot be changed on an existing column")
						}
					})
				}
				if keepsComments {
					cell(4, 0, func() {
						text(col.comment, "comment", func() string { return "Comment of " + col.name.Get() }, false)
					})
				}
				ui.Row().Style(s.Width(designDropWidth), s.Height(rowH), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					widgets.SmallIconButton(widgets.IconTrash, "Drop").
						Label(func() string { return "Drop " + col.name.Get() }).
						OnClick(func() { deleteRow(d.cols, col) })
				})
			})
		})
	})
	ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Padding(widgets.Pad(widgets.SpaceXS, 0))).Children(func() {
		widgets.ToolButton(widgets.IconPlus, "Add Column", "Add a column at the end").OnClick(func() {
			typ := ""
			if r, ok := db.SQL(d.engine); ok {
				if types := r.CommonTypes(); len(types) > 0 {
					typ = types[0]
				}
			}
			appendRow(d.cols, d.newColumnRow(db.ColumnDesign{
				Name:     fmt.Sprint("column", len(d.cols.Peek())+1),
				Type:     typ,
				Nullable: true,
			}))
		})
	})
	if d.was != nil {
		droppedRow("Columns dropped", d.was.Columns, func(w db.ColumnDesign) bool {
			return slices.ContainsFunc(d.cols.Get(), func(c *columnRow) bool { return c.base.Was == w.Name })
		}, func(w db.ColumnDesign) string { return w.Name }, func(w db.ColumnDesign) {
			appendRow(d.cols, d.newColumnRow(w))
		})
	}
}

type droppedItem[T any] struct {
	idx int
	row T
}

// droppedRow lists what the form dropped of what was read, each with a
// button bringing it back: the rows of was that kept does not report.
func droppedRow[T any](title string, was []T, kept func(T) bool, name func(T) string, restore func(T)) {
	dropped := ui.NewMemoFunc(func() []droppedItem[T] {
		var out []droppedItem[T]
		for i, row := range was {
			if !kept(row) {
				out = append(out, droppedItem[T]{idx: i, row: row})
			}
		}
		return out
	}, func(a, b []droppedItem[T]) bool {
		return slices.EqualFunc(a, b, func(x, y droppedItem[T]) bool { return x.idx == y.idx })
	})
	ui.Show(func() bool { return len(dropped.Get()) > 0 }, func() {
		ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Padding(widgets.Pad(widgets.SpaceSM, 0)), s.Wrap(true)).Children(func() {
			ui.Text(title+":").Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
			ui.For(dropped, func(it droppedItem[T]) int { return it.idx }, func(it droppedItem[T]) {
				ui.Link("Restore "+name(it.row), "").OnClick(func() { restore(it.row) })
			})
		})
	})
}

func (d *Designer) columnNames() []string {
	cols := d.cols.Get()
	out := make([]string, len(cols))
	for i, c := range cols {
		out[i] = c.name.Get()
	}
	return out
}

func (d *Designer) indexesView() {
	if r, ok := db.SQL(d.engine); ok && !r.HasSecondaryIndexes() {
		return
	}
	ui.For(d.indexes, func(ix *indexRow) int { return ix.id }, func(ix *indexRow) {
		ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Center)).Children(func() {
			if ix.base.Read {
				ui.Text(ix.base.Name).Style(s.FontWeight(s.Bold), s.Font(widgets.MonoFont), s.SingleLine(true), s.Shrink(1))
				ui.Text("("+strings.Join(ix.base.Columns, ", ")+")").Style(s.TextColor(widgets.MutedColor()), s.SingleLine(true), s.Grow(1), s.Shrink(1))
				switch {
				case ix.base.Constraint:
					ui.Badge("UNIQUE CONSTRAINT")
				case ix.base.Unique:
					ui.Badge("UNIQUE")
				}
			} else {
				ui.TextInput(ix.name).Label("Index name").Style(s.Font(widgets.MonoFont), s.Width(200))
				ui.TokenField(ix.columns, d.columnNames).Label("Columns of " + ix.name.Peek()).Style(s.Grow(1))
				ui.Checkbox(ix.unique, "Unique")
			}
			drop := func() string { return "Drop " + ix.name.Get() }
			widgets.IconButton(widgets.IconTrash, "Drop").Label(drop).Tooltip(drop).
				OnClick(func() { deleteRow(d.indexes, ix) })
		})
	})
	widgets.ToolButton(widgets.IconPlus, "Add Index", "Add an index of columns").OnClick(func() {
		cur := d.indexes.Peek()
		appendRow(d.indexes, d.newIndexRow(db.IndexDesign{Name: d.freeName("idx", func(n string) bool {
			return slices.ContainsFunc(cur, func(ix *indexRow) bool { return ix.name.Peek() == n })
		})}))
	})
	if d.was != nil {
		droppedRow("Indexes dropped", d.was.Indexes, func(ix db.IndexDesign) bool {
			return slices.ContainsFunc(d.indexes.Get(), func(n *indexRow) bool { return n.base.Read && n.base.Name == ix.Name })
		}, func(ix db.IndexDesign) string { return ix.Name }, func(ix db.IndexDesign) {
			appendRow(d.indexes, d.newIndexRow(ix))
		})
	}
}

// freeName is a name for a new object of the table, ending with suffix,
// that taken does not refuse.
func (d *Designer) freeName(suffix string, taken func(string) bool) string {
	base := d.name.Peek() + "_" + suffix
	name := base
	for n := 2; taken(name); n++ {
		name = fmt.Sprint(base, n)
	}
	return name
}

// actionLabels name the referential actions, the default first.
var actionLabels = []string{"Default", "Restrict", "Cascade", "Set null", "Set default"}

// actionClauses are the actions of actionLabels as SQL, in their order.
var actionClauses = []string{"", "RESTRICT", "CASCADE", "SET NULL", "SET DEFAULT"}

func actionOf(label string) string {
	if i := slices.Index(actionLabels, label); i >= 0 {
		return actionClauses[i]
	}
	return ""
}

func actionLabel(action string) string {
	if i := slices.Index(actionClauses, action); i >= 0 {
		return actionLabels[i]
	}
	return actionLabels[0]
}

func (d *Designer) keysView() {
	fixed := d.fixed()
	if fixed != "" {
		ui.Text(fixed).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
	}
	ui.For(d.fks, func(fk *fkRow) int { return fk.id }, func(fk *fkRow) {
		ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Center), s.Wrap(true)).Children(func() {
			if fk.base.Read {
				ui.Text(fk.base.Name).Style(s.FontWeight(s.Bold), s.Font(widgets.MonoFont), s.SingleLine(true))
				ui.Text(fk.base.Definition).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.SingleLine(true), s.Grow(1), s.Shrink(1))
			} else {
				ui.TextInput(fk.name).Placeholder("name").Label("Foreign key name").Style(s.Font(widgets.MonoFont), s.Width(170))
				ui.TokenField(fk.columns, d.columnNames).Label("Columns").Style(s.Width(180))
				ui.Text("→").Style(s.TextColor(widgets.MutedColor()))
				ui.Autocomplete(fk.refTable, d.tables).Placeholder("table").Label("Table it points at").Style(s.Font(widgets.MonoFont), s.Width(160))
				ui.TokenField(fk.refColumns, func() []string { return d.columns(fk.refTable.Get()) }).Label("Columns it points at").Style(s.Width(160))
				ui.Text("on delete").Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
				ui.Select(fk.onDelete, actionLabels).Label("On delete")
				ui.Text("on update").Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
				ui.Select(fk.onUpdate, actionLabels).Label("On update")
			}
			drop := func() string { return "Drop " + fk.name.Get() }
			widgets.OnClickTip(
				widgets.IconButton(widgets.IconTrash, "Drop").Label(drop),
				drop,
				widgets.When(fk.base.Read, fixed),
				func() { deleteRow(d.fks, fk) },
			)
		})
	})
	if fixed == "" {
		widgets.ToolButton(widgets.IconPlus, "Add Foreign Key", "Point columns at another table's").OnClick(func() {
			cur := d.fks.Peek()
			appendRow(d.fks, d.newFKRow(db.ForeignKeyDesign{RefSchema: d.base.Schema, Name: d.freeName("fkey", func(n string) bool {
				return slices.ContainsFunc(cur, func(fk *fkRow) bool { return fk.name.Peek() == n })
			})}))
		})
	}
	if d.was != nil {
		droppedRow("Foreign keys dropped", d.was.ForeignKeys, func(fk db.ForeignKeyDesign) bool {
			return slices.ContainsFunc(d.fks.Get(), func(n *fkRow) bool { return n.base.Read && n.base.Name == fk.Name })
		}, func(fk db.ForeignKeyDesign) string { return fk.Name }, func(fk db.ForeignKeyDesign) {
			appendRow(d.fks, d.newFKRow(fk))
		})
	}
}

func (d *Designer) checksView() {
	fixed := d.fixed()
	if fixed != "" {
		ui.Text(fixed).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
	}
	ui.For(d.chks, func(ch *checkRow) int { return ch.id }, func(ch *checkRow) {
		ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Center)).Children(func() {
			if ch.base.Read {
				name := cmp.Or(ch.base.Name, "unnamed")
				ui.Text(name).Style(s.FontWeight(s.Bold), s.Font(widgets.MonoFont), s.SingleLine(true))
				ui.Text(ch.base.Expression).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.SingleLine(true), s.Grow(1), s.Shrink(1))
			} else {
				ui.TextInput(ch.name).Placeholder("name").Label("Check name").Style(s.Font(widgets.MonoFont), s.Width(200))
				ui.TextInput(ch.expression).Placeholder("price > 0").Label("Check expression").Style(s.Font(widgets.MonoFont), s.Grow(1))
			}
			widgets.OnClick(
				widgets.IconButton(widgets.IconTrash, "Drop the check"),
				widgets.When(ch.base.Read, fixed),
				func() { deleteRow(d.chks, ch) },
			)
		})
	})
	if fixed == "" {
		widgets.ToolButton(widgets.IconPlus, "Add Check", "Add a condition every row must meet").OnClick(func() {
			cur := d.chks.Peek()
			appendRow(d.chks, d.newCheckRow(db.CheckDesign{Name: d.freeName("check", func(n string) bool {
				return slices.ContainsFunc(cur, func(ch *checkRow) bool { return ch.name.Peek() == n })
			})}))
		})
	}
	if d.was != nil {
		droppedRow("Checks dropped", d.was.Checks, func(ch db.CheckDesign) bool {
			return slices.ContainsFunc(d.chks.Get(), func(n *checkRow) bool {
				return n.base.Read && n.base.Name == ch.Name && n.base.Expression == ch.Expression
			})
		}, func(ch db.CheckDesign) string { return ch.Expression }, func(ch db.CheckDesign) {
			appendRow(d.chks, d.newCheckRow(ch))
		})
	}
}
