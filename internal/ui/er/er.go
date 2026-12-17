// Package er is the ER diagram tab and table-neighbour diagram: it lays
// out a schema's tables and foreign-key links, lets users drag tables or
// draw foreign keys, and exports diagrams as PNG or SVG.
package er

import (
	"context"
	_ "embed"
	"fmt"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/designer"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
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
	scroll *ui.ScrollState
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

	// Reactive versions bumped when the diagram's schema/data, table
	// positions, link hover/drag state, or active link card change.
	schemaVer *ui.Signal[uint64]
	posVer    *ui.Signal[uint64]
	linkVer   *ui.Signal[uint64]
	cardVer   *ui.Signal[uint64]

	// Cached connectors at origin, keyed by (schemaVer, posVer).
	connCacheValid  bool
	connCacheSchema uint64
	connCachePos    uint64
	connCache       []erConnector

	// exportLight forces canvas palette reads to stay on the scoped light
	// theme during offscreen PNG export without mutating global activeLook.
	exportLight bool
}

func (e *Tab) init() {
	if e.scroll == nil {
		e.scroll = ui.NewScrollState()
	}
	if e.schemaVer == nil {
		e.linkOn = -1
		e.schemaVer = ui.NewSignal[uint64](0)
	}
	if e.posVer == nil {
		e.posVer = ui.NewSignal[uint64](0)
	}
	if e.linkVer == nil {
		e.linkVer = ui.NewSignal[uint64](0)
	}
	if e.cardVer == nil {
		e.cardVer = ui.NewSignal[uint64](0)
	}
}

func (e *Tab) bumpSchema() {
	if e.schemaVer != nil {
		e.schemaVer.Set(e.schemaVer.Peek() + 1)
	}
}

func (e *Tab) bumpPos() {
	if e.posVer != nil {
		e.posVer.Set(e.posVer.Peek() + 1)
	}
}

func (e *Tab) bumpLink() {
	if e.linkVer != nil {
		e.linkVer.Set(e.linkVer.Peek() + 1)
	}
}

func (e *Tab) bumpCard() {
	if e.cardVer != nil {
		e.cardVer.Set(e.cardVer.Peek() + 1)
	}
}

func (e *Tab) moveTo(t *erTable, x, y float32) {
	t.x, t.y = x, y
	e.bumpPos()
}

// cachedConnectors returns the diagram's connectors at the canvas origin,
// recomputing only when schemaVer or posVer has changed. It peeks versions so
// callers in draw/event handlers do not record untracked signal reads.
func (e *Tab) cachedConnectors() []erConnector {
	var sv, pv uint64
	if e.schemaVer != nil {
		sv = e.schemaVer.Peek()
	}
	if e.posVer != nil {
		pv = e.posVer.Peek()
	}
	if e.connCacheValid && e.connCacheSchema == sv && e.connCachePos == pv {
		return e.connCache
	}
	conns := e.connectors(ui.Rect{})
	e.connCache = conns
	e.connCacheSchema = sv
	e.connCachePos = pv
	e.connCacheValid = true
	return conns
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
	e.init()
	e.load()
	return e
}

func newTab(a Host, cn *connection.Conn, database, schema string) *Tab {
	e := &Tab{a: a, conn: cn, database: database, schema: schema, loading: true}
	e.init()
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
	host.BackgroundResetOnPanic(e.a, func() {
		e.loading = false
		e.bumpSchema()
	}, func() func() {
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
				e.bumpSchema()
				return
			}
			e.tables, e.more, e.notes = tables, more, notes
			e.byName = map[string]*erTable{}
			for _, t := range tables {
				e.byName[erKey(t.schema, t.obj.Name)] = t
			}
			e.linkOn, e.cardLine = -1, 0
			switch {
			case e.kept != nil:
				e.place()
			case e.focus != nil:
				e.layoutFocus()
			default:
				e.layout()
			}
			e.bumpSchema()
			e.bumpPos()
			e.bumpLink()
			e.bumpCard()
		}
	})
}

type bodyKind uint8

const (
	bodyLoading bodyKind = iota
	bodyError
	bodyEmpty
	bodyDiagram
)

