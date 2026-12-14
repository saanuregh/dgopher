package sqltext

import (
	"reflect"
	"strings"
	"testing"
)

func kinds(toks []Token) []Kind {
	var out []Kind
	for _, t := range toks {
		if t.Kind != Whitespace {
			out = append(out, t.Kind)
		}
	}
	return out
}

func checkCoverage(t *testing.T, src string, toks []Token) {
	t.Helper()
	pos := 0
	for _, tok := range toks {
		if tok.Start != pos || tok.End <= tok.Start || tok.End > len(src) || tok.Text != src[tok.Start:tok.End] {
			t.Fatalf("bad token %+v at pos %d in %q", tok, pos, src)
		}
		pos = tok.End
	}
	if pos != len(src) {
		t.Fatalf("tokens end at %d, want %d for %q", pos, len(src), src)
	}
}

// significantTexts returns non-whitespace token texts, upper-casing keywords.
func significantTexts(src string, d Dialect) []string {
	var out []string
	for _, t := range Tokenize(src, d) {
		switch t.Kind {
		case Whitespace:
		case Keyword:
			out = append(out, strings.ToUpper(t.Text))
		default:
			out = append(out, t.Text)
		}
	}
	return out
}

func TestTokenize(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		d    Dialect
		src  string
		want []Kind
	}{
		{"line comment", Generic, "a -- c\nb", []Kind{Identifier, Comment, Identifier}},
		{"block comment", Generic, "/* x */a", []Kind{Comment, Identifier}},
		{"pg nested block", Postgres, "/* a /* b */ c */x", []Kind{Comment, Identifier}},
		{"generic not nested", Generic, "/* a /* b */ c", []Kind{Comment, Identifier}},
		{"mysql comment ends at its first close", MySQL, "/*@/*/x", []Kind{Comment, Identifier}},
		{"sqlite comment ends at its first close", SQLite, "/*/*/x", []Kind{Comment, Identifier}},
		{"pg nested opener before a close", Postgres, "/*@/*/x", []Kind{Comment}},
		{"unterminated block", Postgres, "a /* never", []Kind{Identifier, Comment}},
		{"hash comment mysql", MySQL, "a # c\nb", []Kind{Identifier, Comment, Identifier}},
		{"hash comment clickhouse", ClickHouse, "# c", []Kind{Comment}},
		{"hash operator pg", Postgres, "a #> b", []Kind{Identifier, Operator, Identifier}},
		{"string doubled quote", Generic, "'it''s'", []Kind{String}},
		{"unterminated string", Generic, "'abc", []Kind{String}},
		{"mysql backslash", MySQL, `'a\'b' x`, []Kind{String, Identifier}},
		{"mysql double quoted string", MySQL, `"a\"b"`, []Kind{String}},
		{"clickhouse backslash", ClickHouse, `'a\'b'`, []Kind{String}},
		{"pg backslash is literal", Postgres, `'a\' b`, []Kind{String, Identifier}},
		{"pg E string", Postgres, `E'a\'b' x`, []Kind{String, Identifier}},
		{"pg dollar", Postgres, "$$ a;'b $$ x", []Kind{String, Identifier}},
		{"pg dollar tag", Postgres, "$fn$ $$ ; $fn$", []Kind{String}},
		{"pg unterminated dollar", Postgres, "$x$ abc", []Kind{String}},
		{"pg quoted ident", Postgres, `"My ""T"""`, []Kind{QuotedIdent}},
		{"generic quoted ident", Generic, `"a"`, []Kind{QuotedIdent}},
		{"clickhouse quoted idents", ClickHouse, "\"a\" `b`", []Kind{QuotedIdent, QuotedIdent}},
		{"mysql backtick", MySQL, "`we``ird`", []Kind{QuotedIdent}},
		{"unterminated quoted ident", Postgres, `"abc`, []Kind{QuotedIdent}},
		{"pg positional param", Postgres, "$1 $23", []Kind{Param, Param}},
		{"question param", Generic, "?", []Kind{Param}},
		{"named param", Generic, ":name", []Kind{Param}},
		{"cast is not param", Postgres, "a::int", []Kind{Identifier, Operator, Keyword}},
		{"mysql variable", MySQL, "@v @@session.x", []Kind{Param, Param}},
		{"numbers", Generic, "1 1.5 .5 1e10 2.5E-3 0xFF", []Kind{Number, Number, Number, Number, Number, Number}},
		{"keyword case", Generic, "SeLeCt x", []Kind{Keyword, Identifier}},
		{"function stays identifier", Generic, "count(x)", []Kind{Identifier, Punct, Identifier, Punct}},
		{"pg keywords", Postgres, "returning ilike", []Kind{Keyword, Keyword}},
		{"mysql keywords", MySQL, "auto_increment engine", []Kind{Keyword, Keyword}},
		{"clickhouse keywords", ClickHouse, "prewhere final sample array join format settings engine", []Kind{Keyword, Keyword, Keyword, Keyword, Keyword, Keyword, Keyword, Keyword}},
		{"generic lacks dialect keywords", Generic, "prewhere", []Kind{Identifier}},
		{"operators", Generic, "a <= b <> c || d", []Kind{Identifier, Operator, Identifier, Operator, Identifier, Operator, Identifier}},
		{"punct", Generic, "(a, b);", []Kind{Punct, Identifier, Punct, Identifier, Punct, Punct}},
		{"unknown", Generic, "\\", []Kind{Unknown}},
		{"unicode", Generic, "'héllo — 日本' 名前", []Kind{String, Identifier}},
		{"pg unicode escape string", Postgres, `U&'d\0061t''a' x`, []Kind{String, Identifier}},
		{"pg unicode escape ident", Postgres, `u&"x\0079""" x`, []Kind{QuotedIdent, Identifier}},
		{"pg unicode escape uescape", Postgres, `U&"a" UESCAPE '!'`, []Kind{QuotedIdent, Identifier, String}},
		{"mysql no unicode escape", MySQL, `U&'a'`, []Kind{Identifier, Operator, String}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			toks := Tokenize(tt.src, tt.d)
			checkCoverage(t, tt.src, toks)
			if got := kinds(toks); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("kinds = %v, want %v (%+v)", got, tt.want, toks)
			}
		})
	}
}

