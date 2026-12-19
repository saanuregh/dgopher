package widgets

import (
	"sync"
	"time"

	"dgopher/internal/keymap"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// baseTip records the built-in tooltip set by ToolButton/IconButton so
// Unavailable and OnClick restore it whenever the control becomes available.
// For dynamic tooltips (such as keymap.HintFn), a single Tooltip binding reads
// ver and switches to over when Unavailable/UnavailableTip overrides it, so
// reactive sources never compete.
type baseTip struct {
	get  func() string
	dyn  bool
	raw  string
	ver  *ui.Signal[uint64]
	over func() string
}

var (
	baseTipsMu sync.Mutex
	baseTips   = map[ui.Element]*baseTip{}
)

func applyBaseTip[T ui.StringValue](b ui.Element, tip T) {
	getTip, dynTip := stringReader(tip)
	if !dynTip {
		raw := getTip()
		b.Tooltip(raw)
		if raw == "" {
			return
		}
		recordBaseTip(b, &baseTip{get: getTip, raw: raw})
		return
	}
	bt := &baseTip{
		get: getTip,
		dyn: true,
		ver: ui.NewSignal(uint64(0)).OwnedWrite(),
	}
	recordBaseTip(b, bt)
	b.Tooltip(func() string {
		_ = bt.ver.Get()
		if bt.over != nil {
			return bt.over()
		}
		return bt.get()
	})
}

func recordBaseTip(b ui.Element, bt *baseTip) {
	baseTipsMu.Lock()
	baseTips[b] = bt
	baseTipsMu.Unlock()
	ui.OnCleanup(func() {
		baseTipsMu.Lock()
		delete(baseTips, b)
		baseTipsMu.Unlock()
	})
}

func (bt *baseTip) override(fn func() string) {
	bt.over = fn
	bt.ver.Set(bt.ver.Peek() + 1)
}

func baseTipOf(b ui.Element) *baseTip {
	baseTipsMu.Lock()
	bt := baseTips[b]
	baseTipsMu.Unlock()
	return bt
}

// SearchBox is a search field with a placeholder of its own; Escape
// clears it. It is width wide, or grows for 0. It returns the text input.
func SearchBox(query *ui.Signal[string], placeholder string, width float32) *ui.TextInputElement {
	sizeAttr := s.Of(s.Grow(1), s.Shrink(1), s.MinWidth(0))
	if width > 0 {
		sizeAttr = s.Width(width)
	}
	in := ui.SearchField(query).Placeholder(placeholder)
	in.Style(s.Padding(4, 26, 4, 28), s.MinHeight(0), sizeAttr).Label(placeholder)
	return in
}

// ListKeys lets the search box in steer a list of count() rows: Down and Up
// move sel by one, PageDown and PageUp by page rows when page > 0, scrollTo
// (when non-nil) scrolls the list to it, and Enter runs onSubmit.
func ListKeys(in *ui.TextInputElement, sel *ui.Signal[int], count func() int, scrollTo func(int), page int, onSubmit func()) {
	move := func(step int) {
		n := count()
		if n <= 0 {
			return
		}
		next := max(0, min(sel.Peek()+step, n-1))
		sel.Set(next)
		if scrollTo != nil {
			scrollTo(next)
		}
	}
	in.OnShortcut(0, ui.KeyDown, func() { move(1) })
	in.OnShortcut(0, ui.KeyUp, func() { move(-1) })
	if page > 0 {
		in.OnShortcut(0, ui.KeyPageDown, func() { move(page) })
		in.OnShortcut(0, ui.KeyPageUp, func() { move(-page) })
	}
	if onSubmit != nil {
		in.OnSubmit(onSubmit)
	}
}

// Pill is a small tab of the results.
func Pill[V BoolValue](label string, on V) ui.Element {
	return IconPill(nil, label, on)
}

// IconPill is a Pill with an icon after its label, none for nil.
func IconPill[V BoolValue](ic *ui.SVG, label string, on V) ui.Element {
	c := ui.Current()
	isOn := readBool(on)
	b := ui.ButtonBase().Style(
		s.Padding(3, 10), s.Radius(RadiusMedium),
		s.Dynamic(func() s.Attr {
			if isOn() {
				return s.Background(s.Palette.Surface)
			}
			return s.Hover(s.Background(PaletteFor(c).Hover))
		}),
	).Label(label)
	b.Children(func() {
		ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
			// The weight stays as another comes in front, so no pill moves.
			ui.Text(label).Style(
				s.FontSize(ScaledFont(TextSmall)), s.FontWeight(500),
				s.TextColor(func() s.Color {
					if !isOn() {
						return PaletteFor(c).Muted
					}
					return s.Palette.Text
				}),
			)
			if ic != nil {
				ui.Icon(ic).Style(s.FontSize(IconSmall), s.TextColor(MutedColor()))
			}
		})
	})
	return b
}

