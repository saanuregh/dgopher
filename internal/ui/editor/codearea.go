package editor

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"dgopher/internal/keymap"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	code "github.com/egoist/mygo/ui/editor"
)

// AreaLanguage is what a CodeArea highlights its text as.
type AreaLanguage uint8

const (
	LanguagePlain AreaLanguage = iota
	LanguageSQL                // in the area's Dialect
	LanguageJSON
	LanguageXML
	// LanguageDetected is JSON when the text set from outside is JSON,
	// else plain.
	LanguageDetected
)

// CodeArea shows a string in a code editor, without the SQL editor's
// run buttons, keys or Vim. The owner keeps it across mounts, sets its
// options before View, and calls Refresh after changing them.
type CodeArea struct {
	// Label names the area for assistive technology.
	Label    string
	Language AreaLanguage
	Dialect  sqltext.Dialect
	// FontSize uses widgets.EditorFontSize() when 0, scaled by OS TextScale.
	FontSize      float32
	ReadOnly      bool
	NoLineNumbers bool
	NoFolding     bool
	// SoftWrap wraps long lines at the area's width.
	SoftWrap bool
	// NoBorder leaves out the border of a text field, for an area that
	// fills a page.
	NoBorder bool
	// Disabled takes no focus and shows the text muted; it is read only.
	Disabled  bool
	AutoFocus bool

	state code.State
	// held is the owner's string as the buffer of version heldOf holds
	// it, heldLF the buffer's text then, with \n line endings.
	held   string
	heldLF string
	heldOf uint64
	bound  bool
	// detected is the language of a LanguageDetected area, found as the
	// text came from outside.
	detected *code.Language
	sql      *code.Language
	sqlOf    sqltext.Dialect
	keys     []code.Binding
	el       ui.Element
	ctx      *ui.Context
	rev      *ui.Signal[uint64]
}

func (a *CodeArea) ensureRev() {
	if a.rev == nil {
		a.rev = ui.NewSignal[uint64](0)
	}
}

// Refresh pushes changes to CodeArea's options (Language, Dialect,
// FontSize, ReadOnly, Disabled, NoLineNumbers, NoFolding, SoftWrap, Label)
// into the mounted code editor.
func (a *CodeArea) Refresh() {
	if a.rev != nil {
		a.rev.Set(a.rev.Peek() + 1)
	}
}

// View binds the area to text, updating text as the user edits and
// calling any onChange callbacks after each user edit. External changes
// to text replace the buffer with no undo step.
func (a *CodeArea) View(text *ui.Signal[string], onChange ...func(string)) ui.Element {
	c := ui.Current()
	a.ensureRev()
	st := &a.state
	if st.Buffer == nil {
		st.Buffer = code.NewBuffer("")
	}
	b := st.Buffer
	// A value is data: typed as it is, and Tab and Escape are the
	// window's, as in a text field.
	st.NoAutoClose = true
	if st.OnInput == nil {
		st.OnInput = a.input
	}

	ui.Watch(text.Get, func(v, _ string) {
		if !a.bound || v != a.held {
			a.reset(v)
			if l := a.language(); b.Language() != l {
				b.SetLanguage(l)
			}
			st.Refresh()
		}
	})
	ui.Watch(keymap.Version, func(_, _ uint64) {
		a.syncBindings()
		st.Refresh()
	})

	var ed ui.Element
	build := func() ui.Element {
		ed = a.editor()
		return ed
	}
	var root ui.Element
	if a.NoBorder {
		root = build()
	} else {
		// The editor paints all of its box: the border goes around it.
		box := ui.Column().Style(
			style.BorderWidth(1),
			style.BorderColor(style.Palette.Border),
			style.Radius(func() float32 { return c.Theme().Radius }),
			style.Overflow(style.Clip),
		)
		box.Children(func() { build().Style(style.Grow(1)) })
		root = box
	}
	a.el = ed
	a.ctx = c
	ui.OnCleanup(func() {
		if a.el == ed {
			a.el = ui.Element{}
			a.ctx = nil
		}
	})
	keymap.InterceptPending(ed)

	type areaLook struct {
		theme      *ui.Theme
		pal        *widgets.Palette
		monoFont   string
		editorFont float32
		sticky     bool
		focused    bool
		rev        uint64
	}
	ui.Watch(func() areaLook {
		return areaLook{
			theme:      c.Theme(),
			pal:        widgets.PaletteOf(),
			monoFont:   widgets.MonoFont(),
			editorFont: widgets.EditorFontSize(),
			sticky:     widgets.StickyScroll(),
			focused:    ed.Focused(),
			rev:        a.rev.Get(),
		}
	}, func(lk, _ areaLook) {
		if l := a.language(); b.Language() != l {
			b.SetLanguage(l)
		}
		size := a.FontSize
		if size == 0 {
			size = lk.editorFont
		}
		st.Font = code.Font{Family: lk.monoFont, Size: widgets.ScaleDIP(lk.theme, size)}
		st.LineHeight = LineHeight
		st.Theme = themeFrom(lk.theme, lk.pal)
		if a.Disabled {
			st.Theme.Text = lk.pal.Muted
			for k := range st.Theme.Tokens {
				st.Theme.Tokens[k].Color = lk.pal.Muted
			}
		}
		st.Label = a.Label
		st.ReadOnly = a.ReadOnly || a.Disabled
		st.LineNumbers = code.LineNumbersOn
		if a.NoLineNumbers {
			st.LineNumbers = code.LineNumbersOff
		}
		st.NoFolding = a.NoFolding
		st.SoftWrap = a.SoftWrap
		st.NoStickyScroll = !lk.sticky
		// Text only shown marks neither the caret's line nor the brackets
		// around it until the user clicks into it; the editor has no switch
		// for the brackets, whose outline then takes the background's color.
		st.NoActiveLine = st.ReadOnly && !lk.focused
		if st.NoActiveLine {
			st.Theme.MatchingBracket = st.Theme.Background
		}
		st.Refresh()
	})

	ui.Watch(st.Version, func(ver, _ uint64) {
		if ver == a.heldOf {
			return
		}
		now := b.String()
		out := withEndings(a.held, a.heldLF, now, b.LineEnding())
		a.held, a.heldLF, a.heldOf = out, now, ver
		text.Set(out)
		for _, fn := range onChange {
			if fn != nil {
				fn(out)
			}
		}
	})
	return root
}

