package app

import (
	"dgopher/internal/keymap"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Parts of the window a stop of the tour shows, by the elements laid out in
// the window.
const (
	tourSidebar   = "sidebar"
	tourWorkspace = "workspace"
)

// tourState is the guided tour: whether it shows, its stop, and the elements
// of the parts of the window it highlights.
type tourState struct {
	active *ui.Signal[bool]
	stop   *ui.Signal[int]
	parts  map[string]ui.Element
}

func (t *tourState) init() {
	if t.active == nil {
		t.active = ui.NewSignal(false)
		t.stop = ui.NewSignal(0)
	}
}

func (t *tourState) partRect(name string) (ui.Rect, bool) {
	if name == "" || t.parts == nil {
		return ui.Rect{}, false
	}
	el, ok := t.parts[name]
	if !ok || !el.Valid() {
		return ui.Rect{}, false
	}
	r := el.Bounds()
	return r, r.W > 0 && r.H > 0
}

// tourStop is a stop of the guided tour: the part of the window it shows,
// "" for none, what it says, and what it offers to do.
type tourStop struct {
	part        string
	title, text string
	action      string
	run         func(a *App)
}

// tourStops are the stops of the tour, the keys named as they are set.
func tourStops() []tourStop {
	return []tourStop{
		{title: "Welcome to DGopher", text: "A minute on how it works. Esc ends the tour, which the start page and the palette offer again."},
		{part: tourSidebar, title: "Projects and connections",
			text: "Every connection belongs to a project: a folder whose dgopher.json the team shares through Git, " +
				"passwords kept out of it. The navigator lists each connection's schemas and tables; " +
				keymap.Hint("Open Table", keymap.OpenTable) + " opens one, or a query file, by name."},
		{part: tourWorkspace, title: "Editors and results",
			text: keymap.Hint("Running", keymap.Run) + " runs the statement at the caret, which blank lines and semicolons end. " +
				"Its rows show below in a grid: edit cells, then review the SQL before it is applied."},
		{title: "Every command, by name",
			text: keymap.Hint("The palette", keymap.Palette) + " lists every command, connection, table and snippet; " +
				keymap.Hint("Open Table", keymap.OpenTable) + " finds a table by its name.",
			action: "Open the Palette", run: func(a *App) { a.openPalette(false) }},
		{title: "Careful with production",
			text: "A connection's environment colors it. A production one asks before every write, can be read-only, " +
				"and every statement goes to the history and the audit log."},
		{title: "Try it",
			text: "The sample database is a small shop in SQLite, made on this computer. " +
				keymap.Hint("The list of keys", keymap.ShortcutsList) + " shows every key; Settings change them, the theme, the fonts, and turn on Vim's.",
			action: "Open the Sample Database", run: func(a *App) { a.openSample() }},
	}
}

// tourPart keeps a part of the window for the tour to highlight.
func (a *App) tourPart(name string, e ui.Element) {
	if a.tour.parts == nil {
		a.tour.parts = map[string]ui.Element{}
	}
	a.tour.parts[name] = e
	ui.OnCleanup(func() {
		if a.tour.parts[name] == e {
			delete(a.tour.parts, name)
		}
	})
}

// startTour starts the tour at its first stop.
func (a *App) startTour() {
	a.tour.init()
	a.tour.stop.Set(0)
	a.tour.active.Set(true)
}

// endTour ends the tour, which the start page then stops offering.
func (a *App) endTour() {
	a.tour.init()
	a.tour.active.Set(false)
	if !a.settings.TourDone {
		a.settings.TourDone = true
		a.SaveSettings()
		a.notifySettingsChanged()
	}
}

// tourOverlay mounts the guided tour while active.
func (a *App) tourOverlay() {
	a.tour.init()
	ui.Show(a.tour.active, a.tourView)
}

// tourView shows the tour's stop: the window dimmed but for the part it
// shows, and a card saying what it is, beside it.
func (a *App) tourView() {
	c := ui.Current()
	size := c.Size()

	ui.Overlay(func() {
		// The window under the tour takes no pointer, scroll, or background
		// shortcuts, and shows dimmed.
		backdrop := ui.Box().Style(
			s.Position(s.Absolute), s.Left(0), s.Top(0),
			s.Dynamic(func() s.Attr {
				sz := size.Get()
				return s.Of(s.Width(sz.Width), s.Height(sz.Height))
			}),
		).Modal().OverlayShortcut(0, ui.KeyEscape, a.endTour)
		keymap.ScopeElement(backdrop, keymap.Dialog)
		backdrop.OnPointer(func(ui.PointerEvent) {})
		backdrop.OnPinch(func(ev ui.Pinch) { widgets.HandleZoomPinch(c, ev) })
		backdrop.OnScroll(func(ev ui.ScrollEvent) bool {
			widgets.HandleZoomScroll(c, ev)
			return true
		})
		backdrop.Draw(func(p *ui.Painter, r ui.Rect) {
			stops := tourStops()
			idx := min(max(a.tour.stop.Peek(), 0), len(stops)-1)
			part, shown := a.tour.partRect(stops[idx].part)
			dim := p.Theme().Resolve(widgets.BackdropDim)
			if !shown {
				p.Fill(r, dim, 0)
				return
			}
			p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: part.Y - r.Y}, dim, 0)
			p.Fill(ui.Rect{X: r.X, Y: part.Y + part.H, W: r.W, H: r.Y + r.H - part.Y - part.H}, dim, 0)
			p.Fill(ui.Rect{X: r.X, Y: part.Y, W: part.X - r.X, H: part.H}, dim, 0)
			p.Fill(ui.Rect{X: part.X + part.W, Y: part.Y, W: r.X + r.W - part.X - part.W, H: part.H}, dim, 0)
			p.Border(part, p.Theme().Accent, 2, 6)
		})
		ui.Effect(func() {
			_ = a.tour.stop.Get()
			_ = size.Get()
			backdrop.Repaint()
		})

		backdrop.Children(func() {
			type tourKey struct {
				stop int
				ver  uint64
			}
			ui.DynamicOn(func() tourKey {
				return tourKey{stop: a.tour.stop.Get(), ver: keymap.Version()}
			}, func(tk tourKey) {
				stops := tourStops()
				idx := min(max(tk.stop, 0), len(stops)-1)
				stop := stops[idx]
				const cardW = 360
				cardPos := s.Dynamic(func() s.Attr {
					sz := size.Get()
					w, h := sz.Width, sz.Height
					part, shown := a.tour.partRect(stop.part)
					x, y := (w-cardW)/2, h/3
					if shown {
						// Beside the part, on the side with room, else over it.
						switch {
						case part.X+part.W+cardW+24 <= w:
							x, y = part.X+part.W+16, part.Y+24
						case part.X-cardW-16 >= 0:
							x, y = part.X-cardW-16, part.Y+24
						default:
							x, y = part.X+(part.W-cardW)/2, part.Y+24
						}
					}
					return s.Of(s.Left(x), s.Top(y))
				})
				ui.Column().Style(
					s.Position(s.Absolute), cardPos, s.Width(cardW),
					s.Padding(widgets.Pad(widgets.SpaceLG)), s.Gap(widgets.Space(widgets.SpaceMD)), s.Radius(widgets.RadiusLarge),
					s.Background(s.Palette.Background), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
				).Role(ui.RoleDialog).Label(stop.title).Children(func() {
					ui.Textf("%d of %d", idx+1, len(stops)).Style(widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()))
					ui.Text(stop.title).Style(widgets.FontSize(widgets.TextTitle), s.FontWeight(s.Bold))
					ui.Text(stop.text).Style(widgets.FontSize(widgets.TextBody))
					// A stop's own button has a line of its own: beside End Tour,
					// Back and Next it did not fit the card, and they keep their
					// places from stop to stop.
					if stop.action != "" {
						ui.Button(stop.action).Style(s.AlignSelf(s.Start)).OnClick(func() {
							a.endTour()
							stop.run(a)
						})
					}
					ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.PaddingTop(widgets.Space(widgets.SpaceXS))).Children(func() {
						ui.Button("End Tour").OnClick(a.endTour)
						ui.Spacer()
						if idx > 0 {
							widgets.Appear(ui.Button("Back").Key("back")).OnClick(func() {
								a.tour.stop.Set(idx - 1)
							})
						}
						last := idx == len(stops)-1
						label := "Next"
						if last {
							label = "Done"
						}
						next := widgets.MorphPrimaryButton(label).Key("next").AutoFocus().OnClick(func() {
							if last {
								a.endTour()
							} else {
								a.tour.stop.Set(idx + 1)
							}
						})
						c.Post(func() {
							if next.Valid() {
								next.Focus()
							}
						})
					})
				})
			})
		})
	})
}
