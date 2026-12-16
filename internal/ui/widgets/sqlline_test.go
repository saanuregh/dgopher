package widgets

import (
	"strings"
	"testing"
	"unicode/utf8"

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

func TestWidgetsCutNonPositiveAndSQLLineSpansCapped(t *testing.T) {
	for _, n := range []int{0, -1, -100} {
		if got := Cut("hello", n); got != "" {
			t.Errorf("Cut(%q, %d) = %q, want empty", "hello", n, got)
		}
		if got := Cut("", n); got != "" {
			t.Errorf("Cut(%q, %d) = %q, want empty", "", n, got)
		}
	}

	syntax := map[sqltext.Kind]style.Color{
		sqltext.Keyword: style.Hex("#111111"),
		sqltext.String:  style.Hex("#222222"),
		sqltext.Comment: style.Hex("#333333"),
	}
	hugeScript := strings.Repeat("SELECT 1; ", 20_000)
	if pref := sqlLinePrefix(hugeScript, 80); len(pref) >= 1024 || !utf8.ValidString(pref) {
		t.Fatalf("sqlLinePrefix not bounded/valid: len=%d valid=%v", len(pref), utf8.ValidString(pref))
	}

	cases := []struct {
		name string
		sql  string
		n    int
	}{
		{"huge_script", hugeScript, 80},
		{"huge_string", "SELECT '" + strings.Repeat("日a", 50_000) + "'", 40},
		{"leading_spaces", strings.Repeat(" ", 500) + "SELECT 1 FROM orders", 20},
		{"keyword_prefix_ident", "SELECTX" + strings.Repeat("a", 500) + " FROM orders", 6},
		{"line_comment_then_huge", "SELECT 1 -- note\nFROM t; " + hugeScript, 40},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spans := sqlLineSpans(tc.sql, sqltext.Postgres, syntax, tc.n)
			var text strings.Builder
			for _, sp := range spans {
				text.WriteString(sp.Text)
			}
			if got, want := text.String(), OneLine(tc.sql, tc.n); got != want {
				t.Fatalf("text=%q, want OneLine=%q", got, want)
			}
			if tc.name == "keyword_prefix_ident" && len(spans) > 0 && spans[0].Style == style.TextColor(syntax[sqltext.Keyword]) {
				t.Fatalf("truncated identifier %q falsely styled as Keyword", spans[0].Text)
			}
			if tc.name == "line_comment_then_huge" {
				foundFrom := false
				for _, sp := range spans {
					if sp.Text == "FROM" && sp.Style == style.TextColor(syntax[sqltext.Keyword]) {
						foundFrom = true
					}
				}
				if !foundFrom {
					t.Fatalf("FROM not styled as Keyword: %+v", spans)
				}
			}
		})
	}
}