func (e *Tab) View() {
	e.init()
	a := e.a
	ui.Column().Style(s.Grow(1)).Children(func() {
		widgets.Bar("Diagram", func() {
			widgets.BarTitle(func() {
				ui.Icon(widgets.IconSchema).Style(s.TextColor(widgets.MutedColor()), s.FontSize(widgets.IconMedium))
				if e.focus != nil {
					ui.Text("Tables linked to " + e.focus.Name + " by foreign keys").Style(s.FontWeight(s.Bold))
				} else {
					ui.Text(e.schema).Style(s.FontWeight(s.Bold))
				}
				ui.Text(func() string {
					_ = e.schemaVer.Get()
					return widgets.Count(len(e.tables), "table")
				}).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
				ui.Show(func() bool {
					_ = e.schemaVer.Get()
					return e.more > 0
				}, func() {
					ui.Text(func() string {
						_ = e.schemaVer.Get()
						return fmt.Sprintf("(%d more not drawn)", e.more)
					}).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(s.Palette.Warning))
				})
				ui.Show(func() bool {
					_ = e.schemaVer.Get()
					return len(e.notes) > 0
				}, func() {
					ui.Text("Some links could not be read").Style(widgets.FontSize(widgets.TextSmall), s.TextColor(s.Palette.Warning)).Tooltip(func() string {
						_ = e.schemaVer.Get()
						return strings.Join(e.notes, "\n")
					})
				})
			})
			ui.Spacer()
			e.tools(a)
		})
		ui.DynamicOn(func() bodyKind {
			_ = e.schemaVer.Get()
			switch {
			case e.loading:
				return bodyLoading
			case e.err != "":
				return bodyError
			case len(e.tables) == 0:
				return bodyEmpty
			default:
				return bodyDiagram
			}
		}, func(kind bodyKind) {
			switch kind {
			case bodyLoading:
				ui.Row().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
					widgets.DelayedSpinner(true, "Reading the schema", 16)
					ui.Text("Reading the schema…").Style(s.TextColor(widgets.MutedColor()))
				})
			case bodyError:
				ui.Text(func() string {
					_ = e.schemaVer.Get()
					return e.err
				}).Style(s.TextColor(s.Palette.Danger), s.Padding(widgets.Pad(widgets.SpaceMD))).Selectable()
			case bodyEmpty:
				widgets.EmptyState(widgets.IconSchema, "No tables in this schema.", "", nil)
			case bodyDiagram:
				e.diagramBody(a)
			}
		})
	})
}

func (e *Tab) diagramBody(a Host) {
	ui.ScrollView().Style(s.Overflow(s.ScrollBoth), s.Grow(1), s.Background(widgets.EditorBgColor())).TrackScroll(e.scroll).Draw(func(p *ui.Painter, r ui.Rect) {
		// Dots under the tables, moving with them: a surface they are
		// placed on, and moved about. Where the window draws on the
		// CPU, as tests do, a shader costs seconds: none there.
		if p.Accelerated() {
			dots := p.Theme().Resolve(s.Palette.Text).Alpha(0.06)
			var sx, sy float32
			ui.Untrack(func() int {
				sx, sy = e.scroll.X(), e.scroll.Y()
				return 0
			})
			dotGrid.Draw(p, r, shader.Options{Uniforms: map[string]any{"Color": dots, "Offset": []float32{sx, sy}}})
		}
	}).Children(func() {
		e.canvas(a)
	})
	// How the canvas works, in its corner rather than in the bar.
	ui.Text("Drag a table by its name; double-click it to open its data.").Style(
		widgets.FontSize(widgets.TextMeta),
		s.TextColor(widgets.MutedColor()),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Radius(widgets.RadiusSmall),
		s.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceSM)),
		s.Position(s.Absolute),
		s.Left(14),
		s.Bottom(10),
	).PassThrough(true)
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
func (e *Tab) tools(a Host) {
	noTables := func() string {
		_ = e.schemaVer.Get()
		return widgets.When(len(e.tables) == 0, "The schema has no tables to draw")
	}
	save := widgets.ToolButton(widgets.IconDownload, "Save Image", "Save the diagram as a PNG or SVG image")
	widgets.Unavailable(save, noTables).Menu(func(m *ui.Menu) {
		if len(e.tables) == 0 {
			return // without items, the menu does not open
		}
		m.Item("Save as PNG…").OnClick(func() {
			e.save(exportPNG)
		})
		m.Item("Save as SVG…").OnClick(func() {
			e.save(exportSVG)
		})
	})
	ui.Show(func() bool { return e.trackEditable() == "" }, func() {
		widgets.ToolButton(widgets.IconPlus, "New Table", "Design a new table in "+e.schema).OnClick(func() {
			designer.OpenNewTable(a, e.conn, e.database, e.schema)
		})
	})
	widgets.ToolButton(widgets.IconRefresh, "Refresh", "Read the schema again, the tables staying where they are").OnClick(func() {
		e.reload()
	})
	widgets.ToolButton(widgets.IconLayers, "Arrange", "Lay the tables out again").OnClick(func() {
		if e.focus != nil {
			e.layoutFocus()
		} else {
			e.layout()
		}
	})
}