func TestTokenizeNonASCIIIdent(t *testing.T) {
	t.Parallel()
	for _, d := range []Dialect{Generic, Postgres, MySQL, ClickHouse, SQLite} {
		src := "SELECT 🙂x, x\u00a0y, café\u2028z FROM t"
		toks := Tokenize(src, d)
		checkCoverage(t, src, toks)
		var idents []string
		for _, tok := range toks {
			if tok.Kind == Identifier {
				idents = append(idents, tok.Text)
			}
		}
		want := []string{"🙂x", "x\u00a0y", "café\u2028z", "t"}
		if d == ClickHouse { // ClickHouse reads U+00A0 and U+2028 as spaces
			want = []string{"🙂x", "x", "y", "café", "z", "t"}
		}
		if !reflect.DeepEqual(idents, want) {
			t.Fatalf("dialect %d: identifiers = %q, want %q", d, idents, want)
		}
	}
	dollar := map[Dialect]bool{Postgres: true, MySQL: true, ClickHouse: true, SQLite: true}
	for _, d := range []Dialect{Generic, Postgres, MySQL, ClickHouse, SQLite} {
		toks := Tokenize("a$b", d)
		if got := len(toks) == 1 && toks[0].Kind == Identifier; got != dollar[d] {
			t.Fatalf("dialect %d: a$b one identifier = %v, want %v (%+v)", d, got, dollar[d], toks)
		}
	}
	if toks := Tokenize("1abc", ClickHouse); len(toks) != 1 || toks[0].Kind != Identifier {
		t.Fatalf("clickhouse 1abc = %+v, want one identifier", toks)
	}
	if got := kinds(Tokenize("1abc", Postgres)); !reflect.DeepEqual(got, []Kind{Number, Identifier}) {
		t.Fatalf("postgres 1abc kinds = %v", got)
	}
}

func TestTokenizeUnicodeOffsets(t *testing.T) {
	t.Parallel()
	src := "'héllo — 日本' x"
	toks := Tokenize(src, Generic)
	last := toks[len(toks)-1]
	if last.Text != "x" || last.Start != 20 || last.End != 21 {
		t.Fatalf("last token = %+v, want byte offsets 20..21", last)
	}
}

func TestKeywords(t *testing.T) {
	t.Parallel()
	kw := Keywords(ClickHouse)
	has := map[string]bool{}
	for _, k := range kw {
		if k != strings.ToUpper(k) {
			t.Fatalf("keyword %q not upper-case", k)
		}
		has[k] = true
	}
	for _, k := range []string{"SELECT", "PREWHERE", "FINAL"} {
		if !has[k] {
			t.Fatalf("missing %s", k)
		}
	}
}

