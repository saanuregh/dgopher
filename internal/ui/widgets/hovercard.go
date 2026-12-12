package widgets

import (
	"maps"
	"strings"
	"time"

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

// hoverState is a window's cards: the one open, the one pinned, the
// thing the pointer rests on, and what each card keeps while it shows.
type hoverState struct {
	open      string // the key of the card open, "" for none
	leftAt    time.Time
	warmUntil time.Time
	// dismissed is the card a press or Escape closed, until the pointer
	// leaves its thing.
	dismissed string
	// rest is the thing the pointer rests on, since restSince, where it was
	// then: a scroll moving another thing under the pointer starts a rest.
	rest      string
	restSince time.Time
	restAt    ui.Rect
	// restSeen and openSeen are set as the frame builds the thing rested
	// on and that of the open card; FinishCards drops those not built.
	restSeen, openSeen bool
	// over is set while the pointer is in the open card; asked, while the
	// card open was asked for (ShowCard) rather than rested on, which
	// keeps it until Escape or a press outside it.
	over, asked bool
	// fresh is set until the card asked for is first built: the press
	// that asked for it, as an Alt+click, closes nothing.
	fresh    bool
	pinned   *pinnedCard
	copied   map[string]time.Time // by card key and label
	expanded map[string]bool      // the cards whose "+ N more" was clicked
	filters  map[string]*string   // the column filters typed, by card
	pages    map[string]int       // the page of a card's pages (overloads)
	extra    map[string]any       // what a card's content keeps (Keep)
	// content is the last card CardContent built, whose state goes as
	// another is built.
	content  string
	hasPrefs bool
	prefs    HoverSettings
}

// pinnedCard is a card the user pinned: it stays where it was, in front,
// until closed, built by the function that built it.
type pinnedCard struct {
	key   string
	build func(c *ui.Context, card *Card)
	wide  bool
	at    ui.Point
	drag  ui.Point
}

func hoverOf(c *ui.Context) *hoverState {
	return ui.Local(c.Root(), "hover cards", func() hoverState {
		return hoverState{copied: map[string]time.Time{}, expanded: map[string]bool{}, filters: map[string]*string{},
			pages: map[string]int{}, extra: map[string]any{}}
	})
}

// SetHoverCards sets the hover-card preferences for c's window.
func SetHoverCards(c *ui.Context, s HoverSettings) {
	st := hoverOf(c)
	st.prefs, st.hasPrefs = s, true
}

func (st *hoverState) hoverPrefs() HoverSettings {
	if st.hasPrefs {
		return st.prefs
	}
	return HoverCards
}

// HoverCardsOf returns the hover-card preferences for c's window,
// falling back to the package default HoverCards when none were set.
func HoverCardsOf(c *ui.Context) HoverSettings {
	if c != nil {
		return hoverOf(c).hoverPrefs()
	}
	return HoverCards
}

// close closes the open card; warm, the next one opens at once.
func (st *hoverState) close(now time.Time, warm bool) {
	if st.open != "" {
		if warm {
			st.warmUntil = now.Add(cardWarm)
		}
		st.forget(st.open)
	}
	st.open, st.leftAt, st.over, st.asked = "", time.Time{}, false, false
}

// ShowCard opens the card of key at once, as a menu's Show Card or an
// Alt+click asks: it shows by its thing, built with HoverCard as for a
// rest, and stays until Escape, a press outside it, or another card.
func ShowCard(c *ui.Context, key string) {
	st := hoverOf(c)
	if st.open != key {
		st.close(c.Now(), false)
	}
	st.open, st.asked, st.dismissed, st.leftAt, st.fresh = key, true, "", time.Time{}, true
	c.Invalidate()
}

// forget drops what a card kept, unless it still shows, pinned.
func (st *hoverState) forget(key string) {
	if st.pinned != nil && st.pinned.key == key {
		return
	}
	prefix := key + "\x00"
	maps.DeleteFunc(st.copied, func(k string, _ time.Time) bool { return strings.HasPrefix(k, prefix) })
	maps.DeleteFunc(st.extra, func(k string, _ any) bool { return strings.HasPrefix(k, prefix) })
	delete(st.expanded, key)
	delete(st.filters, key)
	delete(st.pages, key)
}

// CardOptions are where a card opens and how.
type CardOptions struct {
	Place CardPlace
	// Wide is for content that needs room, as a JSON document.
	Wide bool
	// Edge, with PlaceRight, is a window's x the card opens past: past the
	// sidebar a row is in, so as not to cover it.
	Edge float32
	// OnRequest opens the card only when ShowCard asks, never as the
	// pointer rests, as a grid's, whose cells the pointer crosses all the
	// time; the settings, of cards on hover, do not apply to it.
	OnRequest bool
	// Hovered, when set, says whether the pointer is on the thing, for a
	// thing that is no element, as a line a canvas draws: the card opens
	// by anchor, a box where the pointer came on it.
	Hovered *bool
}

// HoverCard gives anchor a card that build fills, opened once the pointer
// rests on anchor (HoverCards.Delay), or at once while another card just
// showed, as the pointer moves down a list. The pointer may go into the
// card, to click its buttons or select its text; it closes a moment after
// the pointer left both, on a press on anchor, or on Escape. key tells
// the card from the others of the window, as "table:shop.orders". A
// thing that may have a card calls it in each frame the pointer is on it
// and while its card shows; the root calls FinishCards after.
func HoverCard(c *ui.Context, anchor ui.Element, surface, key string, o CardOptions, build func(c *ui.Context, card *Card)) {
	st := hoverOf(c)
	prefs := st.hoverPrefs()
	if !o.OnRequest && !prefs.Shows(surface) {
		return
	}
	now := c.Now()
	hovered := anchor.Hovered()
	if o.Hovered != nil {
		hovered = *o.Hovered
	}
	// A press on the thing closes its card, and keeps it closed while the
	// pointer stays; one in the card, which MyGo counts as on the thing
	// the card is attached to, does not, as the card tells below.
	pressed := anchor.PressedInside() && !st.asked
	if pressed && st.open != key {
		st.dismissed = key
	}
	bounds := anchor.Bounds()
	switch {
	case hovered:
		if st.rest != key || st.restAt != bounds {
			st.rest, st.restSince, st.restAt = key, now, bounds
		}
		st.restSeen = true
	case st.dismissed == key:
		st.dismissed = ""
	}
	pinned := st.pinned != nil && st.pinned.key == key
	if hovered && !o.OnRequest && st.dismissed != key && st.open != key && !pinned {
		if wait := prefs.Delay - now.Sub(st.restSince); wait <= 0 || now.Before(st.warmUntil) {
			st.open, st.leftAt = key, time.Time{}
		} else {
			c.After(wait)
		}
	}
	if st.open != key {
		return
	}
	st.openSeen = true
	at, gap := o.Place, cardGap(c)
	if at == PlaceRight {
		gap = max(gap, o.Edge+cardGap(c)-(bounds.X+bounds.W))
		// No room at the right: below, as a menu opens.
		if w, _ := c.Size(); bounds.X+bounds.W+gap+cardWidth(o.Wide) > w {
			at, gap = PlaceBelow, cardGap(c)
		}
	}
	over := false
	ui.Overlay(c, func() {
		panel := ui.Scroll(c)
		switch at {
		case PlaceBelow:
			panel.AttachTo(anchor, ui.AnchorBottomStart, ui.AnchorTopStart).Margin(cardGap(c), 0, 0, 0)
		case PlaceRight:
			panel.AttachTo(anchor, ui.AnchorTopEnd, ui.AnchorTopStart).Margin(0, 0, 0, gap)
		default:
			panel.AttachTo(anchor, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(0, 0, cardGap(c), 0)
		}
		CardPanel(c, panel, o.Wide)
		panel.MaxHeight(cardMaxHeight)
		card := &Card{st: st, key: key, build: build, wide: o.Wide}
		panel.Children(func() { build(c, card) })
		over = panel.Hovered()
		inCard := panel.PressedInside()
		defer func() { st.fresh = false }()
		if panel.OverlayShortcut(0, ui.KeyEscape) || st.asked && !st.fresh && panel.PressedOutside() || pressed && !inCard {
			st.dismissed = key
			st.close(now, true)
		}
	})
	if st.open != key {
		c.Invalidate()
		return
	}
	st.over = over
	st.warmUntil = now.Add(cardWarm)
	switch {
	case hovered || over || st.asked:
		st.leftAt = time.Time{}
	case st.leftAt.IsZero():
		st.leftAt = now
		c.After(cardLeaveGrace)
	case now.Sub(st.leftAt) >= cardLeaveGrace:
		st.close(now, true)
		c.Invalidate()
	default:
		c.After(cardLeaveGrace - now.Sub(st.leftAt))
	}
}

// HoverCardOpen reports the key of the window's open card, "" for none.
func HoverCardOpen(c *ui.Context) string { return hoverOf(c).open }

// PointerInCard reports whether the pointer is in the window's open card,
// as it was in the last frame: what lies under the card is not pointed at.
func PointerInCard(c *ui.Context) bool {
	st := hoverOf(c)
	return st.open != "" && st.over
}

func cardGap(c *ui.Context) float32 { return c.Theme().Space(1) }

// CardWidth is the width of a card, and of a wide one; CardMaxHeight the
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
func CardContent(c *ui.Context, key string, close func(), build func(c *ui.Context, card *Card)) {
	st := hoverOf(c)
	if st.content != key {
		st.forget(st.content)
		st.content = key
	}
	card := &Card{st: st, key: key, build: build, onClose: close}
	build(c, card)
}

// CardPanel gives a panel the look of a card, that of the app's menus.
func CardPanel(c *ui.Context, panel ui.Element, wide bool) {
	t := c.Theme()
	panel.Width(cardWidth(wide)).Radius(t.Radius+2).Background(t.Background).Border(1, t.Border).
		Shadow(0, 8, 28, 0, ui.RGBA(0, 0, 0, 0.22)).Role(ui.RoleDialog).FontSize(TextBody).
		Transition(cardMotion)
}

// CardScroll is the scroll a card's content goes in where its panel is
// no scroll of its own, as the editor's hover.
func CardScroll(c *ui.Context) ui.Element { return ui.Scroll(c).MaxHeight(cardMaxHeight) }

// cardMotion fades a card in, quickly, and at once under reduced motion,
// which MyGo's transitions follow.
var cardMotion = ui.ElementTransition{Enter: &ui.Motion{Opacity: 0}, Duration: 120 * time.Millisecond}

// FinishCards ends the window's cards for the frame: a card whose thing
// was not built, as a cell that started an edit, closes, and a rest on a
// thing not built ends; the pinned card shows where the user left it.
// The root view calls it once a frame, after its overlays.
func FinishCards(c *ui.Context) {
	st := hoverOf(c)
	if !st.restSeen {
		st.rest = ""
	}
	if st.open != "" && !st.openSeen {
		st.close(c.Now(), false)
	}
	st.restSeen, st.openSeen = false, false
	p := st.pinned
	if p == nil {
		return
	}
	ui.Overlay(c, func() {
		panel := ui.Scroll(c).Absolute().Left(p.at.X).Top(p.at.Y).MaxHeight(cardMaxHeight)
		CardPanel(c, panel, p.wide)
		panel.Draggable(&p.drag, ui.DraggableOptions{})
		card := &Card{st: st, key: p.key, build: p.build, wide: p.wide, pinned: true}
		panel.Children(func() { p.build(c, card) })
	})
}
