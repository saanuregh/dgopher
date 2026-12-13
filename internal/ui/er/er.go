// Package er is the ER diagram tab and table-neighbour diagram: it lays
// out a schema's tables and foreign-key links, lets users drag tables or
// draw foreign keys, and exports diagrams as PNG or SVG.
package er

import (
	"cmp"
	"context"
	_ "embed"
	"fmt"
	"slices"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/designer"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

// Host is what the ER diagram needs of the app.
type Host = designer.Host

// Tab draws the tables of a schema and the foreign keys between them.
type Tab struct {
	a        Host
	conn     *connection.Conn
	database string
	schema   string

	tables []*erTable
	byName map[string]*erTable // by erKey
	// focus, when set, draws one table and the tables next to it by
	// their foreign keys, as a table's Diagram page does.
	focus   *db.Object
	loading bool
	err     string
	// notes say what could not be read, as foreign keys, while the rest
	// is drawn.
	notes  []string
	scroll ui.ScrollState
	more   int // tables left out of a large schema
	// dragged is the table being dragged by its name, which settles where
	// it hides no other once dropped.
	dragged *erTable
	// linking is a column being dragged onto a table to refer to it.
	linking *erLink
	// kept are where the tables stood before a reload, which they keep.
	kept map[string][2]float32
	// linkOn is the line the pointer is on, -1 for none. cardLine is the
	// line whose card shows or waits, counted from 1 so that a new tab has
	// none, opened at cardAt.
	linkOn, cardLine int
	cardAt           ui.Point
}

const (
	erBoxW      = 230
	erHeaderH   = 30
	erRowH      = 21
	erMaxCols   = 14
	erMaxTables = 120
	erGapX      = 90
	erGapY      = 36
	// erClear is the least room between two tables a drop leaves.
	erClear = 16
	// erStep is how far an arrow key moves a table.
	erStep = 20
)

// NewTableDiagram draws a table and its neighbours by foreign key.
func NewTableDiagram(a Host, cn *connection.Conn, database string, obj db.Object) *Tab {
	e := &Tab{a: a, conn: cn, database: database, schema: obj.Schema, focus: &obj, loading: true}
	e.load()
	return e
}

func newTab(a Host, cn *connection.Conn, database, schema string) *Tab {
	e := &Tab{a: a, conn: cn, database: database, schema: schema, loading: true}
	e.load()
	return e
}

// Open opens the ER diagram of a schema, or brings it forward.
func Open(a Host, cn *connection.Conn, database, schema string) {
	if a.ActivateTab(func(t widgets.Tab) bool {
		et, ok := t.(*Tab)
		return ok && et.conn == cn && et.database == database && et.schema == schema
	}) {
		return
	}
	a.Connect(cn, func() { a.AddTab(newTab(a, cn, database, schema)) })
}

func (e *Tab) Title() string { return e.schema + " · ER diagram" }

func (e *Tab) Connection() *connection.Conn { return e.conn }

func (e *Tab) Icon() *ui.SVG { return widgets.IconSchema }

func (e *Tab) Places() []connection.Place { return []connection.Place{e.conn.PlaceOf(e.database)} }

func (e *Tab) CloseReason() string { return "" }

func (e *Tab) Close() {}

// Where is the database and schema the diagram draws.
func (e *Tab) Where() (database, schema string) { return e.database, e.schema }

func (e *Tab) load() {
	cn, database, schema, focus := e.conn, e.database, e.schema, e.focus
	poolOf := cn.PoolFor(database) // read on the main thread
	host.BackgroundResetOnPanic(e.a, func() { e.loading = false }, func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		d, err := poolOf(ctx)
		var tables []*erTable
		var notes []string
		more := 0
		if err == nil && focus != nil {
			tables, notes, err = loadNeighbours(ctx, d, *focus)
		} else if err == nil {
			var objs []db.Object
			objs, err = d.Dialect.Objects(ctx, d.Catalog(), schema)
			objs = connection.SortedObjects(objs, false)
			if len(objs) > erMaxTables {
				more = len(objs) - erMaxTables
				objs = objs[:erMaxTables]
			}
			for _, o := range objs {
				if err != nil {
					break
				}
				t := &erTable{schema: schema, obj: o}
				t.cols, err = d.Dialect.Columns(ctx, d.Catalog(), schema, o.Name)
				if err == nil {
					var fkErr error
					if t.fks, fkErr = d.Dialect.ForeignKeys(ctx, d.Catalog(), schema, o.Name); fkErr != nil {
						notes = append(notes, foreignKeysNote(o.Name, fkErr))
					}
				}
				tables = append(tables, t)
			}
		}
		return func() {
			e.loading = false
			if err != nil {
				e.err = err.Error()
				return
			}
			e.tables, e.more, e.notes = tables, more, notes
			e.byName = map[string]*erTable{}
			for _, t := range tables {
				e.byName[erKey(t.schema, t.obj.Name)] = t
			}
			switch {
			case e.kept != nil:
				e.place()
			case e.focus != nil:
				e.layoutFocus()
			default:
				e.layout()
			}
		}
	})
}

