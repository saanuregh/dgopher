package editor

import (
	"testing"

	"dgopher/internal/sqltext"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	code "github.com/egoist/mygo/ui/editor"
)

// codeAreaTest is a code area bound to a string signal, in a window without a
// screen, counting user edits reported via onChange.
type codeAreaTest struct {
	area    *CodeArea
	text    *ui.Signal[string]
	changes int
	tt      *ui.Tester
}

func newCodeAreaTest(t *testing.T, text string, area *CodeArea) *codeAreaTest {
	t.Helper()
	ui.TakeTurn(t)
	at := &codeAreaTest{area: area, text: ui.NewSignal(text)}
	at.tt = newTester(t, func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			at.area.View(at.text, func(string) {
				at.changes++
			}).Style(s.Grow(1))
		})
	}, 600, 300)
	at.frames()
	return at
}

func (at *codeAreaTest) frames() {
	at.tt.Frame()
	at.tt.Frame()
}

// The owner's signal is the text: changed outside, the area shows it with
// no step to undo; typed in, it changes, once for each edit.
func TestCodeAreaBindsString(t *testing.T) {
	at := newCodeAreaTest(t, "one", &CodeArea{Label: "Value", AutoFocus: true})
	b := at.area.state.Buffer
	if b.String() != "one" || at.changes != 0 {
		t.Fatalf("shown %q, %d changes", b.String(), at.changes)
	}
	at.text.Set("twé")
	at.frames()
	if b.String() != "twé" || at.changes != 0 || b.CanUndo() {
		t.Fatalf("outside change: %q, %d changes, can undo %v", b.String(), at.changes, b.CanUndo())
	}
	at.area.state.Select(4, 4)
	at.frames()
	at.tt.Type("x")
	at.frames()
	if at.text.Peek() != "twéx" || at.changes != 1 {
		t.Fatalf("typed: %q, %d changes", at.text.Peek(), at.changes)
	}
	at.tt.Type("y")
	at.frames()
	if at.text.Peek() != "twéxy" || at.changes != 2 {
		t.Fatalf("typed again: %q, %d changes", at.text.Peek(), at.changes)
	}
	at.tt.Key(ui.Cmd, ui.KeyZ)
	at.frames()
	if at.text.Peek() != "twé" || b.CanUndo() {
		t.Fatalf("undone: %q, can undo %v", at.text.Peek(), b.CanUndo())
	}
	// A shorter text from outside keeps the caret in it.
	at.text.Set("é")
	at.frames()
	if c := at.area.state.Cursor(); c > len("é") {
		t.Fatalf("caret %d past the text", c)
	}
	// Lines read with \r\n are written back with them.
	at.text.Set("a\r\nb")
	at.frames()
	at.area.state.Select(4, 4)
	at.tt.Type("c")
	at.frames()
	if at.text.Peek() != "a\r\nbc" {
		t.Fatalf("CRLF typed: %q", at.text.Peek())
	}
	changes := at.changes
	at.area.ReadOnly = true
	at.area.Refresh()
	at.frames()
	at.tt.Type("z")
	at.frames()
	if at.text.Peek() != "a\r\nbc" || at.changes != changes {
		t.Fatalf("read only typed: %q, %d changes", at.text.Peek(), at.changes-changes)
	}
}

// A disabled area takes no focus and so no typing.
func TestCodeAreaDisabled(t *testing.T) {
	at := newCodeAreaTest(t, "one", &CodeArea{Label: "Value", AutoFocus: true, Disabled: true})
	at.tt.ClickAt(ui.Point{X: 100, Y: 20})
	at.frames()
	at.tt.Type("x")
	at.frames()
	if at.text.Peek() != "one" || at.changes != 0 || at.area.state.Focused() {
		t.Fatalf("disabled: %q, %d changes, focused %v", at.text.Peek(), at.changes, at.area.state.Focused())
	}
}

// The sticky scroll setting reaches an open area, read-only ones too.
func TestCodeAreaStickyScroll(t *testing.T) {
	t.Cleanup(func() { widgets.SetStickyScroll(true) })
	at := newCodeAreaTest(t, "{\n  \"a\": 1\n}", &CodeArea{Language: LanguageJSON, ReadOnly: true})
	if at.area.state.NoStickyScroll {
		t.Fatal("sticky scroll off by default")
	}
	widgets.SetStickyScroll(false)
	at.frames()
	if !at.area.state.NoStickyScroll {
		t.Fatal("turning sticky scroll off did not reach the open area")
	}
	widgets.SetStickyScroll(true)
	at.frames()
	if at.area.state.NoStickyScroll {
		t.Fatal("turning sticky scroll back on did not reach the open area")
	}
}

