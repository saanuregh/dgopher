package redis

import (
	"strings"

	"dgopher/internal/decode"
	"dgopher/internal/lists"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// How a value shows, besides decode's formats.
const (
	viewRaw  = "As stored"
	viewAuto = "Decoded as detected"
)

// viewChoices are the choices of how a value shows.
var viewChoices = func() []string {
	out := []string{viewRaw, viewAuto}
	for _, f := range decode.Formats {
		out = append(out, "As "+string(f))
	}
	return out
}()

// decodeView is how a value shows, with its decoding kept for the value
// and the choice it was made for.
type decodeView struct {
	as      *ui.Signal[string] // one of viewChoices
	value   string             // the value decoded, or being decoded
	asFor   *ui.Signal[string] // the choice it was decoded for
	runs    int                // counts the decodings: a stale one's result is dropped
	running *ui.Signal[bool]
	shown   decode.Decoded
	steps   *ui.Signal[string] // shown's steps, joined for the label
	err     *ui.Signal[string]
	display *ui.Signal[string] // what the text area shows: its start, past stringStart
	area    editor.CodeArea
}

func (d *decodeView) ensure() {
	if d.as == nil {
		d.as = ui.NewSignal(viewRaw)
	}
	if d.asFor == nil {
		d.asFor = ui.NewSignal("")
	}
	if d.running == nil {
		d.running = ui.NewSignal(false)
	}
	if d.steps == nil {
		d.steps = ui.NewSignal("")
	}
	if d.err == nil {
		d.err = ui.NewSignal("")
	}
	if d.display == nil {
		d.display = ui.NewSignal("")
	}
}

// reset shows a value decoded when its first bytes name a format,
// else as stored.
func (d *decodeView) reset(value string) {
	d.ensure()
	as := viewRaw
	if decode.Detect([]byte(value)) != "" {
		as = viewAuto
	}
	d.runs++
	d.value = ""
	d.asFor.Set("")
	d.running.Set(false)
	d.shown = decode.Decoded{}
	d.steps.Set("")
	d.err.Set("")
	d.display.Set("")
	d.as.Set(as)
}

// decode decodes the value as chosen, off the UI thread, once for each
// value and choice: a value made to be slow does not hold the app up.
func (d *decodeView) decode(value string, run func(work func() func())) {
	d.ensure()
	as := d.as.Peek()
	if d.value == value && d.asFor.Peek() == as {
		return
	}
	d.value = value
	d.asFor.Set(as)
	d.err.Set("")
	d.running.Set(true)
	d.runs++
	at := d.runs
	run(func() func() {
		var shown decode.Decoded
		var err error
		if as == viewAuto {
			shown, err = decode.Auto([]byte(value))
		} else {
			shown, err = decode.As(decode.Format(strings.TrimPrefix(as, "As ")), []byte(value))
		}
		text := shown.Text
		if err != nil {
			text = decode.Text([]byte(value))
		}
		display := widgets.TextStart(text, stringStart)
		return func() {
			if at != d.runs {
				return
			}
			steps := lists.Map(shown.Steps, func(s decode.Format) string { return string(s) })
			d.shown = shown
			d.display.Set(display)
			d.steps.Set(strings.Join(steps, " → "))
			if err != nil {
				d.err.Set(err.Error())
			}
			d.running.Set(false)
		}
	})
}

// showing reports whether the decoded view is active (rather than the raw view).
func (d *decodeView) showing() bool {
	as := d.as.Get()
	if as == viewRaw {
		return false
	}
	fallBack := as == viewAuto && d.err.Get() != "" && !d.running.Get()
	return !fallBack
}

// view draws the choice of how the value shows and either the decoded value
// or raw(). A value that does not decode as its marks told shows as stored,
// which text starting as a format's marks may be.
func (d *decodeView) view(value func() string, label string, run func(work func() func()), raw func()) {
	d.ensure()
	ui.Watch(func() [2]string {
		return [2]string{value(), d.as.Get()}
	}, func(cur, _ [2]string) {
		if cur[1] != viewRaw {
			d.decode(cur[0], run)
		}
	})
	ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
		ui.Select(d.as, viewChoices).Label(label + " view").Style(style.Width(220))
		ui.Dynamic(func() {
			if d.as.Get() == viewRaw {
				return
			}
			running := d.running.Get()
			errText := d.err.Get()
			steps := d.steps.Get()
			switch {
			case running:
				ui.Text("Decoding…").Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
			case errText != "":
				ui.Text(errText).Style(style.FontSize(widgets.TextSmall), style.TextColor(style.Palette.Danger), style.SingleLine(true), style.Shrink(1))
			case steps == "":
				ui.Text("Nothing to decode: shown as stored.").Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
			default:
				ui.Text(steps+", read only").Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
			}
		})
	})
	ui.Show(d.showing, func() {
		ui.Show(func() bool { return !d.running.Get() }, func() {
			d.area.Label, d.area.Language, d.area.ReadOnly = label+" decoded", editor.LanguageDetected, true
			d.area.View(d.display).Style(style.Grow(1))
		})
	}, raw)
}
