package sqltext

import (
	"reflect"
	"testing"
)

func TestSplit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		d    Dialect
		src  string
		want []string
	}{
		{"basic", Generic, "select 1; select 2;", []string{"select 1", "select 2"}},
		{"no trailing semicolon", Generic, "  select 1 ;\n\n select 2  ", []string{"select 1", "select 2"}},
		{"semicolon in string", Generic, "select ';'; x", []string{"select ';'", "x"}},
		{"semicolon in comment", Generic, "select 1 -- a;b\n; x", []string{"select 1 -- a;b", "x"}},
		{"semicolon in block comment", Generic, "select /* ; */ 1", []string{"select /* ; */ 1"}},
		{"semicolon in quoted ident", Postgres, `select "a;b"; x`, []string{`select "a;b"`, "x"}},
		{"dollar quote", Postgres, "create function f() as $$ begin; end; $$ language sql; select 1", []string{"create function f() as $$ begin; end; $$ language sql", "select 1"}},
		{"mysql backtick", MySQL, "select `a;b`; x", []string{"select `a;b`", "x"}},
		{"drop empty and comment-only", Generic, ";; -- only\n; /* c */ ; select 1", []string{"select 1"}},
		{"unterminated string", Generic, "select 'abc; def", []string{"select 'abc; def"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stmts := SplitWith(tt.src, tt.d, SplitOptions{})
			var got []string
			for _, s := range stmts {
				if tt.src[s.Start:s.End] != s.Text {
					t.Fatalf("Text %q does not match range", s.Text)
				}
				got = append(got, s.Text)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSplitUnicodeOffsets(t *testing.T) {
	t.Parallel()
	src := "select 'héllo — 日本'; select 2"
	stmts := SplitWith(src, Generic, SplitOptions{})
	if len(stmts) != 2 || stmts[1].Start != 28 || stmts[1].Text != "select 2" {
		t.Fatalf("got %+v", stmts)
	}
}

func TestStatementAt(t *testing.T) {
	t.Parallel()
	src := "select 1;  select 2;\n\nselect 'héllo — 日本';\n"
	// byte offsets: "select 1" 0..8, "select 2" 11..19, third 22..48.
	tests := []struct {
		name  string
		src   string
		caret int
		want  string
		ok    bool
	}{
		{"start", src, 0, "select 1", true},
		{"inside first", src, 3, "select 1", true},
		{"end of first before semicolon", src, 8, "select 1", true},
		{"after semicolon same line", src, 9, "select 1", true},
		{"between on same line as previous end", src, 10, "select 1", true},
		{"start of second", src, 11, "select 2", true},
		{"blank line directly after previous picks previous", src, 21, "select 2", true},
		{"inside unicode statement", src, 30, "select 'héllo — 日本'", true},
		{"after final semicolon", src, 48, "select 'héllo — 日本'", true},
		{"end of text on new line falls back to previous", src, 49, "select 'héllo — 日本'", true},
		{"leading blank picks next", "\n\nselect 1", 0, "select 1", true},
		{"empty", "", 0, "", false},
		{"comments only", "-- x\n", 2, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := StatementAt(tt.src, tt.caret, Generic)
			if ok != tt.ok || got.Text != tt.want {
				t.Fatalf("got %q,%v want %q,%v", got.Text, ok, tt.want, tt.ok)
			}
		})
	}
}