// ToolButton is a button of a toolbar with an icon and a label.
// A button whose label changes, as Run to Stop, changes in place: the
// label and icon slide to the new ones, and the button eases to its new
// width, rather than one button popping in for another.
func ToolButton[T ui.StringValue](ic *ui.SVG, label string, tip T) ui.Element {
	return toolButton(ic, label, tip, nil)
}

// LeadToolButton is the ToolButton of the toolbar's main action, as Run:
// its icon in tint, its label a little heavier, the first the eye finds.
func LeadToolButton[T ui.StringValue](ic *ui.SVG, label string, tip T, tint s.Color) ui.Element {
	return toolButton(ic, label, tip, &tint)
}

// SplitToolButton is a toolbar split button with an icon and label on its
// action segment and a tightly coupled menu chevron beside it. It leaves
// Group's base style intact so ui.Toolbar flattens it and includes both parts
// in overflow menus, while painting a centered 1px resting hairline at the
// exact slot ui.Toolbar highlights on hover.
func SplitToolButton[T ui.StringValue](ic *ui.SVG, label string, tip T) ui.SplitButtonParts {
	p := ui.SplitButton("")
	p.Button.Label(label).Style(s.Gap(0), s.Padding(6, 5, 6, 10))
	applyBaseTip(p.Button, tip)
	p.Button.Children(func() {
		ui.Row().Style(s.Gap(Space(SpaceXS)), s.Align(s.Center)).Children(func() {
			ui.Icon(ic).Style(s.FontSize(IconMedium))
			ui.Text(label)
		})
	})
	p.Arrow.Style(s.Padding(6, 5, 6, 4))
	p.Group.Draw(func(pt *ui.Painter, r ui.Rect) {
		if !p.Arrow.Valid() || !p.Group.Valid() {
			return
		}
		ab := p.Arrow.Bounds()
		gb := p.Group.Bounds()
		if ab.W <= 0 || gb.W <= 0 {
			return
		}
		h := max(float32(0), r.H-12)
		if h <= 0 {
			return
		}
		x := r.X + (ab.X - gb.X) - 1
		if ab.X < gb.X+1 {
			x = r.X + (ab.X - gb.X) + ab.W
		}
		y := r.Y + (r.H-h)/2
		pt.Fill(ui.Rect{X: x, Y: y, W: 1, H: h}, pt.Theme().Resolve(s.Palette.Border), 0)
	})
	return p
}

// ToolbarSelectStyle tunes ui.Select for compact toolbars, removing MyGo's
// default 140 DIP minimum width while capping very long names.
func ToolbarSelectStyle() s.Attr {
	return s.Of(
		FontSize(TextBody),
		s.Padding(Pad(SpaceXS, SpaceSM)),
		s.Gap(Space(SpaceSM)),
		s.MinWidth(0),
		s.MaxWidth(200),
	)
}

// MorphToolState is the reactive state of a MorphToolButton.
type MorphToolState struct {
	Icon  *ui.SVG
	Label string
	Tip   string    // tooltip when Why == "" (call keymap.Version() when using keymap.Hint)
	Why   string    // non-empty marks unavailable (AccessDisabled + tooltip override)
	Tint  s.Color   // optional icon color + semibold label (lead-action emphasis)
	Busy  bool      // Element.Busy for assistive technology
	Since time.Time // non-zero displays a live tnum Clock(now - Since) beside Label
}

