package widgets

import (
	"time"

	"dgopher/internal/db"
	"dgopher/internal/keymap"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

// The widths of a dialog's content: its panel is wider by its sides'
// padding. DialogWide gives way to a window narrower than it.
const (
	DialogSmall  = 440
	DialogMedium = 640
	DialogLarge  = 900
	DialogWide   = 1100
)

// DialogPad is the room a dialog leaves at the sides of its content, as
// rows of its own that run edge to edge leave too, and at the least
// between its panel and the window's edges.
const DialogPad = 20

// Dialog is the app's dialog: a panel for content width wide, with one
// border, corner, shadow and fit to the window, which fn builds the parts
// of, edge to edge. A height of its own, a role and a name are fn's to
// give panel.
func Dialog(open *ui.Signal[bool], width float32, fn func(panel ui.Element)) {
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		keymap.ScopeElement(panel, keymap.Dialog)
		AttachWindowZoom(backdrop)
		dialogPanel(panel, width)
		dialogLook(backdrop, panel)
		fn(panel)
	})
}

// Picker is a Dialog that drops from the top, as the command palette:
// pickerLook has it there at once, the window dimmed less.
func Picker(open *ui.Signal[bool], fn func(panel ui.Element)) {
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		keymap.ScopeElement(panel, keymap.Dialog)
		AttachWindowZoom(backdrop)
		dialogPanel(panel, DialogMedium)
		pickerLook(backdrop, panel)
		fn(panel)
	})
}

// dialogPanel gives a dialog's panel its size and its look.
func dialogPanel(panel ui.Element, width float32) {
	c := ui.Current()
	size := c.Size()
	// The border takes its room too.
	panel.Style(
		style.Dynamic(func() style.Attr {
			sz := size.Get()
			return style.Of(
				style.Width(max(0, min(width+2*(DialogPad+1), sz.Width-2*DialogPad))),
				style.MaxHeight(max(0, sz.Height-2*DialogPad)),
			)
		}),
		style.Radius(RadiusLarge),
		style.Background(style.Palette.Background),
		style.BorderWidth(1),
		style.BorderColor(style.Palette.Border),
		style.Overflow(style.Clip),
	)
}

// Modal is a Dialog whose content is one padded column.
func Modal(open *ui.Signal[bool], width float32, fn func()) {
	EnvModal(open, (*db.Config)(nil), width, fn)
}

// ModalMaxHeight returns a reactive height capped at the viewport space inside
// a Modal's padding and border (and at cap when cap > 0).
func ModalMaxHeight(cap float32) func() float32 {
	size := ui.Current().Size()
	return func() float32 {
		avail := size.Get().Height - 4*DialogPad - 2
		if cap > 0 {
			avail = min(cap, avail)
		}
		return max(0, avail)
	}
}

// EnvModal is Modal with EnvBand flush at the top of its panel, for a
// dialog that writes to or restores into cfg's connection; when cfg is nil
// (or evaluates to nil), no band shows and the content keeps its place.
func EnvModal[V ConfigValue](open *ui.Signal[bool], cfg V, width float32, fn func()) {
	c := ui.Current()
	Dialog(open, width, func(ui.Element) {
		EnvBand(cfg)
		ui.Column().Style(
			style.Padding(DialogPad),
			style.Gap(func() float32 { return c.Theme().Space(3) }),
			style.Shrink(1),
			style.MinHeight(0),
			style.MinWidth(0),
		).Children(fn)
	})
}

// PromptDismissed is passed to onAnswer when Escape closes a Prompt without
// choosing a button.
const PromptDismissed = -2

// PromptTone is the visual emphasis of a Prompt button.
type PromptTone uint8

const (
	PromptSecondary PromptTone = iota // regular button
	PromptPrimary                     // accent button
	PromptDanger                      // red destructive button (DangerButton)
)

// PromptButton is one button of a Prompt.
type PromptButton struct {
	Label string
	Tone  PromptTone
	Focus bool   // initial keyboard focus (which Enter activates); if none sets Focus, the modal focuses button 0
	Why   string // non-empty marks the button unavailable with Why as its tooltip
}

