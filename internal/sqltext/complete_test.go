package sqltext

import (
	"reflect"
	"strings"
	"testing"
)

func TestCompletionAt(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		d    Dialect
		src  string // '|' marks the caret and is removed
		want CompletionContext
	}{
		{"after from", Generic, "select * from |", CompletionContext{PrefixStart: 14, WantTable: true, InQueryFrom: true}},
		{"typing table", Generic, "select * from us|", CompletionContext{Prefix: "us", PrefixStart: 14, WantTable: true, InQueryFrom: true}},
		{"schema qualified table", Postgres, "select * from public.us|", CompletionContext{Prefix: "us", PrefixStart: 21, Qualifier: "public", WantTable: true, InQueryFrom: true}},
		{"quoted qualifier", Postgres, `select * from "My Schema".|`, CompletionContext{PrefixStart: 26, Qualifier: "My Schema", WantTable: true, InQueryFrom: true}},
		{"alias column", Generic, "select u.na| from users u", CompletionContext{Prefix: "na", PrefixStart: 9, Qualifier: "u",
			Tables: []TableRef{{Name: "users", Alias: "u"}}}},
		{"as alias and join", Postgres, "select | from public.users as u join orders o on o.uid = u.id", CompletionContext{PrefixStart: 7,
			Tables: []TableRef{{Schema: "public", Name: "users", Alias: "u"}, {Name: "orders", Alias: "o"}}}},
		{"comma continuation", Generic, "select * from a x, |", CompletionContext{PrefixStart: 19, WantTable: true, InQueryFrom: true,
			Tables: []TableRef{{Name: "a", Alias: "x"}}}},
		{"comma in select list", Generic, "select a, | from t", CompletionContext{PrefixStart: 10, Tables: []TableRef{{Name: "t"}}}},
		{"left join", Generic, "select * from a left join |", CompletionContext{PrefixStart: 26, WantTable: true, InQueryFrom: true, Tables: []TableRef{{Name: "a"}}}},
		{"update", Generic, "update |", CompletionContext{PrefixStart: 7, WantTable: true}},
		{"insert into", Generic, "insert into |", CompletionContext{PrefixStart: 12, WantTable: true}},
		{"describe", MySQL, "describe |", CompletionContext{PrefixStart: 9, WantTable: true}},
		{"where clause", Generic, "select * from t where a|", CompletionContext{Prefix: "a", PrefixStart: 22, Tables: []TableRef{{Name: "t"}}}},
		{"other statement ignored", Generic, "select * from a; select * from b where |", CompletionContext{PrefixStart: 39, Tables: []TableRef{{Name: "b"}}}},
		{"blank line between statements", Generic, "select * from a;\n\n|\n\nselect * from b", CompletionContext{PrefixStart: 18}},
		{"line right after a statement", Generic, "select * from a\n|\n\nselect * from b", CompletionContext{PrefixStart: 16, Tables: []TableRef{{Name: "a"}}}},
		{"unicode before caret", Generic, "select 'héllo — 日本', x.c| from t x", CompletionContext{Prefix: "c", PrefixStart: 30, Qualifier: "x", Tables: []TableRef{{Name: "t", Alias: "x"}}}},
		{"mysql backticks", MySQL, "select * from `my db`.`t 1` as `a b` where `a b`.|", CompletionContext{PrefixStart: 49, Qualifier: "a b",
			Tables: []TableRef{{Schema: "my db", Name: "t 1", Alias: "a b", SchemaQuoted: true, Quoted: true}}}},
		{"inside string", Generic, "select 'fro|m' from t", CompletionContext{Prefix: "fro", PrefixStart: 8}},
		{"sqlite brackets", SQLite, "SELECT [t].|", CompletionContext{PrefixStart: 11, Qualifier: "t"}},
		{"sqlite bracket table", SQLite, "select * from [my t] where [my t].|", CompletionContext{PrefixStart: 34, Qualifier: "my t",
			Tables: []TableRef{{Name: "my t", Quoted: true}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			caret := strings.Index(tt.src, "|")
			src := strings.Replace(tt.src, "|", "", 1)
			got := CompletionAt(src, caret, tt.d)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

func TestCompletionJoinLateral(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		"select * from a join lateral ",
		"select * from a cross join lateral ",
		"select * from a left join lateral ",
		"select * from lateral ",
	} {
		got := CompletionAt(src, len(src), Postgres)
		if !got.WantTable {
			t.Errorf("CompletionAt(%q).WantTable = false, want true", src)
		}
	}
	got := CompletionAt("select | from a join lateral f x on true", 7, Postgres)
	want := []TableRef{{Name: "a"}, {Name: "f", Alias: "x"}}
	if !reflect.DeepEqual(got.Tables, want) {
		t.Errorf("tables = %+v, want %+v", got.Tables, want)
	}
}

// The word being completed keeps a '$' inside a name, and leaves out a
// leading '$' sigil.
func TestCompletionPrefixDollar(t *testing.T) {
	t.Parallel()
	cases := []struct {
		src    string
		d      Dialect
		prefix string
	}{
		{"SELECT * FROM x$y", SQLite, "x$y"},
		{"SELECT $na", SQLite, "na"},
		{"SELECT * FROM a$", Postgres, "a$"},
	}
	for _, c := range cases {
		if got := CompletionAt(c.src, len(c.src), c.d).Prefix; got != c.prefix {
			t.Errorf("%q: prefix %q, want %q", c.src, got, c.prefix)
		}
	}
}

func TestCompletionLineCommentEnd(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		d   Dialect
		src string
	}{
		{Generic, "select * from t -- from "},
		{Postgres, "select * from t -- from"},
		{MySQL, "select * from t # from "},
	} {
		got := CompletionAt(tt.src, len(tt.src), tt.d)
		if got.WantTable || len(got.Tables) > 0 {
			t.Errorf("CompletionAt(%q) = %+v, want empty context", tt.src, got)
		}
	}
	src := "select * from t /* x */"
	if got := CompletionAt(src, len(src), Generic); len(got.Tables) == 0 {
		t.Errorf("after block comment: got %+v, want tables", got)
	}
}