// MorphToolButton mounts one persistent keyed toolbar button that morphs in
// place as state changes without tearing down or remounting the button element.
func MorphToolButton(key string, state func() MorphToolState, onClick func()) ui.Element {
	c := ui.Current()
	st := ui.NewMemo(state)
	label := func() string { return st.Get().Label }
	iconColor := func() s.Color {
		if t := st.Get().Tint; t.IsSet() {
			return t
		}
		return s.Palette.Text
	}
	labelWeight := func() s.Weight {
		if st.Get().Tint.IsSet() {
			return s.Semibold
		}
		return s.Regular
	}
	b := ui.Button("").Key(key).Label(label).Style(ui.Animate(morph)).Busy(func() bool { return st.Get().Busy })
	b.Children(func() {
		ui.Row().Style(s.Gap(5)).Children(func() {
			ui.Icon(func() *ui.SVG { return st.Get().Icon }).Style(s.FontSize(IconMedium), s.TextColor(iconColor)).ContentTransition(ui.ContentTransition{})
			ui.Text(label).Style(s.FontWeight(labelWeight)).ContentTransition(ui.ContentTransition{})
			ui.DynamicOn(func() time.Time { return st.Get().Since }, func(since time.Time) {
				if since.IsZero() {
					return
				}
				elapsed := func() time.Duration { return max(0, c.Now().Sub(since)) }
				ran := elapsed()
				note := ui.NewSignal(Clock(ran))
				var cancel func()
				var tick func()
				tick = func() {
					d := elapsed()
					note.Set(Clock(d))
					cancel = c.After(time.Second-d%time.Second, tick)
				}
				cancel = c.After(time.Second-ran%time.Second, tick)
				ui.OnCleanup(func() {
					if cancel != nil {
						cancel()
						cancel = nil
					}
				})
				ui.Text(note).Style(FontSize(TextSmall), s.FontFeatures("tnum"), s.TextColor(MutedColor()))
			})
		})
	})
	return OnClickTip(b, func() string { return st.Get().Tip }, func() string { return st.Get().Why }, onClick)
}

func toolButton[T ui.StringValue](ic *ui.SVG, label string, tip T, tint *s.Color) ui.Element {
	b := ui.Button("").Label(label).Style(ui.Animate(morph))
	applyBaseTip(b, tip)
	b.Children(func() {
		ui.Row().Style(s.Gap(5)).Children(func() {
			icon := ui.Icon(ic).Style(s.FontSize(IconMedium)).ContentTransition(ui.ContentTransition{})
			txt := ui.Text(label).ContentTransition(ui.ContentTransition{})
			if tint != nil {
				icon.Style(s.TextColor(*tint))
				txt.Style(s.FontWeight(600))
			}
		})
	})
	return b
}

// MorphButton is ui.Button whose label changes in place, as Cancel to
// Close: the text slides to the new one and the button eases to its width.
func MorphButton[V ui.StringValue](label V) ui.Element {
	return morphLabel(ui.Button("").Label(label), label)
}

// MorphPrimaryButton is ui.PrimaryButton as MorphButton is ui.Button.
func MorphPrimaryButton[V ui.StringValue](label V) ui.Element {
	return morphLabel(ui.PrimaryButton("").Label(label), label)
}

func morphLabel[V ui.StringValue](b ui.Element, label V) ui.Element {
	b.Style(ui.Animate(morph)).Children(func() {
		ui.Text(label).Style(s.SingleLine(true)).ContentTransition(ui.ContentTransition{})
	})
	return b
}

// DismissButton is a job dialog's first footer button, in one place:
// while the job runs it reads Cancel and stops it; otherwise it closes the
// dialog, reading Cancel before the job and Close once done. It morphs
// between them.
func DismissButton[R, D BoolValue](running R, done D, stop, close func()) ui.Element {
	isRunning, isDone := readBool(running), readBool(done)
	label := func() string {
		if isDone() && !isRunning() {
			return "Close"
		}
		return "Cancel"
	}
	return MorphButton(label).OnClick(func() {
		switch {
		case !ui.Untrack(isRunning):
			if close != nil {
				close()
			}
		case stop != nil:
			stop()
		}
	})
}

