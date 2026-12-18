package er

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// canvas draws the tables where they stand, and their links.
func (e *Tab) canvas(a Host) {
	e.init()
	c := ui.Current()
	canvas := ui.Box().Style(
		s.Width(func() float32 {
			_ = e.schemaVer.Get()
			_ = e.posVer.Get()
			w, _ := e.extent()
			return w
		}),
		s.Height(func() float32 {
			_ = e.schemaVer.Get()
			_ = e.posVer.Get()
			_, h := e.extent()
			return h
		}),
	).Label("ER diagram of " + e.schema)

	var overCanvas bool
	var lastX, lastY float32
	updateHover := func() {
		conns := e.cachedConnectors()
		cardKey := ""
		if i := e.cardLine - 1; i >= 0 && i < len(conns) {
			cardKey = e.linkKey(conns[i])
		}
		on := -1
		switch {
		case cardKey != "" && widgets.PointerInCardPeek() && widgets.HoverCardOpenPeek() == cardKey:
			// In the card, the line it is of stays the one pointed at, not
			// one running under the card.
			on = e.cardLine - 1
		case overCanvas && e.dragged == nil && e.linking == nil:
			on = linkAt(conns, lastX, lastY)
		}
		if on >= 0 && on+1 != e.cardLine {
			e.cardLine, e.cardAt = on+1, ui.Point{X: lastX, Y: lastY}
			e.bumpCard()
		}
		if e.linkOn != on {
			e.linkOn = on
			e.bumpLink()
		}
	}
	canvas.OnPointerMove(func(px, py float32) {
		overCanvas, lastX, lastY = true, px, py
		updateHover()
	})
	canvas.OnHover(func(in bool) {
		overCanvas = in
		if !in {
			updateHover()
		}
	})
	ui.Watch(widgets.PointerInCard, func(_, _ bool) {
		updateHover()
	})
	// Alt+click on a line shows its card at once.
	canvas.OnPressInside(func() {
		if e.linkOn >= 0 && c.Modifiers()&ui.Alt != 0 {
			conns := e.cachedConnectors()
			if e.linkOn < len(conns) {
				widgets.ShowCard(e.linkKey(conns[e.linkOn]))
			}
		}
	})
	canvas.Draw(func(p *ui.Painter, r ui.Rect) {
		conns := e.cachedConnectors()
		e.drawLinks(p, r, conns)
		e.drawLinking(p, r)
	})
	ui.Effect(func() {
		_ = e.schemaVer.Get()
		_ = e.posVer.Get()
		_ = e.linkVer.Get()
		canvas.Repaint()
	})
	canvas.Children(func() {
		ui.DynamicOn(e.schemaVer.Get, func(uint64) {
			for _, t := range e.tables {
				e.box(a, t)
			}
		})
		ui.DynamicOn(func() string {
			_ = e.schemaVer.Get()
			_ = e.cardVer.Get()
			conns := e.cachedConnectors()
			if i := e.cardLine - 1; i >= 0 && i < len(conns) {
				return e.linkKey(conns[i])
			}
			return ""
		}, func(cardKey string) {
			if cardKey == "" {
				return
			}
			conns := e.cachedConnectors()
			i := e.cardLine - 1
			if i < 0 || i >= len(conns) {
				return
			}
			e.linkCardView(a, conns[i], cardKey, i)
		})
	})
}

// linkKey is the key of a line's card.
func (e *Tab) linkKey(cn erConnector) string {
	return fmt.Sprintf("er:%p:%s\x00%s", e, cn.from.obj.Name, strings.Join(cn.fk.Columns, ","))
}