func TestCodeAreaLanguage(t *testing.T) {
	at := newCodeAreaTest(t, "select `a`", &CodeArea{Language: LanguageSQL, Dialect: sqltext.MySQL})
	lang := at.area.state.Buffer.Language()
	if lang == nil || lang.Name != "SQL" {
		t.Fatalf("SQL: %v", lang)
	}
	if hf, ok := lang.Tokenizer.(code.HighlighterFunc); !ok {
		t.Fatalf("SQL tokenizer is %T, want HighlighterFunc", lang.Tokenizer)
	} else if h, ok := hf(at.area.state.Buffer.Snapshot(), nil).(*sqlHighlighter); !ok || h.dialect != sqltext.MySQL {
		t.Fatal("not highlighted in MySQL's dialect")
	}
	at.area.Dialect = sqltext.Postgres
	at.area.Refresh()
	at.frames()
	lang = at.area.state.Buffer.Language()
	if hf, ok := lang.Tokenizer.(code.HighlighterFunc); !ok {
		t.Fatalf("SQL tokenizer is %T, want HighlighterFunc", lang.Tokenizer)
	} else if h, ok := hf(at.area.state.Buffer.Snapshot(), nil).(*sqlHighlighter); !ok || h.dialect != sqltext.Postgres {
		t.Fatal("the dialect changed, not the highlighter")
	}

	json := code.LanguageNamed("JSON")
	if json == nil {
		t.Fatal("no JSON language")
	}
	at = newCodeAreaTest(t, "not json", &CodeArea{Language: LanguageJSON})
	if at.area.state.Buffer.Language() != json {
		t.Fatal("JSON area not JSON")
	}

	at = newCodeAreaTest(t, " {\"a\": [1, 2]}\n", &CodeArea{Language: LanguageDetected})
	if at.area.state.Buffer.Language() != json {
		t.Fatal("JSON text not detected")
	}
	at.text.Set("hello")
	at.frames()
	if at.area.state.Buffer.Language() != nil {
		t.Fatal("plain text detected as JSON")
	}
	at.text.Set("[1]")
	at.frames()
	if at.area.state.Buffer.Language() != json {
		t.Fatal("JSON set from outside not detected")
	}
}

// A value is data, typed as it is: no bracket or quote closes itself,
// Enter adds no indentation, and an edit keeps the line endings of the
// lines it did not touch, mixed or not.
func TestCodeAreaTypesData(t *testing.T) {
	at := newCodeAreaTest(t, "  a", &CodeArea{Label: "Value", Language: LanguageJSON, AutoFocus: true})
	at.area.state.Select(3, 3)
	at.frames()
	at.tt.Key(0, ui.KeyEnter)
	at.frames()
	at.tt.Type("(")
	at.frames()
	at.tt.Type(`"`)
	at.frames()
	if at.text.Peek() != "  a\n(\"" {
		t.Fatalf("typed: %q", at.text.Peek())
	}

	at = newCodeAreaTest(t, "a\r\nb\nc", &CodeArea{Label: "Value", AutoFocus: true})
	at.area.state.Select(5, 5)
	at.frames()
	at.tt.Type("d")
	at.frames()
	if at.text.Peek() != "a\r\nb\ncd" {
		t.Fatalf("mixed line endings after an edit: %q", at.text.Peek())
	}
	// Enter on the last line, which has no ending, ends it as the line
	// before it ends.
	at.tt.Key(0, ui.KeyEnter)
	at.frames()
	if at.text.Peek() != "a\r\nb\ncd\n" {
		t.Fatalf("a new line after a line ending in \\n: %q", at.text.Peek())
	}

	at = newCodeAreaTest(t, "a\r\nb", &CodeArea{Label: "Value", AutoFocus: true})
	at.area.state.Select(4, 4)
	at.frames()
	at.tt.Key(0, ui.KeyEnter)
	at.frames()
	if at.text.Peek() != "a\r\nb\r\n" {
		t.Fatalf("a new line in a text with \\r\\n: %q", at.text.Peek())
	}
}