var morphAnim = ui.Animation{Duration: 160 * time.Millisecond, Ease: ui.EaseOut}

// morph eases a button to its new width as its label changes.
var morph = &ui.Transition{Size: true, Animation: morphAnim}

var appearStyle = s.Of(
	ui.Animate(&ui.Transition{Size: true, Opacity: true, Pose: true, Animation: morphAnim}),
	s.Enter(s.Opacity(0), s.Scale(0.9), s.Collapse(true)),
	s.Exit(s.Opacity(0), s.Scale(0.9), s.Collapse(true)),
)

var appearBarStyle = s.Of(
	ui.Animate(&ui.Transition{Opacity: true, Animation: morphAnim}),
	s.Enter(s.Opacity(0), s.Collapse(true)),
	s.Exit(s.Opacity(0), s.Collapse(true)),
)

// Appear has an element that comes and goes, as a Stop shown while work
// lasts, fade and grow in and fade out, its room opening and closing
// rather than pushing its neighbours at once; while there, it eases to a
// new width as its content changes, as a morphing button does. For one as
// wide as what holds it, as a bar, AppearBar.
func Appear(e ui.Element) ui.Element { return e.Style(appearStyle) }

// AppearBar is Appear for an element as wide as what holds it, as a bar:
// it does not ease its width, which would trail behind its parent's as a
// panel opens or a splitter moves.
func AppearBar(e ui.Element) ui.Element { return e.Style(appearBarStyle) }

// IconButton is a borderless button showing an icon, muted until pointed
// at, so that the chrome stays behind the work.
func IconButton(ic *ui.SVG, label string) ui.Element {
	return iconButton(ic, label, label, false)
}

// ToggleIconButton is an IconButton that shows whether what it switches
// is on.
func ToggleIconButton[V BoolValue](ic *ui.SVG, label string, on V) ui.Element {
	return iconButton(ic, label, label, on)
}

// ToggleIconButtonTip is ToggleIconButton whose tooltip says tip, where
// label names it for assistive technology, as an action said in full.
func ToggleIconButtonTip[T ui.StringValue, V BoolValue](ic *ui.SVG, label string, tip T, on V) ui.Element {
	return iconButton(ic, label, tip, on)
}

func iconButton[T ui.StringValue, V BoolValue](ic *ui.SVG, label string, tip T, on V) ui.Element {
	c := ui.Current()
	isOn := readBool(on)
	b := ui.ButtonBase().Label(label).Style(
		s.Padding(4), s.Radius(RadiusMedium),
		s.Dynamic(func() s.Attr {
			if isOn() {
				return s.Of(s.Background(TintNotice(s.Palette.Accent)), s.TextColor(s.Palette.Accent))
			}
			return s.Of(s.TextColor(PaletteFor(c).Muted), s.Hover(s.Background(PaletteFor(c).Hover), s.TextColor(s.Palette.Text)))
		}),
	)
	applyBaseTip(b, tip)
	b.Children(func() {
		ui.Icon(ic).Style(s.FontSize(IconMedium))
	})
	return b
}

// StatusButton is a small bordered button of a status bar, about as tall
// as its text.
func StatusButton[V ui.StringValue](label V) ui.Element {
	c := ui.Current()
	b := ui.ButtonBase().Label(label).Style(
		s.Padding(1, 8),
		s.Radius(func() float32 { return c.Theme().Radius }),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		ui.Animate(morph),
		hoverBg(),
	)
	b.Children(func() {
		ui.Text(label).Style(s.FontSize(ScaledFont(TextSmall))).ContentTransition(ui.ContentTransition{})
	})
	return b
}

