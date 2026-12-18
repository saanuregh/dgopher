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

	s "github.com/egoist/mygo/style"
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
	// was is the design read, nil for a new table; base keeps immutable
	// table metadata (Schema, PrimaryKeyName, engine-private fields);
	// first is what the form started from.
	was   *db.TableDesign
	base  db.TableDesign
	first *ui.Signal[db.TableDesign]

	name, comment *ui.Signal[string]
	cols          *ui.Signal[[]*columnRow]
	indexes       *ui.Signal[[]*indexRow]
	fks           *ui.Signal[[]*fkRow]
	chks          *ui.Signal[[]*checkRow]
	nextID        int

	section  *ui.Signal[int]
	applying *ui.Signal[bool]
	cancel   func()
	// applied hears the design made, on the main thread.
	applied func(db.TableDesign)
}

func newDesigner(a host.Base, cn *connection.Conn, database string, e db.Engine, was *db.TableDesign, start db.TableDesign, tables func() []string, columns func(table string) []string, save func(db.TableDesign) error, applied func(db.TableDesign)) *Designer {
	base := CloneDesign(start)
	base.Columns, base.Indexes, base.ForeignKeys, base.Checks = nil, nil, nil, nil
	d := &Designer{
		a:        a,
		conn:     cn,
		database: database,
		engine:   e,
		tables:   tables,
		columns:  columns,
		save:     save,
		was:      was,
		base:     base,
		first:    ui.NewSignalFunc(CloneDesign(start), func(a, b db.TableDesign) bool { return reflect.DeepEqual(a, b) }),
		name:     ui.NewSignal(""),
		comment:  ui.NewSignal(""),
		cols:     ui.NewSignalFunc([]*columnRow(nil), slices.Equal),
		indexes:  ui.NewSignalFunc([]*indexRow(nil), slices.Equal),
		fks:      ui.NewSignalFunc([]*fkRow(nil), slices.Equal),
		chks:     ui.NewSignalFunc([]*checkRow(nil), slices.Equal),
		section:  ui.NewSignal(designColumns),
		applying: ui.NewSignal(false),
		applied:  applied,
	}
	d.load(start)
	d.first.Set(ui.Untrack(d.design))
	return d
}

// New opens the table form for a database table, new (was == nil) or
// existing (was != nil).
func New(a host.Base, cn *connection.Conn, database string, was *db.TableDesign, start db.TableDesign, applied func(db.TableDesign)) *Designer {
	schema := start.Schema
	tables := func() []string {
		a.TrackConn(cn)
		var out []string
		for _, o := range cn.Objects[connection.SchemaKey{Database: database, Schema: schema}] {
			if o.Kind == db.KindTable {
				out = append(out, o.Name)
			}
		}
		return out
	}
	columns := func(table string) []string {
		a.TrackConn(cn)
		var out []string
		for _, col := range cn.Columns[connection.ObjectKey{Database: database, Schema: schema, Name: table}] {
			out = append(out, col.Name)
		}
		return out
	}
	return newDesigner(a, cn, database, cn.Config.Engine, was, start, tables, columns, nil, applied)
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
	return &TableForm{newDesigner(a, nil, "", e, nil, t, tables, columns, save, nil)}
}

// Changed reports whether the form holds what the model does not.
func (f *TableForm) Changed() bool { return f.d.Changed() }

func (f *TableForm) View() { f.d.View() }

