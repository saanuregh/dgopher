package sqltext

import (
	"reflect"
	"strings"
	"testing"
)

var formatInputs = []struct {
	d   Dialect
	src string
}{
	{Generic, "select a, b, count(*) from users u left join orders o on o.uid=u.id where a=1 and b between 1 and 2 or c in (select 1) group by a order by b limit 3 offset 4"},
	{Postgres, "with x as (select 1) select * from x union all select 2; update t set a=1, b=2 where id=$1 returning *"},
	{Postgres, "insert into t (a) values ('it''s; -- not a comment') on conflict do update set a = excluded.a"},
	{Postgres, "select $$ a ; b $$, E'x\\'y', \"Quoted Ident\" from t -- trailing comment\n where a::int > 1 /* block */"},
	{MySQL, "select `a`, \"s\" # mysql comment\nfrom t where x = @v and y = ?"},
	{ClickHouse, "select * from t final prewhere a = 1 where b = 2 settings max_threads = 1 format JSON"},
	{Generic, "select a - -1, 'unterminated"},
	{Generic, "select 1;; -- trailing\n"},
	{Generic, "-- leading\nselect 1 -- end\n;"},
	{Generic, "select*from t cross join u natural join v full outer join w on true"},
	{Postgres, "select 'héllo — 日本' as \"名前\""},
	{Generic, "/* unterminated"},
	{Generic, ""},
}

func TestFormatPreservesTokens(t *testing.T) {
	t.Parallel()
	for _, in := range formatInputs {
		out := FormatWith(in.src, in.d, SplitOptions{})
		want := significantTexts(in.src, in.d)
		got := significantTexts(out, in.d)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("token sequence changed\ninput:  %q\noutput: %q\nwant %q\ngot  %q", in.src, out, want, got)
		}
	}
}

func TestFormatLayout(t *testing.T) {
	t.Parallel()
	got := FormatWith("select a, b from t join u on t.id = u.id where x = 1 and y = 2 order by a; delete from t", Generic, SplitOptions{})
	want := "SELECT\n  a,\n  b\nFROM t\nJOIN u\n  ON t.id = u.id\nWHERE x = 1\n  AND y = 2\nORDER BY a;\n\nDELETE FROM t"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestFormatKeepsCaseSensitiveNames(t *testing.T) {
	t.Parallel()
	cases := []struct {
		d         Dialect
		src, want string
	}{
		{ClickHouse, "select date, key, comment from events where date > 1", "SELECT\n  date,\n  key,\n  comment\nFROM events\nWHERE date > 1"},
		{MySQL, "select * from comment", "SELECT\n  *\nFROM comment"},
		{Postgres, "select date, key, comment from events", "SELECT\n  DATE,\n  KEY,\n  COMMENT\nFROM events"},
		{MySQL, "select first, last, format, filter, settings, final, array, global from t",
			"SELECT\n  first,\n  last,\n  format,\n  filter,\n  settings,\n  final,\n  array,\n  global\nFROM t"},
	}
	for _, c := range cases {
		if got := FormatWith(c.src, c.d, SplitOptions{}); got != c.want {
			t.Errorf("%v %q:\ngot  %q\nwant %q", c.d, c.src, got, c.want)
		}
	}
	// Keywords that are common names keep their case; only whitespace changes.
	src := "SELECT first, last, format, filter, settings, final, array, global, nulls, semi, anti, asof, paste, qualify, offset, all " +
		"FROM (SELECT 1 AS first, 1 AS last, 1 AS format, 1 AS filter, 1 AS settings, 1 AS final, 1 AS array, 1 AS global, " +
		"1 AS nulls, 1 AS semi, 1 AS anti, 1 AS asof, 1 AS paste, 1 AS qualify, 1 AS offset, 1 AS all)"
	for _, d := range []Dialect{ClickHouse, MySQL} {
		got := FormatWith(src, d, SplitOptions{})
		if strings.Join(strings.Fields(got), " ") != src {
			t.Errorf("%v: names changed: %q", d, got)
		}
	}
}

func TestFormatJoinModifiers(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]string{
		"select * from a left semi join b on a.x = b.x": "\nLEFT semi JOIN b\n",
		"select * from a array join b":                  "\narray JOIN b",
		"select * from a asof join b on a.x = b.x":      "\nasof JOIN b\n",
	} {
		if got := FormatWith(src, ClickHouse, SplitOptions{}); !strings.Contains(got, want) {
			t.Errorf("%q: got %q, want it to contain %q", src, got, want)
		}
	}
	if got := FormatWith("select * from a positional join b", Postgres, SplitOptions{}); !strings.Contains(got, "\nPOSITIONAL JOIN b") {
		t.Errorf("positional: got %q", got)
	}
}

func TestFormatNeverCreatesComment(t *testing.T) {
	t.Parallel()
	cases := []struct {
		d   Dialect
		src string
	}{
		{MySQL, "--seleCt"},
		{MySQL, "select 1--1 from t"},
		{MySQL, "select 1 - -1 from t"},
		{Generic, "select 1 - -1 from t"},
		{ClickHouse, "select 1 #x from t"},
		{Generic, "select 2 / *x from t"},
	}
	nonKeyword := func(src string, d Dialect) (texts []string, comments int) {
		for _, tk := range Tokenize(src, d) {
			switch tk.Kind {
			case Comment:
				comments++
			case Whitespace, Keyword:
			default:
				texts = append(texts, tk.Text)
			}
		}
		return
	}
	for _, c := range cases {
		out := FormatWith(c.src, c.d, SplitOptions{})
		wantT, wantC := nonKeyword(c.src, c.d)
		gotT, gotC := nonKeyword(out, c.d)
		if !reflect.DeepEqual(gotT, wantT) || gotC > wantC {
			t.Errorf("%v %q -> %q: tokens %q (want %q), comments %d (want %d)", c.d, c.src, out, gotT, wantT, gotC, wantC)
		}
		if again := FormatWith(out, c.d, SplitOptions{}); again != out {
			t.Errorf("%v %q not idempotent: %q -> %q", c.d, c.src, out, again)
		}
	}
}

// ClickHouse's FORMAT and SETTINGS start a clause only where one can be:
// as a column name they stay in the select list.
func TestFormatClickHouseClauseWordsAsNames(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"select a, format, settings from t":                    "SELECT\n  a,\n  format,\n  settings\nFROM t",
		"select format from t":                                 "SELECT\n  format\nFROM t",
		"select a as settings from t":                          "SELECT\n  a AS settings\nFROM t",
		"select a from t settings max_threads = 1 format JSON": "SELECT\n  a\nFROM t\nsettings max_threads = 1\nformat JSON",
	}
	for src, want := range cases {
		if got := FormatWith(src, ClickHouse, SplitOptions{}); got != want {
			t.Errorf("%q:\ngot  %q\nwant %q", src, got, want)
		}
	}
}
