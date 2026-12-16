package widgets

import (
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// HoverSettings are what the user chose of hover cards: none at all, how
// long the pointer rests before one opens, and the surfaces without them.
type HoverSettings struct {
	Off   bool
	Delay time.Duration
	// Hidden holds the surfaces (CardEditor, …) whose cards are off.
	Hidden map[string]bool
}

// The surfaces a hover card shows on, which settings turn off one by one.
const (
	CardEditor  = "editor"
	CardSidebar = "sidebar"
	CardGrid    = "grid" // asked for only (CardOptions.OnRequest): no setting
	CardDiagram = "diagram"
)

// HoverCards are the settings every card follows; the app sets them from
// its settings.
var HoverCards = HoverSettings{Delay: DefaultHoverDelay}

// DefaultHoverDelay is how long the pointer rests on a thing before its
// card opens, as long as a tooltip's.
const DefaultHoverDelay = 600 * time.Millisecond

// Shows reports whether cards show on a surface.
func (h HoverSettings) Shows(surface string) bool { return !h.Off && !h.Hidden[surface] }

const (
	// cardLeaveGrace is how long a card stays once the pointer left its
	// thing and the card, for the pointer to cross the gap between them.
	cardLeaveGrace = 300 * time.Millisecond
	// cardWarm is how soon after a card goes the next one opens at once,
	// as the pointer moves down a list.
	cardWarm = time.Second
	// copiedFor is how long a copy button says the text was copied.
	copiedFor = 1200 * time.Millisecond
)

// CardPlace is where a card opens by the thing it is about.
type CardPlace uint8

const (
	// PlaceAbove opens the card above, or below where there is no room.
	PlaceAbove CardPlace = iota
	// PlaceBelow opens it below, or above where there is no room.
	PlaceBelow
	// PlaceRight opens it at the right, level with the thing's top.
	PlaceRight
)

// hoverState is a window's retained hover-card state: the open card key,
// the pinned card, timers for hover delay and leave grace, and per-card
// state kept across pin/re-renders.
type hoverState struct {
	ctx       *ui.Context
	open      *ui.Signal[string]
	asked     *ui.Signal[bool]
	over      *ui.Signal[bool]
	pinned    *ui.Signal[*pinnedCard]
	prefs     *ui.Signal[HoverSettings]
	hasPrefs  bool
	warmUntil time.Time
	// dismissed is the card a press or Escape closed, until the pointer
	// leaves its thing.
	dismissed string
	// fresh is set until the next frame turn after ShowCard so the press
	// that asked for the card (such as Alt+click) does not dismiss it.
	fresh       bool
	restKey     string
	cancelOpen  func()
	cancelLeave func()
	extra       map[string]any // what a card's content keeps (Keep)
	// content is the last card CardContent built, whose state goes as
	// another is built.
	content string
}

// pinnedCard is a card the user pinned: it stays where it was, in front,
// until closed, built by the function that built it.
type pinnedCard struct {
	key   string
	build func(card *Card)
	wide  bool
	at    ui.Point
	drag  *ui.Signal[ui.Point]
}

var (
	hoverByCtxMu sync.Mutex
	hoverByCtx   = map[*ui.Context]*hoverState{}
)

func hoverOf() *hoverState {
	c := ui.Current()
	hoverByCtxMu.Lock()
	st := hoverByCtx[c]
	if st != nil {
		hoverByCtxMu.Unlock()
		return st
	}
	st = &hoverState{
		ctx:    c,
		open:   ui.NewSignal(""),
		asked:  ui.NewSignal(false),
		over:   ui.NewSignal(false),
		pinned: ui.NewSignal[*pinnedCard](nil),
		prefs:  ui.NewSignalFunc(HoverCards, func(a, b HoverSettings) bool { return false }).OwnedWrite(),
		extra:  map[string]any{},
	}
	hoverByCtx[c] = st
	hoverByCtxMu.Unlock()
	ui.OnCleanup(func() {
		st.stopOpen()
		st.stopLeave()
		hoverByCtxMu.Lock()
		if hoverByCtx[c] == st {
			delete(hoverByCtx, c)
		}
		hoverByCtxMu.Unlock()
	})
	return st
}

// HoverCardHost mounts the window's hover-card host (including the pinned
// card overlay). Call it once in a window's root view.
func HoverCardHost() {
	st := hoverOf()
	ui.DynamicOn(st.pinned.Get, func(p *pinnedCard) {
		if p == nil {
			return
		}
		ui.Overlay(func() {
			panel := ui.ScrollView().Style(
				style.Position(style.Absolute),
				style.Left(p.at.X),
				style.Top(p.at.Y),
				style.MaxHeight(cardMaxHeight),
			)
			CardPanel(panel, p.wide)
			panel.Draggable(p.drag, ui.DraggableOptions{})
			card := &Card{st: st, key: p.key, build: p.build, wide: p.wide, pinned: true}
			panel.Children(func() { p.build(card) })
		})
	})
}

func (st *hoverState) stopOpen() {
	if st.cancelOpen != nil {
		st.cancelOpen()
		st.cancelOpen = nil
	}
}

func (st *hoverState) stopLeave() {
	if st.cancelLeave != nil {
		st.cancelLeave()
		st.cancelLeave = nil
	}
}

// SetHoverCards sets the hover-card preferences for the current window.
func SetHoverCards(s HoverSettings) {
	st := hoverOf()
	st.hasPrefs = true
	st.prefs.Set(s)
}

func (st *hoverState) hoverPrefsPeek() HoverSettings {
	if st.hasPrefs {
		return st.prefs.Peek()
	}
	return HoverCards
}

// HoverCardsOf returns the hover-card preferences for the current window,
// falling back to the package default HoverCards when none were set.
func HoverCardsOf() HoverSettings {
	st := hoverOf()
	prefs := st.prefs.Get()
	if st.hasPrefs {
		return prefs
	}
	return HoverCards
}

// openCard opens key immediately, replacing any previously open card.
func (st *hoverState) openCard(key string, now time.Time) {
	st.stopOpen()
	st.stopLeave()
	prev := st.open.Peek()
	if prev != "" && prev != key {
		st.forget(prev)
	}
	st.warmUntil = now.Add(cardWarm)
	st.over.Set(false)
	st.asked.Set(false)
	st.open.Set(key)
}

// close closes the open card; warm, the next one opens at once.
func (st *hoverState) close(now time.Time, warm bool) {
	st.stopLeave()
	if prev := st.open.Peek(); prev != "" {
		if warm {
			st.warmUntil = now.Add(cardWarm)
		}
		st.forget(prev)
	}
	st.over.Set(false)
	st.asked.Set(false)
	st.open.Set("")
}

func (st *hoverState) scheduleLeave(key string, anchorHovered func() bool) {
	st.stopLeave()
	st.cancelLeave = st.ctx.After(cardLeaveGrace, func() {
		st.cancelLeave = nil
		if st.open.Peek() == key && !st.asked.Peek() && !anchorHovered() && !st.over.Peek() {
			st.close(st.ctx.Now(), true)
		}
	})
}

// ShowCard opens the card of key at once, as a menu's Show Card or an
// Alt+click asks: it shows by its thing, built with HoverCard as for a
// rest, and stays until Escape, a press outside it, or another card.
func ShowCard(key string) {
	c := ui.Current()
	st := hoverOf()
	if st.open.Peek() != key {
		st.close(c.Now(), false)
	}
	st.stopOpen()
	st.stopLeave()
	st.dismissed = ""
	st.fresh = true
	st.asked.Set(true)
	st.open.Set(key)
	c.Post(func() { st.fresh = false })
}

// forget drops what a card kept, unless it still shows, pinned.
func (st *hoverState) forget(key string) {
	if p := st.pinned.Peek(); p != nil && p.key == key {
		return
	}
	prefix := key + "\x00"
	maps.DeleteFunc(st.extra, func(k string, _ any) bool { return strings.HasPrefix(k, prefix) })
}

// CardOptions are where a card opens and how.
type CardOptions struct {
	Place CardPlace
	// Wide is for content that needs room, as a JSON document.
	Wide bool
	// Edge, with PlaceRight, is a window's x the card opens past: past the
	// sidebar a row is in, so as not to cover it.
	Edge float32
	// EdgeFunc, when set, overrides Edge lazily when the card opens.
	EdgeFunc func() float32
	// OnRequest opens the card only when ShowCard asks, never as the
	// pointer rests, as a grid's, whose cells the pointer crosses all the
	// time; the settings, of cards on hover, do not apply to it.
	OnRequest bool
	// Hovered, when set, reports reactively whether the pointer is on the
	// thing, for a thing that is no element, as a line a canvas draws: the
	// card opens by anchor, a box where the pointer came on it.
	Hovered func() bool
}

// HoverCard gives anchor a card that build fills, opened once the pointer
// rests on anchor (HoverCards.Delay), or at once while another card just
// showed, as the pointer moves down a list. The pointer may go into the
// card, to click its buttons or select its text; it closes a moment after
// the pointer left both, on a press on anchor, or on Escape. key tells
// the card from the others of the window, as "table:shop.orders".
func HoverCard(anchor ui.Element, surface, key string, o CardOptions, build func(card *Card)) {
	c := ui.Current()
	st := hoverOf()
	isHovered := false
	onHoverChange := func(in bool) {
		isHovered = in
		if in {
			prefs := st.hoverPrefsPeek()
			if o.OnRequest || !prefs.Shows(surface) {
				return
			}
			if st.dismissed == key {
				return
			}
			if p := st.pinned.Peek(); p != nil && p.key == key {
				return
			}
			if st.open.Peek() == key {
				st.stopLeave()
				return
			}
			st.stopOpen()
			now := c.Now()
			if st.open.Peek() != "" || now.Before(st.warmUntil) || prefs.Delay <= 0 {
				st.openCard(key, now)
				return
			}
			st.restKey = key
			st.cancelOpen = c.After(prefs.Delay, func() {
				st.cancelOpen = nil
				if st.restKey == key && isHovered && st.dismissed != key {
					if p := st.pinned.Peek(); p == nil || p.key != key {
						st.openCard(key, c.Now())
					}
				}
			})
			return
		}
		if st.dismissed == key {
			st.dismissed = ""
		}
		if st.restKey == key {
			st.stopOpen()
			st.restKey = ""
		}
		if st.open.Peek() == key && !st.asked.Peek() && !st.over.Peek() {
			st.scheduleLeave(key, func() bool { return isHovered })
		}
	}
	if o.Hovered != nil {
		ui.Watch(o.Hovered, func(in, _ bool) { onHoverChange(in) })
	} else {
		anchor.OnHover(onHoverChange)
		anchor.OnPressInside(func() {
			// Presses inside the attached card panel also route through
			// anchor via overAnchors; ignore them while the pointer is in
			// the card so card buttons (Copy, Pin, Open) receive clicks.
			if st.asked.Peek() || st.over.Peek() {
				return
			}
			st.dismissed = key
			if st.open.Peek() == key {
				st.close(c.Now(), true)
			}
		})
	}
	ui.OnCleanup(func() {
		if st.restKey == key {
			st.stopOpen()
			st.restKey = ""
		}
		if st.open.Peek() == key {
			c.Post(func() {
				if st.open.Peek() == key {
					st.close(c.Now(), false)
				}
			})
		}
	})
	ui.Show(func() bool { return st.open.Get() == key }, func() {
		place := cardPlacement(c, anchor, o)
		ui.AttachTo(anchor, place, func(panel ui.Element) {
			CardPanel(panel, o.Wide)
			panel.OnHover(func(in bool) {
				st.over.Set(in)
				if in {
					st.stopLeave()
				} else if st.open.Peek() == key && !st.asked.Peek() && !isHovered {
					st.scheduleLeave(key, func() bool { return isHovered })
				}
			})
			panel.OverlayShortcut(0, ui.KeyEscape, func() {
				st.dismissed = key
				st.close(c.Now(), true)
			})
			panel.OnPressOutside(func() {
				if st.asked.Peek() && !st.fresh {
					st.dismissed = key
					st.close(c.Now(), true)
				}
			})
			scroll := ui.ScrollView().Style(style.MaxHeight(cardMaxHeight))
			card := &Card{st: st, key: key, build: build, wide: o.Wide}
			scroll.Children(func() { build(card) })
		})
	})
}

func cardPlacement(c *ui.Context, anchor ui.Element, o CardOptions) ui.Placement {
	gap := ui.Untrack(func() float32 { return c.Theme().Space(1) })
	switch o.Place {
	case PlaceBelow:
		return ui.Placement{Side: ui.SideBottom, Align: style.Start, Offset: gap}
	case PlaceRight:
		edge := o.Edge
		if o.EdgeFunc != nil {
			edge = o.EdgeFunc()
		}
		bounds := anchor.Bounds()
		offset := max(gap, edge+gap-(bounds.X+bounds.W))
		if w := c.Size().Peek().Width; w > 0 && bounds.X+bounds.W+offset+cardWidth(o.Wide) > w {
			return ui.Placement{Side: ui.SideBottom, Align: style.Start, Offset: gap}
		}
		return ui.Placement{Side: ui.SideRight, Align: style.Start, Offset: offset}
	default:
		return ui.Placement{Side: ui.SideTop, Align: style.Start, Offset: gap}
	}
}

// HoverCardOpenPeek reports the key of the window's open card without
// subscribing.
func HoverCardOpenPeek() string { return hoverOf().open.Peek() }

// PointerInCard reports reactively whether the pointer is inside the
// window's open card.
func PointerInCard() bool {
	st := hoverOf()
	return st.open.Get() != "" && st.over.Get()
}

// PointerInCardPeek reports without subscribing whether the pointer is
// inside the window's open card.
func PointerInCardPeek() bool {
	st := hoverOf()
	return st.open.Peek() != "" && st.over.Peek()
}

// CardWidth is the width of a card, and of a wide one; cardMaxHeight the
// most a card takes before it scrolls.
const (
	CardWidth     = 360
	WideCardWidth = 520
	cardMaxHeight = 380
)

func cardWidth(wide bool) float32 {
	if wide {
		return WideCardWidth
	}
	return CardWidth
}

// CardContent builds a card's content into the element being built,
// where something else decides when it shows, as the editor's hover;
// close closes it, as the card's buttons do.
func CardContent(key string, close func(), build func(card *Card)) {
	st := hoverOf()
	if st.content != key {
		st.forget(st.content)
		st.content = key
	}
	card := &Card{st: st, key: key, build: build, onClose: close}
	build(card)
}

// CardPanel gives a panel the look of a card, that of the app's menus.
func CardPanel(panel ui.Element, wide bool) {
	c := ui.Current()
	panel.Style(
		style.Width(cardWidth(wide)),
		style.Radius(func() float32 { return c.Theme().Radius + 2 }),
		style.Background(style.Palette.Background),
		style.BorderWidth(1),
		style.BorderColor(style.Palette.Border),
		style.Shadow(style.BoxShadow{X: 0, Y: 8, Blur: 28, Spread: 0, Color: style.RGBA(0, 0, 0, 0.22)}),
		style.FontSize(TextBody),
		cardMotion,
	).Role(ui.RoleDialog)
}

// CardScroll is the scroll a card's content goes in where its panel is
// no scroll of its own, as the editor's hover.
func CardScroll() ui.Element {
	return ui.ScrollView().Style(style.MaxHeight(cardMaxHeight))
}

// cardMotion fades a card in, quickly, and at once under reduced motion,
// which MyGo's transitions follow.
var cardMotion = style.Of(
	ui.Animate(&ui.Transition{Opacity: true, Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}}),
	style.Enter(style.Opacity(0)),
)
