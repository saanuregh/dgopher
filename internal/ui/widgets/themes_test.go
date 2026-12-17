package widgets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dgopher/internal/sqltext"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The built-in themes read as a user's file would, and set colors the
// app has.
func TestBuiltinThemes(t *testing.T) {
	for _, th := range BuiltinThemes {
		if err := th.Check(); err != nil {
			t.Error(err)
		}
	}
}

// A theme file of the themes folder is read, one of a built-in's name in
// its place; a broken one is reported and left out.
func TestLoadThemes(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("mine.json", `{"name": "Mine", "base": "light", "colors": {"accent": "#ff0000", "keyword": "#00ff00"}}`)
	write("nord.json", `{"name": "Nord", "base": "dark", "colors": {"accent": "#123456"}}`)
	write("bad.json", `{"name": "Bad", "base": "light", "colors": {"accent": "red"}}`)
	write("worse.json", `{"name": "Worse", "base": "sepia"}`)
	themes, errs := LoadThemes(dir)
	if len(errs) != 2 || !strings.Contains(errs[0].Error(), "bad.json") {
		t.Fatalf("errors %v", errs)
	}
	names := map[string]Theme{}
	for _, th := range themes {
		names[th.Name] = th
	}
	if _, ok := names["Mine"]; !ok || names["Nord"].Colors["accent"] != "#123456" || len(themes) != len(BuiltinThemes)+1 {
		t.Fatalf("themes %+v", themes)
	}

	mine := names["Mine"]
	UseTheme(&mine)
	defer UseTheme(nil)
	ui.TakeTurn(t)
	var keyword s.Color
	var accent s.Color
	tt := ui.NewTester(func() {
		c := ui.Current()
		ApplyTheme("")
		ui.Effect(func() {
			accent, keyword = c.Theme().Accent, PaletteOf().Syntax[sqltext.Keyword]
		})
	}, 100, 100)
	defer tt.Close()
	tt.Frame()
	if HexColor(accent) != "#ff0000" || HexColor(keyword) != "#00ff00" {
		t.Fatalf("accent %s, keyword %s", HexColor(accent), HexColor(keyword))
	}
	if HexColor(lightPalette.Syntax[sqltext.Keyword]) == "#00ff00" {
		t.Fatal("the theme changed the light palette")
	}
}

// A light theme shows light though the window stays dark, as a dark
// desktop keeps a window on Linux.
func TestLightThemeOnDarkWindow(t *testing.T) {
	ui.TakeTurn(t)
	defer UseTheme(nil)
	for _, theme := range []*Theme{{Base: "light"}, &BuiltinThemes[2]} {
		UseTheme(theme)
		var dark bool
		var pal *Palette
		tt := ui.NewTester(func() {
			c := ui.Current()
			ApplyTheme("")
			ui.Effect(func() {
				dark, pal = c.Theme().Dark, PaletteOf()
			})
			ui.Text("x")
		}, 200, 100)
		tt.SetDark(true)
		tt.Frame()
		tt.Close()
		if dark || pal.EditorBg == darkPalette.EditorBg {
			t.Errorf("%q showed dark", theme.Name)
		}
	}
}

func TestMonoFontReactive(t *testing.T) {
	ui.TakeTurn(t)
	prev := MonoFontPeek()
	t.Cleanup(func() { SetMonoFont(prev) })
	SetMonoFont("")

	var observed []string
	var peekedDuringBuild string
	tt := ui.NewTester(func() {
		ApplyTheme("")
		peekedDuringBuild = MonoFontPeek()
		ui.Text(MonoFont).Style(s.Font(MonoFont))
		ui.Effect(func() {
			observed = append(observed, MonoFont())
		})
	}, 200, 100)
	defer tt.Close()

	tt.Frame()
	if peekedDuringBuild != DefaultMonoFont {
		t.Fatalf("MonoFontPeek() = %q, want %q", peekedDuringBuild, DefaultMonoFont)
	}
	if !tt.HasText(DefaultMonoFont) {
		t.Fatalf("initial text missing %q: %q", DefaultMonoFont, tt.Texts())
	}

	SetMonoFont("  JetBrains Mono  ")
	tt.Frame()
	if got := MonoFontPeek(); got != "JetBrains Mono" {
		t.Fatalf("MonoFontPeek() after SetMonoFont = %q, want JetBrains Mono", got)
	}
	if !tt.HasText("JetBrains Mono") {
		t.Fatalf("reactive text did not update to JetBrains Mono: %q", tt.Texts())
	}

	SetMonoFont("   ")
	tt.Frame()
	if got := MonoFontPeek(); got != DefaultMonoFont {
		t.Fatalf("blank SetMonoFont = %q, want %q", got, DefaultMonoFont)
	}
	if len(observed) != 3 || observed[0] != DefaultMonoFont || observed[1] != "JetBrains Mono" || observed[2] != DefaultMonoFont {
		t.Fatalf("reactive MonoFont observations = %v, want [%q JetBrains Mono %q]", observed, DefaultMonoFont, DefaultMonoFont)
	}
	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked reads: %v", untracked)
	}
}

func TestCalloutAndNoticeBar(t *testing.T) {
	ui.TakeTurn(t)
	defer UseTheme(nil)

	for _, dark := range []bool{false, true} {
		var th ui.Theme
		var inks [4]s.Color
		tones := []CalloutTone{CalloutInfo, CalloutSuccess, CalloutWarning, CalloutDanger}
		toneColors := []s.Color{s.Palette.Accent, s.Palette.Success, s.Palette.Warning, s.Palette.Danger}

		tt := ui.NewTester(func() {
			c := ui.Current()
			ApplyTheme("")
			var getters [4]func() s.Color
			for i, col := range toneColors {
				getters[i] = NoticeInk(col)
			}
			ui.Effect(func() {
				th = *c.Theme()
				for i, g := range getters {
					inks[i] = g()
				}
			})
			ui.Column().Style(s.Gap(8)).Children(func() {
				NoticeBar(s.Palette.Warning, func() {
					ui.Text("Notice message")
				})
				for _, tone := range tones {
					Callout(tone, func() {
						ui.Text("Callout body")
					})
				}
			})
		}, 400, 300)
		tt.SetDark(dark)
		tt.Frame()
		if !tt.HasText("Notice message") || !tt.HasText("Callout body") {
			t.Fatalf("dark=%v: missing rendered text: %q", dark, tt.Texts())
		}
		if untracked := tt.Untracked(); len(untracked) != 0 {
			t.Fatalf("dark=%v: unexpected untracked reads: %v", dark, untracked)
		}
		tt.Close()

		for i, col := range toneColors {
			c := th.Resolve(col)
			for _, bg := range []s.Color{th.Background, th.Surface} {
				comp := bg.Mix(s.RGB(c.R, c.G, c.B), tintNotice)
				if r := contrast(inks[i], comp); r < 4.5 {
					t.Errorf("dark=%v tone=%d: NoticeInk %s on %s is %.2f:1, under 4.5", dark, i, HexColor(inks[i]), HexColor(comp), r)
				}
			}
		}
	}
}