func (e *Tab) View(c *ui.Context) {
	a := e.a
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	ui.Column(c).Grow(1).Children(func() {
		widgets.Bar(c, "Diagram", func() {
			widgets.BarTitle(c, func() {
				ui.Icon(c, widgets.IconSchema).TextColor(pal.Muted).FontSize(widgets.IconMedium)
				if e.focus != nil {
					ui.Text(c, "Tables linked to "+e.focus.Name+" by foreign keys").Bold()
				} else {
					ui.Text(c, e.schema).Bold()
				}
				ui.Text(c, widgets.Count(len(e.tables), "table")).FontSize(widgets.TextSmall).TextColor(pal.Muted)
				if e.more > 0 {
					ui.Text(c, fmt.Sprintf("(%d more not drawn)", e.more)).FontSize(widgets.TextSmall).TextColor(th.Warning)
				}
				if len(e.notes) > 0 {
					ui.Text(c, "Some links could not be read").FontSize(widgets.TextSmall).TextColor(th.Warning).Tooltip(strings.Join(e.notes, "\n"))
				}
			})
			ui.Spacer(c)
			e.tools(c, a)
		})
		switch {
		case e.loading:
			ui.Row(c).Grow(1).Center().Gap(8).Children(func() {
				ui.Text(c, "Reading the schema…").TextColor(pal.Muted)
			})
			return
		case e.err != "":
			ui.Text(c, e.err).TextColor(th.Danger).Padding(12).Selectable()
			return
		case len(e.tables) == 0:
			ui.Text(c, "No tables in this schema.").TextColor(pal.Muted).Padding(12)
			return
		}
		dots := ui.RGBA(255, 255, 255, 0.05)
		if !th.Dark {
			dots = ui.RGBA(0, 0, 0, 0.07)
		}
		ui.ScrollBoth(c).TrackScroll(&e.scroll).Grow(1).Background(pal.EditorBg).Draw(func(p *ui.Painter, r ui.Rect) {
			// Dots under the tables, moving with them: a surface they are
			// placed on, and moved about. Where the window draws on the
			// CPU, as tests do, a shader costs seconds: none there.
			if p.Accelerated() {
				dotGrid.Draw(p, r, shader.Options{Uniforms: map[string]any{"Color": dots, "Offset": []float32{e.scroll.X, e.scroll.Y}}})
			}
		}).Children(func() {
			e.canvas(c, a)
		})
		// How the canvas works, in its corner rather than in the bar.
		ui.Text(c, "Drag a table by its name; double-click it to open its data.").FontSize(widgets.TextMeta).TextColor(pal.Muted).
			Absolute().Left(14).Bottom(10)
	})
}

// dotGrid draws a dot every 20 DIPs, a DIP across, of Color, the grid
// moved by Offset, the scroll's.
var (
	//go:embed shaders/dotgrid.kage
	dotGridSource string

	dotGrid = shader.MustCompile(dotGridSource)
)

// tools are the diagram's buttons: save it, a new table, read it again,
// arrange it.
func (e *Tab) tools(c *ui.Context, a Host) {
	save := widgets.ToolButton(c, widgets.IconDownload, "Save Image", "Save the diagram as a PNG or SVG image")
	widgets.Unavailable(save, widgets.When(len(e.tables) == 0, "The schema has no tables to draw")).Menu(func(m *ui.Menu) {
		if len(e.tables) == 0 {
			return // without items, the menu does not open
		}
		if m.Item("Save as PNG…").Chosen() {
			e.save(exportPNG)
		}
		if m.Item("Save as SVG…").Chosen() {
			e.save(exportSVG)
		}
	})
	if e.editable() == "" && widgets.ToolButton(c, widgets.IconPlus, "New Table", "Design a new table in "+e.schema).Clicked() {
		designer.OpenNewTable(a, e.conn, e.database, e.schema)
	}
	if widgets.ToolButton(c, widgets.IconRefresh, "Refresh", "Read the schema again, the tables staying where they are").Clicked() {
		e.reload()
	}
	if widgets.ToolButton(c, widgets.IconLayers, "Arrange", "Lay the tables out again").Clicked() {
		if e.focus != nil {
			e.layoutFocus()
		} else {
			e.layout()
		}
	}
}

