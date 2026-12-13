// Package designer is the table designer form and new-table tab: it
// edits a table's columns, indexes, foreign keys and checks, applying
// them through the safety policy or saving them to a data model.
package designer

import (
	"cmp"
	"fmt"
	"reflect"
	"slices"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// Host is what the table designer and ER diagram need of the app: what
// every tab needs (host.Base) plus opening and building table tabs.
type Host interface {
	host.Base
	OpenTable(cn *connection.Conn, database string, obj db.Object, page int)
	NewTableTab(cn *connection.Conn, database string, obj db.Object, page int) widgets.Tab
}

// Sections of the table form.
const (
	designColumns = iota
	designIndexes
	designKeys
	designChecks
)

// Designer is the table form: it changes a design of a table, a new
// one's or one read, and applies it once the user has reviewed its SQL;
// or, for a data model, saves it to the model.
type Designer struct {
	a        host.Base
	conn     *connection.Conn // nil for a model's table
	database string
	engine   db.Engine
	// tables are the tables a foreign key may point at, and columns a
	// table's columns.
	tables  func() []string
	columns func(table string) []string
	// save keeps the design in a model, nil when it is applied to a
	// database.
	save func(db.TableDesign) error
	// was is the design read, nil for a new table; first is what the
	// form started from.
	was   *db.TableDesign
	first db.TableDesign
	now   db.TableDesign

	section                  int
	cols, indexes, fks, chks widgets.RowKeys
	// actions are the labels the action selects of new foreign keys show,
	// by row key: a select writes its choice where it was given.
	actions  map[int]*[2]string
	applying bool
	cancel   func()
	// applied hears the design made, on the main thread.
	applied func(db.TableDesign)
}

// New opens the table form for a database table, new (was == nil) or
// existing (was != nil).
func New(a host.Base, cn *connection.Conn, database string, was *db.TableDesign, start db.TableDesign, applied func(db.TableDesign)) *Designer {
	d := &Designer{a: a, conn: cn, database: database, engine: cn.Config.Engine, was: was, first: CloneDesign(start), applied: applied}
	d.tables = func() []string {
		var out []string
		for _, o := range cn.Objects[connection.SchemaKey{Database: database, Schema: d.now.Schema}] {
			if o.Kind == db.KindTable {
				out = append(out, o.Name)
			}
		}
		return out
	}
	d.columns = func(table string) []string {
		var out []string
		for _, col := range cn.Columns[connection.ObjectKey{Database: database, Schema: d.now.Schema, Name: table}] {
			out = append(out, col.Name)
		}
		return out
	}
	d.discard()
	return d
}

// TableForm is the table form for a table of a data model.
type TableForm struct{ d *Designer }

// NewModelTableForm opens the table form on a table of a data model of
// an engine: tables and columns are what its keys may point at, and save
// keeps the design in the model. An index the engine wrote, which the
// model keeps as written, is kept or dropped, not changed.
func NewModelTableForm(a host.Base, e db.Engine, t db.TableDesign, tables func() []string, columns func(table string) []string, save func(db.TableDesign) error) *TableForm {
	t = CloneDesign(t)
	for i := range t.Indexes {
		t.Indexes[i].Read = t.Indexes[i].Definition != ""
	}
	d := &Designer{a: a, engine: e, tables: tables, columns: columns, save: save, first: t}
	d.discard()
	return &TableForm{d}
}

// Changed reports whether the form holds what the model does not.
func (f *TableForm) Changed() bool { return f.d.Changed() }

func (f *TableForm) View(c *ui.Context) { f.d.View(c) }

// discard puts the form back as it started.
func (d *Designer) discard() {
	start := d.first
	d.now = CloneDesign(start)
	d.actions = map[int]*[2]string{}
	d.cols, d.indexes = widgets.NewRowKeys(len(start.Columns)), widgets.NewRowKeys(len(start.Indexes))
	d.fks, d.chks = widgets.NewRowKeys(len(start.ForeignKeys)), widgets.NewRowKeys(len(start.Checks))
}

// CloneDesign copies a design, so that changing one leaves the other.
func CloneDesign(t db.TableDesign) db.TableDesign {
	t.Columns = slices.Clone(t.Columns)
	t.Indexes = slices.Clone(t.Indexes)
	t.ForeignKeys = slices.Clone(t.ForeignKeys)
	t.Checks = slices.Clone(t.Checks)
	for i := range t.Indexes {
		t.Indexes[i].Columns = slices.Clone(t.Indexes[i].Columns)
	}
	for i := range t.ForeignKeys {
		t.ForeignKeys[i].Columns = slices.Clone(t.ForeignKeys[i].Columns)
		t.ForeignKeys[i].RefColumns = slices.Clone(t.ForeignKeys[i].RefColumns)
	}
	return t
}

// Changed reports whether the form holds what it did not start from.
func (d *Designer) Changed() bool { return !reflect.DeepEqual(d.first, d.now) }

// Cancel stops an in-flight apply, if any.
func (d *Designer) Cancel() {
	if d.cancel != nil {
		d.cancel()
	}
}

// change is the statements making the design.
func (d *Designer) change() (db.SchemaChange, error) {
	dialect := db.DialectOf(d.engine)
	if d.was == nil {
		return db.NewTableChange(dialect, d.now)
	}
	return db.AlterTableChange(dialect, *d.was, d.now)
}

// fixed says why an engine cannot change keys or checks of a table it
// made, "" when it can.
func (d *Designer) fixed() string {
	if d.was == nil {
		return ""
	}
	if r, ok := db.SQL(d.engine); ok {
		return r.FixedKeysNote()
	}
	return ""
}

func (d *Designer) apply() {
	ch, err := d.change()
	if err != nil || len(ch.Steps) == 0 {
		return
	}
	if d.save != nil {
		if err := d.save(d.now); err != nil {
			d.a.ShowReport(widgets.ErrorReportOf("Could not save the model", err))
			return
		}
		d.first = CloneDesign(d.now)
		return
	}
	verb, title := "change", "Change table "+d.now.Name+"?"
	if d.was == nil {
		verb, title = "create", "Create table "+d.now.Name+"?"
	}
	host.ApplyChange(d.a, d.conn, d.database, title, ch, "Review the statements before they run.",
		func(cancel func()) { d.applying, d.cancel = true, cancel },
		func(err error) {
			d.applying, d.cancel = false, nil
			if err != nil {
				d.a.ShowReport(widgets.ErrorReportOf("Could not "+verb+" "+d.now.Name, err))
				return
			}
			d.conn.ForgetCatalog()
			d.applied(d.now)
		})
}

func (d *Designer) View(c *ui.Context) {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	r, ok := db.SQL(d.engine)
	keepsComments, hasIndexes := !ok || r.HasComments(), !ok || r.HasSecondaryIndexes()
	ui.Column(c).Grow(1).Children(func() {
		widgets.Bar(c, "Table design", func() {
			name := ui.TextInput(c, &d.now.Name).Placeholder("table name").Label("Table name").Font(widgets.MonoFont).Width(240)
			if d.was == nil {
				name.AutoFocus()
			}
			if keepsComments {
				ui.TextInput(c, &d.now.Comment).Placeholder("comment").Label("Table comment").Grow(1)
			} else {
				ui.Spacer(c)
			}
			if hasIndexes {
				ui.Segmented(c, &d.section, "Columns", "Indexes", "Foreign Keys", "Checks").Label("Section")
			}
		})
		ui.Scroll(c).Grow(1).Children(func() {
			ui.Column(c).Padding(12, 16).Gap(8).Children(func() {
				switch d.section {
				case designColumns:
					d.columnsView(c)
				case designIndexes:
					d.indexesView(c)
				case designKeys:
					d.keysView(c)
				case designChecks:
					d.checksView(c)
				}
			})
		})
		ch, err := d.change()
		ui.Row(c).Padding(widgets.PadSectionY, widgets.PadSectionX).Gap(10).BorderWidth(1, 0, 0, 0).BorderColor(th.Border).Children(func() {
			switch {
			case d.applying:
				widgets.Appear(ui.Text(c.Key("applying"), "Applying…").TextColor(pal.Muted))
			case err != nil && d.Changed():
				ui.Icon(c, widgets.IconAlert).TextColor(th.Danger).FontSize(widgets.IconMedium)
				ui.Text(c, widgets.Sentence(err.Error())).TextColor(th.Danger).FontSize(widgets.TextBody).Shrink(1)
			case len(ch.Steps) > 0 && d.save == nil:
				ui.Text(c, fmt.Sprintf("%d statement%s to run", len(ch.Statements()), widgets.Plural(len(ch.Statements())))).
					FontSize(widgets.TextBody).TextColor(pal.Muted)
			}
			ui.Spacer(c)
			if d.applying {
				if widgets.Appear(ui.Button(c.Key("cancel"), "Cancel")).Clicked() && d.cancel != nil {
					d.cancel()
				}
				return
			}
			if (d.was != nil || d.save != nil) && widgets.Clicked(widgets.Appear(ui.Button(c.Key("discard"), "Discard Changes")), widgets.When(!d.Changed(), "Nothing has changed")) {
				d.discard()
			}
			if d.save != nil {
				if widgets.Clicked(widgets.Appear(ui.PrimaryButton(c.Key("main"), "Save to Model")), cmp.Or(widgets.WhyNot(err), widgets.When(!d.Changed(), "Nothing has changed"))) {
					d.apply()
				}
				return
			}
			if widgets.Clicked(widgets.Appear(ui.PrimaryButton(c.Key("main"), "Review SQL…")).Tooltip("See the statements, then apply them"), cmp.Or(widgets.WhyNot(err), widgets.When(len(ch.Steps) == 0, "Nothing has changed"))) {
				d.apply()
			}
		})
	})
}

// TableDesignTab designs a table to create in a schema; once made, the
// table's own tab takes its place.
type TableDesignTab struct {
	a        Host
	Conn     *connection.Conn
	Database string
	Schema   string
	design   *Designer
}

// OpenNewTable opens the form making a table in a schema.
func OpenNewTable(a Host, cn *connection.Conn, database, schema string) {
	a.Connect(cn, func() {
		t := &TableDesignTab{a: a, Conn: cn, Database: database, Schema: schema}
		start := db.TableDesign{Schema: schema, Columns: []db.ColumnDesign{FirstColumn(cn.Config.Engine)}}
		t.design = New(a, cn, database, nil, start, func(made db.TableDesign) {
			obj := db.Object{Schema: made.Schema, Name: made.Name, Kind: db.KindTable, Rows: -1, Bytes: -1, Comment: made.Comment}
			a.ReplaceTab(t, a.NewTableTab(cn, database, obj, host.TablePageStructure))
		})
		a.AddTab(t)
	})
}

// FirstColumn is the key column a new table starts with: one numbering
// its rows where the engine does.
func FirstColumn(e db.Engine) db.ColumnDesign {
	if r, ok := db.SQL(e); ok {
		return r.FirstColumn()
	}
	return db.ColumnDesign{Name: "id", PrimaryKey: true}
}

func (t *TableDesignTab) Title() string {
	if t.design.now.Name != "" {
		return t.design.now.Name + " (new)"
	}
	return "New table"
}

func (t *TableDesignTab) Connection() *connection.Conn { return t.Conn }

func (t *TableDesignTab) CloseReason() string {
	if t.design.Changed() {
		return "The table has not been created. Closing discards its design."
	}
	return ""
}

func (t *TableDesignTab) Close() { t.design.Cancel() }

func (t *TableDesignTab) View(c *ui.Context) { t.design.View(c) }