// StatusPrimaryButton is StatusButton filled with the accent: a status
// bar's main action.
func StatusPrimaryButton[V ui.StringValue](label V) ui.Element {
	c := ui.Current()
	b := ui.ButtonBase().Label(label).Style(
		s.Padding(1, 8),
		s.Radius(func() float32 { return c.Theme().Radius }),
		s.BorderWidth(1), s.BorderColor(s.Palette.Accent),
		s.Background(s.Palette.Accent),
		s.Hover(s.Background(s.Palette.AccentHover), s.BorderColor(s.Palette.AccentHover)),
	)
	b.Children(func() {
		ui.Text(label).Style(s.FontSize(ScaledFont(TextSmall)), s.FontWeight(500), s.TextColor(s.Palette.AccentText))
	})
	return b
}

// DangerButton is the main button of what destroys data or trusts a
// server: red, its label bold; unavailable while why is not "", as
// Unavailable has it, and its clicks then for the caller to ignore.
func DangerButton[V ui.StringValue](label string, why V) ui.Element {
	c := ui.Current()
	b := ui.ButtonBase().Style(
		s.Padding(6, 14),
		s.Radius(func() float32 { return c.Theme().Radius }),
		s.Background(s.Palette.Danger),
	).Label(label)
	b.Children(func() {
		ui.Text(label).Style(
			s.TextColor(func() s.Color { return OnDanger(c.Theme()) }),
			s.FontWeight(s.Bold),
		)
	})
	return Unavailable(b, why)
}

// Unavailable marks b unavailable while why is not "", with why as its
// tooltip and restoring any built-in tooltip from ToolButton/IconButton when
// available. Unlike Disabled, it keeps b focusable, so the keyboard reaches
// the tooltip, and assistive technology reads b as unavailable
// (AccessDisabled, aria-disabled); it dims as Disabled does. b still
// delivers clicks, which OnClick or the caller ignores while why is not "".
func Unavailable[V ui.StringValue](b ui.Element, why V) ui.Element {
	getWhy, dynWhy := stringReader(why)
	bt := baseTipOf(b)
	getTip := func() string { return "" }
	if bt != nil {
		getTip = bt.get
	}
	return unavailableTip(b, bt, getTip, false, true, getWhy, dynWhy)
}

// UnavailableTip is Unavailable with an explicit fallback tooltip shown while
// why is "", binding a single Tooltip effect so why and tip never compete.
func UnavailableTip[T, W ui.StringValue](b ui.Element, tip T, why W) ui.Element {
	getTip, dynTip := stringReader(tip)
	getWhy, dynWhy := stringReader(why)
	return unavailableTip(b, baseTipOf(b), getTip, dynTip, false, getWhy, dynWhy)
}

func unavailableTip(b ui.Element, bt *baseTip, getTip func() string, dynTip, fromBase bool, getWhy func() string, dynWhy bool) ui.Element {
	setTip := func(fn func() string) {
		if bt != nil && bt.dyn {
			bt.override(fn)
			return
		}
		b.Tooltip(fn)
	}
	if !dynWhy {
		if w := getWhy(); w != "" {
			b.AccessDisabled(true).Style(ui.LiveOpacity(0.5))
			if bt != nil && bt.dyn {
				bt.override(func() string { return w })
			} else {
				b.Tooltip(w)
			}
		} else if !fromBase {
			if dynTip {
				setTip(getTip)
			} else if t := getTip(); t != "" && bt != nil && bt.dyn {
				bt.override(func() string { return t })
			} else if t != "" && (bt == nil || t != bt.raw) {
				b.Tooltip(t)
			}
		}
		return b
	}
	b.AccessDisabled(func() bool { return getWhy() != "" }).
		Style(ui.LiveOpacity(func() float32 {
			if getWhy() != "" {
				return 0.5
			}
			return 1
		}))
	setTip(func() string {
		if w := getWhy(); w != "" {
			return w
		}
		return getTip()
	})
	return b
}

// NameDrag is what a drag of a named thing carries to where text is
// written, as a table's row of the navigator dragged into an editor:
// its name as SQL writes it.
type NameDrag struct{ Text string }

// When is why while cond holds, and "" otherwise: a reason a control is
// unavailable, for Unavailable and OnClick. Several are tried in turn
// with cmp.Or, the first that holds given.
func When(cond bool, why string) string {
	if cond {
		return why
	}
	return ""
}