// canvas draws the tables where they stand, and their links.
func (e *Tab) canvas(c *ui.Context, a Host) {
	w, h := e.extent()
	canvas := ui.Box(c).Size(w, h).Label("ER diagram of " + e.schema)
	// The lines, in the canvas: drawn, and found under the pointer.
	conns := e.connectors(ui.Rect{})
	cardKey := ""
	if i := e.cardLine - 1; i >= 0 && i < len(conns) {
		cardKey = e.linkKey(conns[i])
	}
	px, py, over := canvas.PointerPosition()
	on := -1
	switch {
	case cardKey != "" && widgets.PointerInCard(c) && widgets.HoverCardOpen(c) == cardKey:
		// In the card, the line it is of stays the one pointed at, not
		// one running under the card.
		on = e.cardLine - 1
	case over && e.dragged == nil && e.linking == nil:
		on = linkAt(conns, px, py)
	}
	if on >= 0 && on+1 != e.cardLine {
		e.cardLine, e.cardAt = on+1, ui.Point{X: px, Y: py}
		cardKey = e.linkKey(conns[on])
	}
	// Alt+click on a line shows its card at once.
	if on >= 0 && canvas.PressedInside() && c.Modifiers()&ui.Alt != 0 {
		widgets.ShowCard(c, cardKey)
	}
	e.linkOn = on
	canvas.Draw(func(p *ui.Painter, r ui.Rect) {
		e.drawLinks(p, r, c, conns)
		e.drawLinking(p, r, c)
	})
	canvas.Children(func() {
		for _, t := range e.tables {
			e.box(c, a, t)
		}
		if i := e.cardLine - 1; i >= 0 && i < len(conns) {
			e.linkCardView(c, a, conns[i], cardKey, on == i)
		}
	})
}

// linkKey is the key of a line's card.
func (e *Tab) linkKey(cn erConnector) string {
	return fmt.Sprintf("er:%p:%s\x00%s", e, cn.from.obj.Name, strings.Join(cn.fk.Columns, ","))
}

// linkCardView gives a foreign key's line its card, at the point the
// pointer came on it.
func (e *Tab) linkCardView(c *ui.Context, a Host, cn erConnector, key string, hovered bool) {
	at := e.cardAt
	anchor := ui.Box(c.Key("link card")).Absolute().Left(at.X).Top(at.Y).Size(1, 1).PassThrough()
	widgets.HoverCard(c, anchor, widgets.CardDiagram, key, widgets.CardOptions{Place: widgets.PlaceBelow, Hovered: &hovered}, func(c *ui.Context, card *widgets.Card) {
		fk := cn.fk
		name := fk.Name
		if name == "" {
			name = cn.from.obj.Name + " → " + cn.to.obj.Name
		}
		card.Header(c, widgets.IconKey, widgets.ToneTable, name, "foreign key")
		qualify := func(table string, cols []string) string {
			return table + "." + strings.Join(cols, ", "+table+".")
		}
		card.Rows(c, [][2]string{
			{"From", qualify(cn.from.obj.Name, fk.Columns)},
			{"To", qualify(cn.to.obj.Name, fk.RefColumns)},
			{"On delete", cmp.Or(fk.OnDelete, "NO ACTION")},
			{"On update", cmp.Or(fk.OnUpdate, "NO ACTION")},
		})
		card.Actions(c, func(ac *widgets.CardActions) {
			if ac.Button(c, "Open "+cn.from.obj.Name, "") {
				a.OpenTable(e.conn, e.database, cn.from.obj, host.TablePageData)
			}
			if ac.Button(c, "Open "+cn.to.obj.Name, "") {
				a.OpenTable(e.conn, e.database, cn.to.obj, host.TablePageData)
			}
		})
	})
}

// erMoves are how the arrow keys move a table.
var erMoves = []struct {
	key    ui.Key
	dx, dy float32
}{{ui.KeyLeft, -erStep, 0}, {ui.KeyRight, erStep, 0}, {ui.KeyUp, 0, -erStep}, {ui.KeyDown, 0, erStep}}

