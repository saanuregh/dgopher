package designer

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/ui/widgets"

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
func (d *Designer) columnsView(c *ui.Context) {
	pal := widgets.PaletteOf(c)
	th := c.Theme()
	keyFixed := d.fixed() != ""
	r, ok := db.SQL(d.engine)
	autoAllowed, keepsComments := ok && r.HasAutoNumbering(), !ok || r.HasComments()
	rowH := widgets.RowHeight(d.a.Settings().GridFontSize())
	// A cell of the grid: of text, sharing the width by weight, or of a
	// fixed width; a line at its right, as the data grid's cells have.
	cell := func(weight, width float32, fn func()) {
		box := ui.Row(c).Height(rowH).AlignItems(ui.Center).BorderWidth(0, 1, 0, 0).BorderColor(pal.GridLine)
		if width > 0 {
			box.Width(width).Justify(ui.Center).Shrink(0)
		} else {
			box.Grow(weight).Shrink(1).Basis(0).MinWidth(60)
		}
		box.Children(fn)
	}
	header := func(text string, weight, width float32) {
		cell(weight, width, func() {
			ui.Text(c, text).FontSize(widgets.TextSmall).FontWeight(600).TextColor(pal.Muted).SingleLine().Padding(0, 8)
		})
	}
	// Text typed in a cell: the grid's own look, no box of its own; the
	// cell it is in shows the focus.
	text := func(value *string, placeholder, label string, mono bool) ui.Element {
		in := ui.TextInputBase(c, value).Placeholder(placeholder).FontSize(widgets.TextBody).FillWidth().Padding(2, 8).Label(label)
		if mono {
			in.Font(widgets.MonoFont)
		}
		if in.Focused() {
			in.Border(1, th.Focus).Radius(3)
		} else {
			in.Border(1, ui.Transparent)
		}
		return in
	}
	ui.Column(c).Border(1, th.Border).Radius(widgets.RadiusMedium).Clip().Children(func() {
		ui.Row(c).Background(pal.GridHeader).BorderWidth(0, 0, 1, 0).BorderColor(th.Border).Children(func() {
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
			ui.Box(c).Width(designDropWidth)
		})
		var types []string
		if ok {
			types = r.CommonTypes()
		}
		remove := -1
		for i := range d.now.Columns {
			col := &d.now.Columns[i]
			row := ui.Row(c.Key(d.cols.Key("column-", i))).BorderWidth(0, 0, 1, 0).BorderColor(pal.GridLine)
			if row.Hovered() {
				row.Background(pal.Hover)
			}
			row.Children(func() {
				cell(3, 0, func() {
					name := text(&col.Name, "name", "Column name", true)
					if col.Was != "" && col.Was != col.Name {
						name.Tooltip("Renamed from " + col.Was)
					}
				})
				cell(3, 0, func() {
					typ := ui.Autocomplete(c, &col.Type, types).Font(widgets.MonoFont).FontSize(widgets.TextBody).FillWidth().Padding(2, 8).
						Background(ui.Transparent).Border(1, ui.Transparent).Radius(3).Label("Type of " + col.Name).Disabled(col.Generated)
					if typ.Focused() {
						typ.Border(1, th.Focus)
					}
				})
				cell(0, designTickWidth, func() {
					ui.Checkbox(c, &col.Nullable, "").Label("Null").Disabled(col.PrimaryKey || col.Generated)
				})
				cell(3, 0, func() { text(&col.Default, "none", "Default of "+col.Name, true) })
				cell(0, designTickWidth, func() {
					if ui.Checkbox(c, &col.PrimaryKey, "").Label("Primary key").Disabled(keyFixed).Changed() && col.PrimaryKey {
						col.Nullable = false // a key holds no NULL
					}
				})
				if autoAllowed {
					cell(0, designTickWidth, func() {
						// Whether an existing column numbers its rows changes in SQL.
						ui.Checkbox(c, &col.AutoIncrement, "").Label("Numbers its rows").Disabled(col.Was != "")
					})
				}
				if keepsComments {
					cell(4, 0, func() { text(&col.Comment, "comment", "Comment of "+col.Name, false) })
				}
				ui.Row(c).Width(designDropWidth).Height(rowH).Center().Children(func() {
					if widgets.SmallIconButton(c, widgets.IconTrash, "Drop "+col.Name).Clicked() {
						remove = i
					}
				})
			})
		}
		if remove >= 0 {
			widgets.DeleteRow(&d.now.Columns, &d.cols, remove)
		}
	})
	ui.Row(c).Gap(8).PaddingY(4).Children(func() {
		if widgets.ToolButton(c, widgets.IconPlus, "Add Column", "Add a column at the end").Clicked() {
			typ := ""
			if r, ok := db.SQL(d.engine); ok {
				if types := r.CommonTypes(); len(types) > 0 {
					typ = types[0]
				}
			}
			widgets.AppendRow(&d.now.Columns, &d.cols, db.ColumnDesign{Name: fmt.Sprint("column", len(d.now.Columns)+1), Type: typ, Nullable: true})
		}
	})
	if d.was != nil {
		droppedRow(c, "Columns dropped", d.was.Columns, &d.now.Columns, &d.cols, func(w db.ColumnDesign) bool {
			return slices.ContainsFunc(d.now.Columns, func(c db.ColumnDesign) bool { return c.Was == w.Name })
		}, func(w db.ColumnDesign) string { return w.Name })
	}
}