func FuzzTokenize(f *testing.F) {
	for _, in := range formatInputs {
		f.Add(in.src, int(in.d))
	}
	f.Add("$a$ $b$ /* /* */ '\\", 1)
	f.Fuzz(func(t *testing.T, src string, d int) {
		dialect := Dialect(((d % 5) + 5) % 5)
		toks := Tokenize(src, dialect)
		checkCoverage(t, src, toks)
		SplitWith(src, dialect, SplitOptions{})
		Classify(src, dialect)
		n := len(src)
		CompletionAt(src, n/2, dialect)
		StatementAt(src, n/2, dialect)
		if got, want := significantTexts(FormatWith(src, dialect, SplitOptions{}), dialect), significantTexts(src, dialect); !reflect.DeepEqual(got, want) {
			t.Fatalf("Format changed tokens for %q", src)
		}
	})
}

type textKind struct {
	Text string
	Kind Kind
}

func significantTokens(src string, d Dialect) []textKind {
	var out []textKind
	for _, tok := range Tokenize(src, d) {
		if tok.Kind != Whitespace {
			out = append(out, textKind{tok.Text, tok.Kind})
		}
	}
	return out
}

// tokenCase is source in a dialect and the tokens it should give, whitespace left out.
type tokenCase struct {
	d    Dialect
	src  string
	want []textKind
}

func checkTokens(t *testing.T, tests []tokenCase) {
	t.Helper()
	for _, tt := range tests {
		checkCoverage(t, tt.src, Tokenize(tt.src, tt.d))
		if got := significantTokens(tt.src, tt.d); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("Tokenize(%q, %v) = %+v, want %+v", tt.src, tt.d, got, tt.want)
		}
	}
}

func TestTokenizePostgresOperators(t *testing.T) {
	t.Parallel()
	checkTokens(t, []tokenCase{
		{Postgres, "data ? 'k'", []textKind{{"data", Identifier}, {"?", Operator}, {"'k'", String}}},
		{Postgres, "data ?| x", []textKind{{"data", Identifier}, {"?|", Operator}, {"x", Identifier}}},
		{Postgres, "data ?& x", []textKind{{"data", Identifier}, {"?&", Operator}, {"x", Identifier}}},
		{Postgres, "data #- '{a}'", []textKind{{"data", Identifier}, {"#-", Operator}, {"'{a}'", String}}},
		{Postgres, "a !~* 'x'", []textKind{{"a", Identifier}, {"!~*", Operator}, {"'x'", String}}},
		{Postgres, "b @@ q", []textKind{{"b", Identifier}, {"@@", Operator}, {"q", Identifier}}},
		{Postgres, "7 // 2", []textKind{{"7", Number}, {"//", Operator}, {"2", Number}}},
		{Postgres, "2 ** 3", []textKind{{"2", Number}, {"**", Operator}, {"3", Number}}},
		{Postgres, "7 /* c */ 2", []textKind{{"7", Number}, {"/* c */", Comment}, {"2", Number}}},
		{Postgres, "7 //* c */ 2", []textKind{{"7", Number}, {"/", Operator}, {"/* c */", Comment}, {"2", Number}}},
		{Postgres, "a #--c", []textKind{{"a", Identifier}, {"#", Operator}, {"--c", Comment}}},
		{Postgres, "x = $1", []textKind{{"x", Identifier}, {"=", Operator}, {"$1", Param}}},
		{MySQL, "x = ?", []textKind{{"x", Identifier}, {"=", Operator}, {"?", Param}}},
		{SQLite, "x = ?", []textKind{{"x", Identifier}, {"=", Operator}, {"?", Param}}},
	})
}

func TestTokenizePrefixedStrings(t *testing.T) {
	t.Parallel()
	checkTokens(t, []tokenCase{
		{Postgres, "x'ff'", []textKind{{"x'ff'", String}}},
		{Postgres, "B'01'", []textKind{{"B'01'", String}}},
		{Generic, "n'abc'", []textKind{{"n'abc'", String}}},
		{SQLite, "X'ff'", []textKind{{"X'ff'", String}}},
		{MySQL, "x'ff'", []textKind{{"x'ff'", String}}},
		{MySQL, `N'a\'b'`, []textKind{{`N'a\'b'`, String}}},
		{Postgres, "n'a''b'", []textKind{{"n'a''b'", String}}},
		{Postgres, "max'a'", []textKind{{"max", Identifier}, {"'a'", String}}},
	})
}