// linkCardView gives a foreign key's line its card, at the point the
// pointer came on it.
func (e *Tab) linkCardView(a Host, cn erConnector, key string, lineIdx int) {
	anchor := ui.Box().Key("link card").Style(
		s.Position(s.Absolute),
		s.Left(func() float32 {
			_ = e.cardVer.Get()
			return e.cardAt.X
		}),
		s.Top(func() float32 {
			_ = e.cardVer.Get()
			return e.cardAt.Y
		}),
		s.Width(1),
		s.Height(1),
	).PassThrough(true)
	hovered := func() bool {
		_ = e.linkVer.Get()
		return e.linkOn == lineIdx
	}
	widgets.HoverCard(anchor, widgets.CardDiagram, key, widgets.CardOptions{Place: widgets.PlaceBelow, Hovered: hovered}, func(card *widgets.Card) {
		fk := cn.fk
		name := fk.Name
		if name == "" {
			name = cn.from.obj.Name + " → " + cn.to.obj.Name
		}
		card.Header(widgets.IconKey, widgets.ToneTable, name, "foreign key")
		qualify := func(table string, cols []string) string {
			return table + "." + strings.Join(cols, ", "+table+".")
		}
		card.Rows([][2]string{
			{"From", qualify(cn.from.obj.Name, fk.Columns)},
			{"To", qualify(cn.to.obj.Name, fk.RefColumns)},
			{"On delete", cmp.Or(fk.OnDelete, "NO ACTION")},
			{"On update", cmp.Or(fk.OnUpdate, "NO ACTION")},
		})
		card.Actions(func(ac *widgets.CardActions) {
			ac.Button("Open "+cn.from.obj.Name, "", func() {
				a.OpenTable(e.conn, e.database, cn.from.obj, host.TablePageData)
			})
			ac.Button("Open "+cn.to.obj.Name, "", func() {
				a.OpenTable(e.conn, e.database, cn.to.obj, host.TablePageData)
			})
		})
	})
}

// erMoves are how the arrow keys move a table.
var erMoves = []struct {
	key    ui.Key
	dx, dy float32
}{{ui.KeyLeft, -erStep, 0}, {ui.KeyRight, erStep, 0}, {ui.KeyUp, 0, -erStep}, {ui.KeyDown, 0, erStep}}