// droppedRow lists what the form dropped of what was read, each with a
// button bringing it back: the rows of was that kept does not report.
func droppedRow[T any](c *ui.Context, title string, was []T, list *[]T, keys *widgets.RowKeys, kept func(T) bool, name func(T) string) {
	dropped := slices.DeleteFunc(slices.Clone(was), kept)
	if len(dropped) == 0 {
		return
	}
	pal := widgets.PaletteOf(c)
	ui.Row(c).Gap(8).PaddingY(6).Wrap().Children(func() {
		ui.Text(c, title+":").FontSize(widgets.TextSmall).TextColor(pal.Muted)
		for _, row := range dropped {
			if ui.Link(c, "Restore "+name(row), "").Clicked() {
				widgets.AppendRow(list, keys, row)
			}
		}
	})
}

func (d *Designer) columnNames() []string {
	return lists.Map(d.now.Columns, func(c db.ColumnDesign) string { return c.Name })
}

func (d *Designer) indexesView(c *ui.Context) {
	pal := widgets.PaletteOf(c)
	if r, ok := db.SQL(d.engine); ok && !r.HasSecondaryIndexes() {
		return
	}
	remove := -1
	for i := range d.now.Indexes {
		ix := &d.now.Indexes[i]
		ui.Row(c.Key(d.indexes.Key("index-", i))).Gap(8).AlignItems(ui.Center).Children(func() {
			if ix.Read {
				ui.Text(c, ix.Name).Bold().Font(widgets.MonoFont).SingleLine().Shrink(1)
				ui.Text(c, "("+strings.Join(ix.Columns, ", ")+")").TextColor(pal.Muted).SingleLine().Grow(1).Shrink(1)
				switch {
				case ix.Constraint:
					ui.Badge(c, "UNIQUE CONSTRAINT")
				case ix.Unique:
					ui.Badge(c, "UNIQUE")
				}
			} else {
				ui.TextInput(c, &ix.Name).Font(widgets.MonoFont).Width(200).Label("Index name")
				ui.TokenField(c, &ix.Columns, d.columnNames()).Grow(1).Label("Columns of " + ix.Name)
				ui.Checkbox(c, &ix.Unique, "Unique")
			}
			if widgets.IconButton(c, widgets.IconTrash, "Drop "+ix.Name).Clicked() {
				remove = i
			}
		})
	}
	if remove >= 0 {
		widgets.DeleteRow(&d.now.Indexes, &d.indexes, remove)
	}
	if widgets.ToolButton(c, widgets.IconPlus, "Add Index", "Add an index of columns").Clicked() {
		widgets.AppendRow(&d.now.Indexes, &d.indexes, db.IndexDesign{Name: d.freeName("idx", func(n string) bool {
			return slices.ContainsFunc(d.now.Indexes, func(ix db.IndexDesign) bool { return ix.Name == n })
		})})
	}
	if d.was != nil {
		droppedRow(c, "Indexes dropped", d.was.Indexes, &d.now.Indexes, &d.indexes, func(ix db.IndexDesign) bool {
			return slices.ContainsFunc(d.now.Indexes, func(n db.IndexDesign) bool { return n.Read && n.Name == ix.Name })
		}, func(ix db.IndexDesign) string { return ix.Name })
	}
}