// WhyNot is what keeps something from being done, as a reason a control
// is unavailable: the first line of err, "" for none.
func WhyNot(err error) string {
	if err == nil {
		return ""
	}
	return FirstLine(err.Error())
}

// OnClick marks b unavailable while why is non-empty (as Unavailable does)
// and runs fn when b is clicked while available.
func OnClick[V ui.StringValue](b ui.Element, why V, fn func()) ui.Element {
	getWhy, _ := stringReader(why)
	Unavailable(b, why)
	return guardClick(b, getWhy, fn)
}

// OnClickTip is OnClick with an explicit fallback tooltip shown while why is "".
func OnClickTip[T, W ui.StringValue](b ui.Element, tip T, why W, fn func()) ui.Element {
	getWhy, _ := stringReader(why)
	UnavailableTip(b, tip, why)
	return guardClick(b, getWhy, fn)
}

func guardClick(b ui.Element, getWhy func() string, fn func()) ui.Element {
	return b.OnClick(func() {
		if ui.Untrack(getWhy) != "" {
			return
		}
		if fn != nil {
			fn()
		}
	})
}

// MenuItem disables it with why as its tooltip while why is not "".
func MenuItem(it *ui.MenuItem, why string) *ui.MenuItem {
	if why != "" {
		it.Disabled(true).Tooltip(why)
	}
	return it
}

// OnConfirm wires a dialog's main button b so clicking it, or pressing
// keymap.ConfirmDialog while the dialog is open, runs fn.
func OnConfirm(b ui.Element, fn func()) ui.Element {
	b.OnClick(fn)
	keymap.On(keymap.ConfirmDialog, fn)
	return b
}

// OnConfirmUnless marks b unavailable while why is non-empty (as
// Unavailable does) and runs fn when b is clicked or keymap.ConfirmDialog
// is pressed while available.
func OnConfirmUnless[V ui.StringValue](b ui.Element, why V, fn func()) ui.Element {
	getWhy, _ := stringReader(why)
	OnClick(b, why, fn)
	keymap.OnWhen(keymap.ConfirmDialog, func() bool { return ui.Untrack(getWhy) == "" }, func() {
		if fn != nil {
			fn()
		}
	})
	return b
}

// ConfirmButton is a dialog's primary button wired with OnConfirmUnless.
func ConfirmButton[V ui.StringValue](label string, why V, fn func()) ui.Element {
	return OnConfirmUnless(ui.PrimaryButton(label), why, fn)
}

// DialogFooter draws a dialog's Cancel and main buttons at its end;
// Cancel sets open false, and clicking the main button or pressing
// keymap.ConfirmDialog runs onConfirm.
func DialogFooter(open *ui.Signal[bool], action string, onConfirm func()) {
	ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
		ui.Button("Cancel").OnClick(func() {
			open.Set(false)
		})
		OnConfirm(ui.PrimaryButton(action), onConfirm)
	})
}

// Keycap shows a shortcut as the keys it is pressed with, as a key's cap.
func Keycap(keys string) ui.Element {
	return ui.Text(KeyLabel(keys)).Style(
		s.Font(MonoFont), s.FontSize(ScaledFont(TextMeta)), s.TextColor(MutedColor()),
		s.SingleLine(true), s.NoShrink(true),
		s.Padding(1, 5), s.Radius(RadiusSmall),
		s.Background(HoverColor()), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
	)
}

// Bar is the row of a view's tools, as the editor's along its top: tools
// without a face until pointed at, text the size of their labels, and a
// line under it, so that every view's bar is as tall and reads alike.
// Titles and notes in it take its size unless they set their own.
func Bar(label string, fn func()) ui.Element {
	return ui.Toolbar(fn).Label(label).Style(s.Padding(PadToolbarY, PadToolbarX), s.NoShrink(true), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0))
}

// BarTitle is the start of a Bar: what the view shows, its icon, name and
// notes, apart from one another as words are, where the bar's tools sit
// closer.
func BarTitle(fn func()) ui.Element {
	return ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Shrink(1), s.MinWidth(0)).Children(fn)
}