func (e *Tab) box(a Host, t *erTable) {
	c := ui.Current()
	box := ui.Column().Key("er-"+t.schema+"."+t.obj.Name).Style(
		s.Position(s.Absolute),
		s.Left(func() float32 {
			_ = e.posVer.Get()
			return t.x
		}),
		s.Top(func() float32 {
			_ = e.posVer.Get()
			return t.y
		}),
		s.Width(erBoxW),
		s.Radius(widgets.RadiusLarge),
		s.Background(s.Palette.Background),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Overflow(s.Clip),
		s.Dynamic(func() s.Attr {
			_ = e.posVer.Get()
			if e.dragged == t {
				return widgets.ShadowPopover
			}
			return widgets.ShadowCard
		}),
	).Label("Table " + t.obj.Name)

	box.ContextMenu(func(m *ui.Menu) { e.tableMenu(m, t) })
	box.Children(func() {
		// The header takes the keys: ↵ opens the data, the arrows move
		// the table, and the menu key opens its menu.
		focused := e.focus != nil && t.schema == e.focus.Schema && t.obj.Name == e.focus.Name
		header := ui.Row().Focusable().Label("Table " + t.obj.Name + ": ↵ opens its data, the arrows move it")
		header.Style(
			s.Height(erHeaderH),
			s.Padding(widgets.PadBarY, widgets.PadBarX),
			s.Gap(widgets.Space(widgets.SpaceSM)),
			s.Align(s.Center),
			s.Background(func() s.Color {
				if focused || header.Focused() {
					return widgets.TintStrong(s.Palette.Accent)
				}
				if e.exportLight {
					return s.Palette.Surface
				}
				return widgets.PaletteFor(c).GridHeader
			}),
			s.BorderColor(s.Palette.Border),
			s.Cursor(s.CursorMove),
			s.BorderWidth(0, 0, 1, 0),
		)
		header.OnShortcut(0, ui.KeyEnter, func() {
			a.OpenTable(e.conn, e.database, t.obj, host.TablePageData)
		})
		for _, m := range erMoves {
			m := m
			header.OnShortcut(0, m.key, func() {
				t.x, t.y = max(0, t.x+m.dx), max(0, t.y+m.dy)
				e.settle(t)
				e.bumpPos()
			})
		}
		var pressing, moved bool
		var startWin, startPos ui.Point
		header.OnPointer(func(ev ui.PointerEvent) {
			switch ev.Kind {
			case ui.PointerPress:
				if ev.Button != 0 {
					return
				}
				if ev.Clicks == 2 && !focused {
					a.OpenTable(e.conn, e.database, t.obj, host.TablePageData)
					return
				}
				pressing, moved = true, false
				startWin = ev.Window
				startPos = ui.Point{X: t.x, Y: t.y}
			case ui.PointerMove:
				if !pressing {
					return
				}
				dx, dy := ev.Window.X-startWin.X, ev.Window.Y-startWin.Y
				if !moved && dx*dx+dy*dy < 9 {
					return
				}
				moved = true
				t.x, t.y = max(0, startPos.X+dx), max(0, startPos.Y+dy)
				e.dragged = t
				if e.linkOn != -1 {
					e.linkOn = -1
					e.bumpLink()
				}
				e.bumpPos()
			case ui.PointerRelease, ui.PointerCancel:
				if !pressing {
					return
				}
				pressing = false
				if e.dragged == t {
					e.dragged = nil
					e.settle(t)
					e.bumpPos()
				}
			}
		})
		header.Children(func() {
			ui.Icon(widgets.IconTable).Style(s.FontSize(widgets.IconSmall), s.TextColor(widgets.EngineColor(e.conn.Config.Engine)))
			name := t.obj.Name
			if t.schema != e.schema {
				name = t.schema + "." + name
			}
			ui.Text(name).Style(s.FontWeight(s.Bold), widgets.FontSize(widgets.TextBody), s.SingleLine(true), s.Grow(1), s.Shrink(1))
		})
		ui.Column().Style(s.Padding(widgets.Pad(widgets.SpaceXS, 0))).Children(func() {
			if t.unreadable != "" {
				ui.Text("Its columns could not be read").Style(widgets.FontSize(widgets.TextMeta), s.TextColor(s.Palette.Warning), s.Height(erRowH), s.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceMD)), s.SingleLine(true)).Tooltip(t.unreadable)
			}
			for i, col := range t.cols {
				if i == erMaxCols {
					ui.Textf("+ %d more", len(t.cols)-erMaxCols).Style(widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()), s.Height(erRowH), s.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceMD)))
					break
				}
				row := ui.Row().Style(s.Height(erRowH), s.Padding(widgets.Pad(0, widgets.SpaceMD)), s.Gap(widgets.Space(widgets.SpaceSM)))
				// Every other row tinted, so that a name reads across to
				// its type.
				if i%2 == 1 {
					row.Style(s.Background(s.Palette.Surface))
				}
				row.Style(s.Dynamic(func() s.Attr {
					if e.trackEditable() == "" {
						return s.Cursor(s.CursorPointer)
					}
					return s.Of()
				})).Tooltip(func() string {
					if e.trackEditable() == "" {
						return "Drag onto another table to refer to it"
					}
					return ""
				})
				e.dragColumn(t, col.Name, row)
				row.Children(func() {
					switch {
					case col.PrimaryKey:
						ui.Icon(widgets.IconKey).Style(s.FontSize(widgets.IconSmall), s.TextColor(s.Palette.Warning), s.Width(12))
					case isFKColumn(t, col.Name):
						ui.Text("→").Style(widgets.FontSize(widgets.TextMeta), s.TextColor(s.Palette.Accent), s.Width(12))
					default:
						ui.Box().Style(s.Width(12))
					}
					ui.Text(col.Name).Style(widgets.FontSize(widgets.TextSmall), s.SingleLine(true), s.Grow(1), s.Shrink(1))
					ui.Text(db.ShortType(col.Type)).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()), s.SingleLine(true), s.MaxWidth(130))
					// The exception named, not the rule, after the type as
					// DDL writes it: most columns hold no NULL, which a
					// weight on each would only repeat.
					if col.Nullable && !col.PrimaryKey {
						ui.Text("NULL").Style(widgets.FontSize(widgets.TextMeta), s.TextColor(func() s.Color { return c.Theme().TextMuted.Alpha(0.7) }), s.SingleLine(true), s.NoShrink(true))
					}
				})
			}
		})
	})
}

func isFKColumn(t *erTable, name string) bool {
	return slices.ContainsFunc(t.fks, func(fk db.ForeignKey) bool { return slices.Contains(fk.Columns, name) })
}
