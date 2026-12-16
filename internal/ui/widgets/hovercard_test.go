package widgets_test

import (
	"testing"
	"time"

	"dgopher/internal/testutil"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// cardTester shows rows "alpha" and "beta", each with a card naming it,
// a Copy button and an Open button; opened counts Open's clicks.
func cardTester(t *testing.T, opened *int) *ui.Tester {
	t.Helper()
	return testutil.NewTester(t, func() {
		ui.Column().Style(style.Padding(40), style.Gap(4), style.Align(style.Start)).Children(func() {
			for _, name := range []string{"alpha", "beta"} {
				name := name
				row := ui.Text(name).Key(name).Style(style.Padding(4))
				widgets.HoverCard(row, widgets.CardSidebar, "row:"+name, widgets.CardOptions{Place: widgets.PlaceRight}, func(card *widgets.Card) {
					card.Header(widgets.IconTable, widgets.ToneTable, "card of "+name, "")
					card.Columns([]widgets.CardColumn{{Name: "id", Type: "bigint", Key: true}, {Name: "note", Type: "text"}}, widgets.ColumnsOptions{})
					card.Actions(func(a *widgets.CardActions) {
						a.Copy("Copy Name", name)
						a.Button("Open", "", func() {
							*opened++
						})
					})
				})
			}
			widgets.HoverCardHost()
		})
	}, 800, 500)
}

func moveTo(t *testing.T, tt *ui.Tester, s string) {
	t.Helper()
	r, ok := tt.Find(s)
	if !ok {
		t.Fatalf("no %q: %q", s, tt.Texts())
	}
	tt.MoveTo(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
	tt.Frame()
}

// The card opens once the pointer rests on its thing, not before.
func TestHoverCardOpensAfterRest(t *testing.T) {
	var opened int
	tt := cardTester(t, &opened)
	tt.Frame()
	moveTo(t, tt, "alpha")
	if tt.HasText("card of alpha") {
		t.Fatal("the card opened at once")
	}
	tt.Advance(widgets.DefaultHoverDelay)
	tt.Frame()
	if !tt.HasText("card of alpha") {
		t.Fatalf("no card after the rest: %q", tt.Texts())
	}
}

// Once a card shows, the next thing's opens at once.
func TestHoverCardWarm(t *testing.T) {
	var opened int
	tt := cardTester(t, &opened)
	tt.Frame()
	moveTo(t, tt, "alpha")
	tt.Advance(widgets.DefaultHoverDelay)
	tt.Frame()
	moveTo(t, tt, "beta")
	tt.Frame()
	if !tt.HasText("card of beta") || tt.HasText("card of alpha") {
		t.Fatalf("beta's card not at once: %q", tt.Texts())
	}
}

// The pointer can go into the card and click its buttons; Copy says so.
func TestHoverCardStaysInside(t *testing.T) {
	var opened int
	tt := cardTester(t, &opened)
	tt.Frame()
	moveTo(t, tt, "alpha")
	tt.Advance(widgets.DefaultHoverDelay)
	tt.Frame()
	moveTo(t, tt, "Copy Name")
	tt.Advance(time.Second)
	tt.Frame()
	if !tt.HasText("card of alpha") {
		t.Fatal("the card closed with the pointer in it")
	}
	if err := tt.Click("Copy Name"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.Clipboard() != "alpha" || !tt.HasText("Copied") {
		t.Fatalf("clipboard %q, texts %q", tt.Clipboard(), tt.Texts())
	}
	if err := tt.Click("Open"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if opened != 1 || tt.HasText("card of alpha") {
		t.Fatalf("opened %d, card still shows %v", opened, tt.HasText("card of alpha"))
	}
}

// The card closes a moment after the pointer left, and with Escape.
func TestHoverCardCloses(t *testing.T) {
	var opened int
	tt := cardTester(t, &opened)
	tt.Frame()
	moveTo(t, tt, "alpha")
	tt.Advance(widgets.DefaultHoverDelay)
	tt.Frame()
	tt.MoveTo(ui.Point{X: 5, Y: 480})
	tt.Frame()
	if !tt.HasText("card of alpha") {
		t.Fatal("closed with no grace")
	}
	tt.Advance(time.Second)
	tt.Frame()
	if tt.HasText("card of alpha") {
		t.Fatal("still open after the pointer left")
	}
	moveTo(t, tt, "alpha")
	tt.Advance(widgets.DefaultHoverDelay)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if tt.HasText("card of alpha") {
		t.Fatal("Escape left it open")
	}
}

// A pinned card stays with the pointer gone, until closed.
func TestHoverCardPin(t *testing.T) {
	var opened int
	tt := cardTester(t, &opened)
	tt.Frame()
	moveTo(t, tt, "alpha")
	tt.Advance(widgets.DefaultHoverDelay)
	tt.Frame()
	// The pin is the header's last button, at the card's right end: the
	// card starts 40 DIPs before its name, past the icon.
	r, _ := tt.Find("card of alpha")
	pin := func() { tt.ClickAt(ui.Point{X: r.X - 40 + widgets.CardWidth - 22, Y: r.Y + r.H/2}); tt.Frame() }
	pin()
	tt.MoveTo(ui.Point{X: 5, Y: 480})
	tt.Advance(2 * time.Second)
	tt.Frame()
	if !tt.HasText("card of alpha") {
		t.Fatalf("the pinned card closed: %q", tt.Texts())
	}
	r, _ = tt.Find("card of alpha")
	pin()
	if tt.HasText("card of alpha") {
		t.Fatal("close left the pinned card")
	}
}

// A card asked for, as by a menu's Show Card, opens at once and stays
// with the pointer away, until Escape or a press outside it.
func TestShowCard(t *testing.T) {
	tt := testutil.NewTester(t, func() {
		ui.Column().Style(style.Padding(40), style.Gap(4), style.Align(style.Start)).Children(func() {
			row := ui.Text("alpha").Style(style.Padding(4))
			widgets.HoverCard(row, widgets.CardSidebar, "row:alpha", widgets.CardOptions{Place: widgets.PlaceRight}, func(card *widgets.Card) {
				card.Header(widgets.IconTable, widgets.ToneTable, "card of alpha", "")
			})
			ui.Button("Show").OnClick(func() {
				widgets.ShowCard("row:alpha")
			})
			ui.Text("elsewhere").Style(style.Padding(4))
		})
		widgets.HoverCardHost()
	}, 800, 500)
	tt.Frame()
	if err := tt.Click("Show"); err != nil {
		t.Fatal(err)
	}
	tt.MoveTo(ui.Point{X: 5, Y: 480})
	tt.Frame()
	if !tt.HasText("card of alpha") {
		t.Fatalf("not shown at once: %q", tt.Texts())
	}
	tt.Advance(2 * time.Second)
	tt.Frame()
	if !tt.HasText("card of alpha") {
		t.Fatal("an asked-for card closed with the pointer away")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if tt.HasText("card of alpha") {
		t.Fatal("Escape left it open")
	}
	if err := tt.Click("Show"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("elsewhere"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("card of alpha") {
		t.Fatal("a press outside left it open")
	}
}

// A card of a thing near the window's bottom stays inside the window:
// above the thing, or moved up, not cut off.
func TestHoverCardStaysInWindow(t *testing.T) {
	const height = 300
	for _, place := range []widgets.CardPlace{widgets.PlaceBelow, widgets.PlaceRight} {
		tt := testutil.NewTester(t, func() {
			ui.Column().Style(style.Grow(1), style.Padding(8)).Children(func() {
				ui.Spacer()
				row := ui.Text("low").Key("low").Style(style.Padding(4))
				widgets.HoverCard(row, widgets.CardSidebar, "row:low", widgets.CardOptions{Place: place}, func(card *widgets.Card) {
					card.Header(widgets.IconTable, widgets.ToneTable, "card of low", "")
					card.Columns([]widgets.CardColumn{{Name: "a", Type: "int"}, {Name: "b", Type: "int"}, {Name: "c", Type: "int"}, {Name: "d", Type: "int"}}, widgets.ColumnsOptions{})
				})
				widgets.HoverCardHost()
			})
		}, 800, height)
		tt.Frame()
		moveTo(t, tt, "low")
		tt.Advance(widgets.DefaultHoverDelay)
		tt.Frame()
		r, ok := tt.Find("card of low")
		if !ok {
			t.Fatalf("place %v: no card: %q", place, tt.Texts())
		}
		if last, ok := tt.Find("d"); !ok || r.Y < 0 || last.Y+last.H > height {
			t.Fatalf("place %v: the card passes the window's bottom: header %+v, last column %+v", place, r, last)
		}
	}
}