// Prompt asks a question over the window while open is true, in a small
// Dialog: title, message, and buttons. Each button carries its visual Tone
// and whether it takes initial keyboard focus (the first button with Focus
// receives AutoFocus; if none sets Focus, MyGo's modal focuses button 0).
// Clicking a button closes the prompt and calls onAnswer with its index;
// Escape closes it and calls onAnswer(PromptDismissed); a click outside it
// does nothing, as it must be answered.
func Prompt(open *ui.Signal[bool], title, message string, onAnswer func(int), buttons ...PromptButton) {
	c := ui.Current()
	answered := false
	ui.Watch(open.Get, func(on, prev bool) {
		if prev && !on && !answered {
			if onAnswer != nil {
				onAnswer(PromptDismissed)
			}
		}
	})
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		answered = false
		keymap.ScopeElement(panel, keymap.Dialog)
		AttachWindowZoom(backdrop)
		dialogPanel(panel, DialogSmall)
		dialogLook(backdrop, panel)
		// Taking clicks on the backdrop keeps outside presses from dismissing
		// the prompt while Escape still dismisses it.
		backdrop.OnClick(func() {})
		panel.Role(ui.RoleAlertDialog).Label(title)
		ui.Column().Style(
			style.Padding(DialogPad),
			style.Gap(func() float32 { return c.Theme().Space(3) }),
		).Children(func() {
			DialogTitle(title)
			if message != "" {
				ui.Text(message).Style(style.TextColor(MutedColor()))
			}
			ui.Row().Style(style.Wrap(true), style.Gap(8), style.Justify(style.End)).Children(func() {
				focused := false
				for i, btn := range buttons {
					idx, btn := i, btn
					var b ui.Element
					switch btn.Tone {
					case PromptPrimary:
						b = ui.PrimaryButton(btn.Label)
					case PromptDanger:
						b = DangerButton(btn.Label, "")
					default:
						b = ui.Button(btn.Label)
					}
					if btn.Focus && btn.Why == "" && !focused {
						b.AutoFocus()
						focused = true
					}
					OnClick(b, btn.Why, func() {
						answered = true
						open.Set(false)
						if onAnswer != nil {
							onAnswer(idx)
						}
					})
				}
			})
		})
	})
}

// DialogTitle is a dialog's title.
func DialogTitle(title string) ui.Element {
	return ui.Text(title).Style(FontSize(TextTitle), style.FontWeight(style.Bold))
}

// FormError is a form's or dialog's error, under what it is about.
func FormError[V ui.StringValue](text V) ui.Element {
	return ui.Text(text).Style(FontSize(TextSmall), style.TextColor(style.Palette.Danger))
}

// DialogHeader is a sectioned dialog's first bar, over a line: its
// DialogTitle, and what stands beside it.
func DialogHeader(fn func()) ui.Element {
	return ui.Row().Style(style.Padding(Pad(SpaceMD, SpaceXL)), style.Gap(10), style.Align(style.Center), style.NoShrink(true), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 1, 0)).Children(fn)
}

// DialogBody is a sectioned dialog's padded content.
func DialogBody(fn func()) ui.Element {
	c := ui.Current()
	return ui.Column().Style(
		style.Padding(Pad(SpaceLG, SpaceXL)),
		style.Gap(func() float32 { return c.Theme().Space(3) }),
		style.Shrink(1),
		style.MinHeight(0),
		style.MinWidth(0),
	).Children(fn)
}

// DialogActions is a sectioned dialog's last bar: its buttons, under a
// line.
func DialogActions(fn func()) ui.Element {
	return ui.Row().Style(style.Padding(Pad(SpaceMD, SpaceXL)), style.Gap(8), style.Align(style.Center), style.NoShrink(true), style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0)).Children(fn)
}

// dialogLook dims the window behind a dialog and lifts its panel, which
// comes in as comeInto has it.
func dialogLook(backdrop, panel ui.Element) {
	frosted(backdrop, false)
	dialogShadow(panel)
	comeInto(panel)
}

// pickerLook is dialogLook for a picker that drops from the top, as the
// command palette: dimmed less, and there at once, as the key that opens
// it asks.
func pickerLook(backdrop, panel ui.Element) {
	frosted(backdrop, true)
	backdrop.Style(style.Justify(style.Start), style.Padding(80, 0))
	dialogShadow(panel)
}

// frosted dims the window behind a dialog, or a picker, and blurs it, as
// frosted glass: what is behind stays where it was, out of focus, so the
// dialog is the one thing to read. Where the window draws on the CPU,
// which a shader reading the backdrop would cost seconds a frame, it only
// dims.
func frosted(backdrop ui.Element, picker bool) {
	blur := float32(10)
	if picker {
		blur = 6
	}
	backdrop.Draw(func(p *ui.Painter, r ui.Rect) {
		col := backdropColor(p.Theme().Dark, picker)
		if !p.Accelerated() {
			p.Fill(r, col, 0)
			return
		}
		frost.Draw(p, r, shader.Options{BackdropBlur: blur, Uniforms: map[string]any{"Tint": col}})
	})
}

// frost is the backdrop blurred, under Tint.
var frost = shader.MustCompile(`package main

var Tint vec4

func Fragment(dst vec4, pos vec2) vec4 {
	b := backdropSample(pos)
	return b*(1-Tint.a) + vec4(Tint.rgb*Tint.a, Tint.a)
}
`)

// dialogShadow lifts a dialog off the window: a tight shadow for its edge
// and a wide one for its height, as light falls on a raised sheet.
func dialogShadow(panel ui.Element) {
	panel.Style(ShadowModal)
}

var dialogComeIn = style.Of(
	ui.Animate(&ui.Transition{Opacity: true, Pose: true, Animation: ui.Animation{Duration: comeIn, Ease: ui.EaseOut}}),
	style.Enter(style.Opacity(0), style.Scale(0.98)),
)

// comeInto has a dialog come in: the window dims as the panel fades in,
// grown from a touch smaller. MyGo fades the backdrop in sync with the
// panel's Enter transition.
func comeInto(panel ui.Element) {
	panel.Style(dialogComeIn)
}

const comeIn = 140 * time.Millisecond