// freeName is a name for a new object of the table, ending with suffix,
// that taken does not refuse.
func (d *Designer) freeName(suffix string, taken func(string) bool) string {
	base := d.now.Name + "_" + suffix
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

func (d *Designer) keysView(c *ui.Context) {
	pal := widgets.PaletteOf(c)
	fixed := d.fixed()
	if fixed != "" {
		ui.Text(c, fixed).FontSize(widgets.TextSmall).TextColor(pal.Muted)
	}
	tables := d.tables()
	remove := -1
	for i := range d.now.ForeignKeys {
		fk := &d.now.ForeignKeys[i]
		ui.Row(c.Key(d.fks.Key("fk-", i))).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			if fk.Read {
				ui.Text(c, fk.Name).Bold().Font(widgets.MonoFont).SingleLine()
				ui.Text(c, fk.Definition).Font(widgets.MonoFont).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine().Grow(1).Shrink(1)
			} else {
				ui.TextInput(c, &fk.Name).Placeholder("name").Font(widgets.MonoFont).Width(170).Label("Foreign key name")
				ui.TokenField(c, &fk.Columns, d.columnNames()).Width(180).Label("Columns")
				ui.Text(c, "→").TextColor(pal.Muted)
				ui.Autocomplete(c, &fk.RefTable, tables).Placeholder("table").Font(widgets.MonoFont).Width(160).Label("Table it points at")
				ui.TokenField(c, &fk.RefColumns, d.columns(fk.RefTable)).Width(160).Label("Columns it points at")
				labels := d.actions[d.fks.ID(i)]
				if labels == nil {
					labels = &[2]string{actionLabel(fk.OnDelete), actionLabel(fk.OnUpdate)}
					d.actions[d.fks.ID(i)] = labels
				}
				ui.Text(c, "on delete").FontSize(widgets.TextSmall).TextColor(pal.Muted)
				ui.Select(c, &labels[0], actionLabels).Label("On delete")
				ui.Text(c, "on update").FontSize(widgets.TextSmall).TextColor(pal.Muted)
				ui.Select(c, &labels[1], actionLabels).Label("On update")
				fk.OnDelete, fk.OnUpdate = actionOf(labels[0]), actionOf(labels[1])
			}
			if widgets.Clicked(widgets.IconButton(c, widgets.IconTrash, "Drop "+fk.Name), widgets.When(fk.Read, fixed)) {
				remove = i
			}
		})
	}
	if remove >= 0 {
		widgets.DeleteRow(&d.now.ForeignKeys, &d.fks, remove)
	}
	if fixed == "" && widgets.ToolButton(c, widgets.IconPlus, "Add Foreign Key", "Point columns at another table's").Clicked() {
		widgets.AppendRow(&d.now.ForeignKeys, &d.fks, db.ForeignKeyDesign{RefSchema: d.now.Schema, Name: d.freeName("fkey", func(n string) bool {
			return slices.ContainsFunc(d.now.ForeignKeys, func(fk db.ForeignKeyDesign) bool { return fk.Name == n })
		})})
	}
	if d.was != nil {
		droppedRow(c, "Foreign keys dropped", d.was.ForeignKeys, &d.now.ForeignKeys, &d.fks, func(fk db.ForeignKeyDesign) bool {
			return slices.ContainsFunc(d.now.ForeignKeys, func(n db.ForeignKeyDesign) bool { return n.Read && n.Name == fk.Name })
		}, func(fk db.ForeignKeyDesign) string { return fk.Name })
	}
}

func (d *Designer) checksView(c *ui.Context) {
	pal := widgets.PaletteOf(c)
	fixed := d.fixed()
	if fixed != "" {
		ui.Text(c, fixed).FontSize(widgets.TextSmall).TextColor(pal.Muted)
	}
	remove := -1
	for i := range d.now.Checks {
		ch := &d.now.Checks[i]
		ui.Row(c.Key(d.chks.Key("check-", i))).Gap(8).AlignItems(ui.Center).Children(func() {
			if ch.Read {
				name := cmp.Or(ch.Name, "unnamed")
				ui.Text(c, name).Bold().Font(widgets.MonoFont).SingleLine()
				ui.Text(c, ch.Expression).Font(widgets.MonoFont).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine().Grow(1).Shrink(1)
			} else {
				ui.TextInput(c, &ch.Name).Placeholder("name").Font(widgets.MonoFont).Width(200).Label("Check name")
				ui.TextInput(c, &ch.Expression).Placeholder("price > 0").Font(widgets.MonoFont).Grow(1).Label("Check expression")
			}
			if widgets.Clicked(widgets.IconButton(c, widgets.IconTrash, "Drop the check"), widgets.When(ch.Read, fixed)) {
				remove = i
			}
		})
	}
	if remove >= 0 {
		widgets.DeleteRow(&d.now.Checks, &d.chks, remove)
	}
	if fixed == "" && widgets.ToolButton(c, widgets.IconPlus, "Add Check", "Add a condition every row must meet").Clicked() {
		widgets.AppendRow(&d.now.Checks, &d.chks, db.CheckDesign{Name: d.freeName("check", func(n string) bool {
			return slices.ContainsFunc(d.now.Checks, func(ch db.CheckDesign) bool { return ch.Name == n })
		})})
	}
	if d.was != nil {
		droppedRow(c, "Checks dropped", d.was.Checks, &d.now.Checks, &d.chks, func(ch db.CheckDesign) bool {
			return slices.ContainsFunc(d.now.Checks, func(n db.CheckDesign) bool { return n.Read && n.Name == ch.Name && n.Expression == ch.Expression })
		}, func(ch db.CheckDesign) string { return ch.Expression })
	}
}