func (e *Tab) box(c *ui.Context, a Host, t *erTable) {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	box := ui.Column(c.Key("er-"+t.schema+"."+t.obj.Name)).Absolute().Left(t.x).Top(t.y).Width(erBoxW).Label("Table "+t.obj.Name).
		Radius(widgets.RadiusLarge).Background(th.Background).Border(1, th.Border).Clip().
		Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.2)).Shadow(0, 4, 12, 0, ui.RGBA(0, 0, 0, 0.12))
	box.ContextMenu(func(m *ui.Menu) { e.tableMenu(m, t) })
	box.Children(func() {
		// The header takes the keys: ↵ opens the data, the arrows move
		// the table, and the menu key opens its menu.
		header := ui.Row(c).Height(erHeaderH).Padding(0, 10).Gap(6).Background(pal.GridHeader).
			BorderWidth(0, 0, 1, 0).BorderColor(th.Border).Cursor(ui.CursorMove).
			Focusable().Label("Table " + t.obj.Name + ": ↵ opens its data, the arrows move it")
		focused := e.focus != nil && t.schema == e.focus.Schema && t.obj.Name == e.focus.Name
		if focused || header.Focused() {
			header.Background(widgets.TintStrong(th.Accent))
		}
		if header.Shortcut(0, ui.KeyEnter) {
			a.OpenTable(e.conn, e.database, t.obj, host.TablePageData)
		}
		for _, m := range erMoves {
			if header.Shortcut(0, m.key) {
				t.x, t.y = max(0, t.x+m.dx), max(0, t.y+m.dy)
				e.settle(t)
			}
		}
		header.Children(func() {
			ui.Icon(c, widgets.IconTable).FontSize(widgets.IconSmall).TextColor(widgets.EngineColor(e.conn.Config.Engine))
			name := t.obj.Name
			if t.schema != e.schema {
				name = t.schema + "." + name
			}
			ui.Text(c, name).Bold().FontSize(widgets.TextBody).SingleLine().Grow(1).Shrink(1)
		})
		if dx, dy, ok := header.Dragged(); ok {
			t.x, t.y = max(0, t.x+dx), max(0, t.y+dy)
			e.dragged = t
		} else if e.dragged == t && !header.Pressed() {
			// Dropped: a frame of the drag may not report the press.
			e.dragged = nil
			e.settle(t)
		}
		if header.DoubleClicked() && !focused {
			a.OpenTable(e.conn, e.database, t.obj, host.TablePageData)
		}
		ui.Column(c).PaddingY(4).Children(func() {
			if t.unreadable != "" {
				ui.Text(c, "Its columns could not be read").FontSize(widgets.TextMeta).TextColor(th.Warning).Height(erRowH).Padding(3, 10).
					SingleLine().Tooltip(t.unreadable)
			}
			for i, col := range t.cols {
				if i == erMaxCols {
					ui.Text(c, fmt.Sprintf("+ %d more", len(t.cols)-erMaxCols)).FontSize(widgets.TextMeta).TextColor(pal.Muted).Height(erRowH).Padding(3, 10)
					break
				}
				row := ui.Row(c).Height(erRowH).Padding(0, 10).Gap(6)
				// Every other row tinted, so that a name reads across to
				// its type.
				if i%2 == 1 {
					row.Background(th.Surface)
				}
				if e.editable() == "" {
					row.Cursor(ui.CursorPointer).Tooltip("Drag onto another table to refer to it")
				}
				e.dragColumn(t, col.Name, row)
				row.Children(func() {
					switch {
					case col.PrimaryKey:
						ui.Icon(c, widgets.IconKey).FontSize(widgets.IconSmall).TextColor(c.Theme().Warning).Width(12)
					case isFKColumn(t, col.Name):
						ui.Text(c, "→").FontSize(widgets.TextMeta).TextColor(th.Accent).Width(12)
					default:
						ui.Box(c).Width(12)
					}
					ui.Text(c, col.Name).FontSize(widgets.TextSmall).SingleLine().Grow(1).Shrink(1)
					ui.Text(c, db.ShortType(col.Type)).Font(widgets.MonoFont).FontSize(widgets.TextMeta).TextColor(pal.Muted).SingleLine().MaxWidth(130)
					// The exception named, not the rule, after the type as
					// DDL writes it: most columns hold no NULL, which a
					// weight on each would only repeat.
					if col.Nullable && !col.PrimaryKey {
						ui.Text(c, "NULL").FontSize(widgets.TextMeta).TextColor(pal.Muted.Alpha(0.7)).SingleLine().Shrink(0)
					}
				})
			}
		})
	})
}

func isFKColumn(t *erTable, name string) bool {
	return slices.ContainsFunc(t.fks, func(fk db.ForeignKey) bool { return slices.Contains(fk.Columns, name) })
}