// discard puts the form back as it started.
func (d *Designer) discard() {
	if d.applying.Peek() {
		return
	}
	d.load(d.first.Peek())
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
func (d *Designer) Changed() bool { return !reflect.DeepEqual(d.first.Get(), d.design()) }

// Cancel stops an in-flight apply, if any.
func (d *Designer) Cancel() {
	if d.cancel != nil {
		d.cancel()
	}
}

// change is the statements making the design.
func (d *Designer) change() (db.SchemaChange, error) {
	return d.changeOf(d.design())
}

func (d *Designer) changeOf(now db.TableDesign) (db.SchemaChange, error) {
	dialect := db.DialectOf(d.engine)
	if d.was == nil {
		return db.NewTableChange(dialect, now)
	}
	return db.AlterTableChange(dialect, *d.was, now)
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
	if d.applying.Peek() {
		return
	}
	now := ui.Untrack(d.design)
	ch, err := d.changeOf(now)
	if err != nil || len(ch.Steps) == 0 {
		return
	}
	if d.save != nil {
		if err := d.save(now); err != nil {
			d.a.ShowReport(widgets.ErrorReportOf("Could not save the model", err))
			return
		}
		d.first.Set(CloneDesign(now))
		return
	}
	verb, title := "change", "Change table "+now.Name+"?"
	if d.was == nil {
		verb, title = "create", "Create table "+now.Name+"?"
	}
	host.ApplyChange(d.a, d.conn, d.database, title, ch, "Review the statements before they run.",
		func(cancel func()) { d.applying.Set(true); d.cancel = cancel },
		func(err error) {
			d.applying.Set(false)
			d.cancel = nil
			if err != nil {
				d.a.ShowReport(widgets.ErrorReportOf("Could not "+verb+" "+now.Name, err))
				return
			}
			d.conn.ForgetCatalog()
			d.applied(now)
		})
}

type footerStatus struct {
	changed bool
	steps   int
	stmts   int
	errText string
}

type statusKind uint8

const (
	statusNone statusKind = iota
	statusApplying
	statusError
	statusCount
)

func (d *Designer) View() {
	r, ok := db.SQL(d.engine)
	keepsComments, hasIndexes := !ok || r.HasComments(), !ok || r.HasSecondaryIndexes()
	ui.Column().Style(s.Grow(1)).Children(func() {
		widgets.Bar("Table design", func() {
			if d.conn != nil {
				widgets.EnvBadgeForSafety(host.ConnConfig(d.a, d.conn))
			}
			name := ui.TextInput(d.name).Placeholder("table name").Label("Table name").Disabled(d.applying).Style(s.Font(widgets.MonoFont), s.Width(240))
			if d.was == nil {
				name.AutoFocus()
			}
			if keepsComments {
				ui.TextInput(d.comment).Placeholder("comment").Label("Table comment").Disabled(d.applying).Style(s.Grow(1))
			} else {
				ui.Spacer()
			}
			if hasIndexes {
				ui.Segmented(d.section, "Columns", "Indexes", "Foreign Keys", "Checks").Label("Section")
			}
		})
		ui.ScrollView().Style(s.Grow(1)).Children(func() {
			ui.Column().Disabled(d.applying).Style(s.Padding(widgets.Pad(widgets.SpaceMD, widgets.SpaceLG)), s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
				ui.DynamicOn(d.section.Get, func(sec int) {
					switch sec {
					case designColumns:
						d.columnsView()
					case designIndexes:
						d.indexesView()
					case designKeys:
						d.keysView()
					case designChecks:
						d.checksView()
					}
				})
			})
		})
		d.footerView()
	})
}

func (d *Designer) footerView() {
	status := ui.NewMemo(func() footerStatus {
		ch, err := d.change()
		st := footerStatus{
			changed: d.Changed(),
			steps:   len(ch.Steps),
			stmts:   len(ch.Statements()),
		}
		if err != nil {
			st.errText = err.Error()
		}
		return st
	})
	kind := func() statusKind {
		if d.applying.Get() {
			return statusApplying
		}
		st := status.Get()
		switch {
		case st.errText != "" && st.changed:
			return statusError
		case st.steps > 0 && d.save == nil:
			return statusCount
		default:
			return statusNone
		}
	}
	ui.Row().Style(s.Padding(widgets.PadSectionY, widgets.PadSectionX), s.Gap(widgets.Space(widgets.SpaceMD)), s.NoShrink(true), s.BorderColor(s.Palette.Border), s.BorderWidth(1, 0, 0, 0)).Children(func() {
		ui.DynamicOn(kind, func(k statusKind) {
			switch k {
			case statusApplying:
				widgets.Appear(ui.Text("Applying…").Style(s.TextColor(widgets.MutedColor())))
			case statusError:
				ui.Icon(widgets.IconAlert).Style(s.TextColor(s.Palette.Danger), s.FontSize(widgets.IconMedium))
				ui.Text(func() string { return widgets.Sentence(status.Get().errText) }).
					Style(s.TextColor(s.Palette.Danger), s.Shrink(1))
			case statusCount:
				ui.Text(func() string {
					n := status.Get().stmts
					return fmt.Sprintf("%d statement%s to run", n, widgets.Plural(n))
				}).Style(s.TextColor(widgets.MutedColor()))
			}
		})
		ui.Spacer()
		ui.Show(d.applying.Get, func() {
			widgets.Appear(ui.Button("Cancel")).OnClick(d.Cancel)
		}, func() {
			if d.was != nil || d.save != nil {
				widgets.OnClick(
					widgets.Appear(ui.Button("Discard Changes")),
					func() string { return widgets.When(!status.Get().changed, "Nothing has changed") },
					d.discard,
				)
			}
			if d.save != nil {
				widgets.OnClick(
					widgets.Appear(ui.PrimaryButton("Save to Model")),
					func() string {
						st := status.Get()
						return cmp.Or(widgets.FirstLine(st.errText), widgets.When(!st.changed, "Nothing has changed"))
					},
					d.apply,
				)
				return
			}
			why := func() string {
				st := status.Get()
				return cmp.Or(widgets.FirstLine(st.errText), widgets.When(st.steps == 0, "Nothing has changed"))
			}
			widgets.OnClickTip(widgets.Appear(ui.PrimaryButton("Review SQL…")), "See the statements, then apply them", why, d.apply)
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
	if name := t.design.name.Get(); name != "" {
		return name + " (new)"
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

func (t *TableDesignTab) View() { t.design.View() }