// editor builds the code editor of the area's state.
func (a *CodeArea) editor() ui.Element {
	el := code.View(&a.state).Disabled(func() bool {
		a.rev.Get()
		return a.Disabled
	})
	if a.AutoFocus && !a.Disabled {
		el.AutoFocus()
	}
	return el
}

func (a *CodeArea) syncBindings() {
	a.keys = append(a.keys[:0], dataKeys...)
	for _, ch := range keymap.Firsts() {
		dup := slices.ContainsFunc(a.keys, func(k code.Binding) bool {
			return k.ThenKey == 0 && k.Mods == ch.Mods && k.Key == ch.Key
		})
		if !dup {
			a.keys = append(a.keys, code.Binding{Mods: ch.Mods, Key: ch.Key, Command: code.NoCommand})
		}
	}
	if !slices.Equal(a.keys, a.state.Bindings) {
		a.state.Bindings = slices.Clone(a.keys)
	}
}

// reset makes the buffer hold s, with no step to undo, the caret kept in
// the text.
func (a *CodeArea) reset(s string) {
	st := &a.state
	b := st.Buffer
	caret := 0
	if a.bound {
		caret = st.Cursor()
	}
	b.Reset(s)
	text := b.String()
	a.held, a.heldLF, a.heldOf, a.bound = s, text, b.Version(), true
	if a.Language == LanguageDetected {
		a.detected = nil
		if json.Valid([]byte(strings.TrimSpace(s))) {
			a.detected = code.LanguageNamed("JSON")
		}
	}
	caret = min(caret, len(text))
	for caret > 0 && caret < len(text) && !utf8.RuneStart(text[caret]) {
		caret--
	}
	st.Select(caret, caret)
}

// dataKeys leave Tab and Escape to the window, to move on from the area
// and close its dialog.
var dataKeys = []code.Binding{
	{Key: ui.KeyTab, Command: code.NoCommand},
	{Mods: ui.Shift, Key: ui.KeyTab, Command: code.NoCommand},
	{Key: ui.KeyEscape, Command: code.NoCommand},
}

// input forwards ⌘-scroll window zoom and pending second chords, and types
// Enter as a line break alone without carrying over indentation.
func (a *CodeArea) input(ev code.InputEvent) bool {
	if ev.Kind == code.InputScroll && ev.Mods == ui.Cmd &&
		widgets.HandleZoomScroll(a.ctx, ui.ScrollEvent{DX: ev.DX, DY: ev.DY, Mods: ev.Mods, Precise: true}) {
		return true
	}
	if ev.Kind == code.InputKeyDown && a.el.Valid() &&
		keymap.HandleSecond(ui.KeyEvent{Key: ev.Key, Code: ev.Code, Mods: ev.Mods, Repeat: ev.Repeat}) {
		return true
	}
	if ev.Kind != code.InputKeyDown || ev.Key != ui.KeyEnter || ev.Mods != 0 || a.ReadOnly || a.Disabled {
		return false
	}
	a.state.Insert("\n")
	return true
}

// withEndings is now, a buffer's text with \n line endings, as the owner's
// string: the run an edit changed since was, which the owner held as
// held, takes ending, and the rest keeps held's bytes, mixed endings too.
func withEndings(held, was, now, ending string) string {
	if ending == "\n" && len(held) == len(was) {
		return now // held has no \r\n to keep
	}
	p, s := commonEnds(was, now)
	middle := now[p : len(now)-s]
	if ending != "\n" {
		middle = strings.ReplaceAll(middle, "\n", ending)
	}
	return held[:rawOffset(held, p)] + middle + held[rawOffset(held, len(was)-s):]
}

// rawOffset is the offset in held of offset lf in held with its \r\n
// line endings as \n.
func rawOffset(held string, lf int) int {
	i := 0
	for j := 0; j < lf && i < len(held); j++ {
		if held[i] == '\r' && i+1 < len(held) && held[i+1] == '\n' {
			i++
		}
		i++
	}
	return i
}

// language is the buffer's language, nil for plain text.
func (a *CodeArea) language() *code.Language {
	switch a.Language {
	case LanguageSQL:
		if a.sql == nil || a.sqlOf != a.Dialect {
			a.sql, a.sqlOf = sqlLanguage(a.Dialect, sqltext.SplitOptions{}), a.Dialect
		}
		return a.sql
	case LanguageJSON:
		return code.LanguageNamed("JSON")
	case LanguageXML:
		return code.LanguageNamed("XML")
	case LanguageDetected:
		return a.detected
	}
	return nil
}

// Focused reports whether the area had the keys in the last frame.
func (a *CodeArea) Focused() bool { return a.state.Focused() }
