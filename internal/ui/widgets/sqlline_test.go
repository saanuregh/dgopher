package widgets

import (
	"strings"
	"testing"

	"dgopher/internal/sqltext"

	"github.com/egoist/mygo/style"
)

func TestSQLLineSpans(t *testing.T) {
	syntax := map[sqltext.Kind]style.Color{
		sqltext.Keyword: style.Hex("#111111"),
		sqltext.String:  style.Hex("#222222"),
		sqltext.Number:  style.Hex("#333333"),
	}
	spans := sqlLineSpans("UPDATE orders\n   SET status = 'shipped'\tWHERE id = 42", sqltext.Postgres, syntax, 200)
	var text strings.Builder
	styles := map[string]style.Attr{}
	for _, s := range spans {
		text.WriteString(s.Text)
		styles[s.Text] = s.Style
	}
	if got := text.String(); got != "UPDATE orders SET status = 'shipped' WHERE id = 42" {
		t.Fatalf("text %q: whitespace is not one line", got)
	}
	for word, want := range map[string]style.Attr{
		"UPDATE":    style.TextColor(syntax[sqltext.Keyword]),
		"'shipped'": style.TextColor(syntax[sqltext.String]),
		"42":        style.TextColor(syntax[sqltext.Number]),
		"orders":    {},
	} {
		if styles[word] != want {
			t.Errorf("%s styled %v, want %v", word, styles[word], want)
		}
	}

	cut := sqlLineSpans("SELECT 'a very long string that goes on'", sqltext.Postgres, syntax, 12)
	text.Reset()
	for _, s := range cut {
		text.WriteString(s.Text)
	}
	if got := text.String(); got != "SELECT 'a ve…" {
		t.Fatalf("cut text %q", got)
	}
}

// A line comment ends where its line did, not at the end of the joined line.
func TestSQLLineSpansComment(t *testing.T) {
	syntax := map[sqltext.Kind]style.Color{sqltext.Keyword: style.Hex("#111111"), sqltext.Comment: style.Hex("#444444")}
	spans := sqlLineSpans("SELECT 1 -- note\nFROM t", sqltext.Postgres, syntax, 200)
	var text strings.Builder
	for _, s := range spans {
		text.WriteString(s.Text)
		if strings.Contains(s.Text, "FROM") && s.Style != style.TextColor(syntax[sqltext.Keyword]) {
			t.Fatalf("FROM styled %v as part of %q", s.Style, s.Text)
		}
	}
	if got := text.String(); got != "SELECT 1 -- note FROM t" {
		t.Fatalf("text %q", got)
	}
}

// Cut as OneLine cuts: the same text, with or without the ellipsis.
func TestSQLLineSpansCutsAsOneLine(t *testing.T) {
	for _, sql := range []string{"SELECT  1", "SELECT 1 FROM t", "SELECT 12", "SELECT\n\n1 ", "SELECT 'a b'   FROM t -- x"} {
		for n := 1; n <= 30; n++ {
			var text strings.Builder
			for _, s := range sqlLineSpans(sql, sqltext.Postgres, nil, n) {
				text.WriteString(s.Text)
			}
			if got, want := text.String(), OneLine(sql, n); got != want {
				t.Fatalf("%q cut at %d: %q, OneLine %q", sql, n, got, want)
			}
		}
	}
}
