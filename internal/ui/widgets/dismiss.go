package widgets

import (
	"fmt"

	"github.com/egoist/mygo/ui"
)

// DismissGuard keeps a dialog open when Escape or a click outside closes
// it while its work runs, which its own Stop ends, or after the user
// changed what it asks for, asking then whether to discard the changes.
type DismissGuard struct {
	start   string // the inputs as the dialog opened, printed
	seen    bool
	closing bool // set when Discard or Close intentionally closes the dialog
	asking  *ui.Signal[bool]
	inputs  func() any
	// then runs once the dialog closes from Close.
	then func()
}

func (g *DismissGuard) askingSig() *ui.Signal[bool] {
	if g.asking == nil {
		g.asking = ui.NewSignal(false)
	}
	return g.asking
}

// Used takes what the dialog holds now as what it opened with, as when its
// work ran on it: closing it then loses nothing.
func (g *DismissGuard) Used() {
	if g.inputs != nil {
		g.start, g.seen = fmt.Sprint(g.inputs()), true
		return
	}
	g.seen = false
}

// AllowClose marks the next close of the dialog as intentional (for example,
// from a Save or Cancel button) so Keep does not intercept it.
func (g *DismissGuard) AllowClose() { g.closing = true }

// Edited reports whether inputs differ from what the dialog opened with:
// what the dialog loads itself, read once it lands, is Used only when they
// do not.
func (g *DismissGuard) Edited(inputs any) bool { return g.seen && fmt.Sprint(inputs) != g.start }

// Close closes the dialog as Escape does, from a button of its own that
// leads elsewhere: once edited, it asks first whether to discard the
// changes. then runs once it is closed, not when the user keeps editing.
func (g *DismissGuard) Close(open *ui.Signal[bool], inputs any, then func()) {
	if g.Edited(inputs) {
		g.then = then
		g.askingSig().Set(true)
		return
	}
	g.closing = true
	open.Set(false)
	if then != nil {
		then()
	}
}

// Keep watches open after mounting the dialog: inputs returns the values
// the user enters in it, compared with those it opened with as fmt prints
// them (a slice or map changed in place counts, and a pointer compares by
// address); running reports whether its work is running. Setting open back
// to true inside the Watch refuses MyGo's dialog dismissal without losing
// the dialog's elements or focus.
func (g *DismissGuard) Keep(open *ui.Signal[bool], inputs func() any, running func() bool) {
	g.inputs = inputs
	asking := g.askingSig()
	ui.Watch(open.Get, func(on, prev bool) {
		if on {
			g.closing = false
			if !g.seen {
				g.start, g.seen = fmt.Sprint(inputs()), true
			}
			return
		}
		if g.closing {
			g.closing, g.seen = false, false
			return
		}
		if !prev {
			g.seen = false
			return
		}
		if running != nil && running() {
			open.Set(true)
			return
		}
		if g.Edited(inputs()) {
			open.Set(true)
			asking.Set(true)
			return
		}
		g.seen = false
	})
	Prompt(asking, "Discard your changes?", "What you entered here is lost.", func(ans int) {
		then := g.then
		g.then = nil
		if ans == 0 {
			g.closing = true
			open.Set(false)
			if then != nil {
				then()
			}
		}
	},
		PromptButton{Label: "Discard"},
		PromptButton{Label: "Keep Editing", Tone: PromptPrimary, Focus: true},
	)
}