func TestTokenizeNumbers(t *testing.T) {
	t.Parallel()
	checkTokens(t, []tokenCase{
		{Postgres, "0b101", []textKind{{"0b101", Number}}},
		{Postgres, "0o17", []textKind{{"0o17", Number}}},
		{Postgres, "1_000", []textKind{{"1_000", Number}}},
		{Postgres, "0x1F", []textKind{{"0x1F", Number}}},
		{Postgres, "0x_FF", []textKind{{"0x_FF", Number}}},
		{Postgres, "1_000.5_5", []textKind{{"1_000.5_5", Number}}},
		{Postgres, "1e", []textKind{{"1", Number}, {"e", Identifier}}},
		{Postgres, "1__0", []textKind{{"1", Number}, {"__0", Identifier}}},
		{MySQL, "0b101", []textKind{{"0b101", Number}}},
		{MySQL, "1_000", []textKind{{"1", Number}, {"_000", Identifier}}},
		{Generic, "0b101", []textKind{{"0", Number}, {"b101", Identifier}}},
	})
}

func TestDecodeQuoted(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		d         Dialect
		src, want string
	}{
		{Postgres, `E'transaction_\562ead_only'`, "transaction_read_only"},
		{Postgres, `E'\x72ead'`, "read"},
		{Postgres, `E'\xc3\xa9\303\251'`, "éé"},
		{Postgres, `E'a\u00e9\n'`, "aé\n"},
		{Postgres, `E'it''s'`, "it's"},
		{Postgres, `U&"a\0062\\"`, `ab\`},
		{Postgres, `"a""b"`, `a"b`},
		{Postgres, `'plain'`, "plain"},
		{Postgres, `$$s3://prod-lake/x.csv$$`, "s3://prod-lake/x.csv"},
		{Postgres, `$tag$s3://prod-lake/it's.csv$tag$`, "s3://prod-lake/it's.csv"},
		{ClickHouse, `$$s3://prod-lake/x.csv$$`, "s3://prod-lake/x.csv"},
		{ClickHouse, `$t$a'b$t$`, "a'b"},
		{ClickHouse, `'read\x6fnly'`, "readonly"},
		{ClickHouse, "`read\\x6fnly`", "readonly"},
		{ClickHouse, "`a\\`b`", "a`b"},
		{ClickHouse, `"a\"b\\c\n"`, "a\"b\\c\n"},
		{SQLite, `[a b]`, "a b"},
		{MySQL, "`a``b`", "a`b"},
	} {
		if got := DecodeQuoted(c.src, c.d); got != c.want {
			t.Errorf("%v %s: got %q, want %q", c.d, c.src, got, c.want)
		}
	}
}

// Only a backslash, or on MySQL a double quote, can read differently under
// another quoting rule: other text is classified once, as it always was.
func TestQuotingVariants(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		d    Dialect
		src  string
		want int
	}{
		{Postgres, `SELECT 'a', "b"`, 1},
		{Postgres, `SELECT 'a\'`, 2},
		{MySQL, `SELECT 'a'`, 1},
		{MySQL, `SELECT 'a\'`, 2},
		{MySQL, `SELECT "a"`, 2},
		{MySQL, `SELECT "a\"`, 4},
		{ClickHouse, `SELECT 'a\'`, 1},
		{SQLite, `SELECT "a\"`, 1},
		{Generic, `SELECT "a\"`, 1},
	} {
		got := quotingVariants(c.d, c.src)
		if len(got) != c.want || got[0] != defaultQuoting(c.d) {
			t.Errorf("%s: %+v, want %d starting with the default", c.src, got, c.want)
		}
	}
	for _, c := range []struct {
		d   Dialect
		src string
	}{
		{Postgres, "UPDATE t SET a = 1 WHERE id = 1 OR 1 = 1"},
		{Postgres, "SELECT 1; DELETE FROM t"},
		{Postgres, "DO $$ BEGIN EXECUTE 'DROP TABLE t'; END $$"},
		{Postgres, "SELECT pg_advisory_lock(1)"},
		{MySQL, "CREATE PROCEDURE p() BEGIN SELECT 1; DELETE FROM t; END"},
		{MySQL, "PREPARE s FROM 'DELETE FROM t'"},
		{MySQL, "SELECT 'it''s'"},
		{MySQL, "/*! DELETE FROM t */"},
		{SQLite, `SELECT [a']; DROP TABLE t; --'`},
	} {
		if got, want := Classify(c.src, c.d), classifyQuoted(c.src, c.d, defaultQuoting(c.d)); got != want {
			t.Errorf("%s: %+v, the default rule reads %+v", c.src, got, want)
		}
	}
}
