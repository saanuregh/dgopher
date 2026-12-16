package datagen

import (
	"math"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSuggest(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		col  Column
		want Kind
	}{
		{Column{Name: "id", Canonical: "BIGINT", AutoIncrement: true, Unique: true}, Default},
		{Column{Name: "id", Canonical: "BIGINT", Unique: true}, Sequence},
		{Column{Name: "code", Type: "varchar(8)", Canonical: "VARCHAR", Unique: true}, Words},
		{Column{Name: "code", Type: "text", Canonical: "VARCHAR", Unique: true}, UUID},
		{Column{Name: "customer_id", Canonical: "BIGINT", References: true}, Reference},
		{Column{Name: "status", Canonical: "VARCHAR", Enum: []string{"new", "done"}}, OneOf},
		{Column{Name: "email", Canonical: "VARCHAR"}, Email},
		{Column{Name: "firstName", Canonical: "VARCHAR"}, FirstName},
		{Column{Name: "surname", Canonical: "VARCHAR"}, LastName},
		{Column{Name: "contact_name", Canonical: "VARCHAR"}, FullName},
		{Column{Name: "phone_number", Canonical: "VARCHAR"}, Phone},
		{Column{Name: "website", Canonical: "VARCHAR"}, URL},
		{Column{Name: "notes", Type: "varchar(100)", Canonical: "VARCHAR"}, Sentence},
		{Column{Name: "description", Canonical: "VARCHAR"}, Paragraph},
		{Column{Name: "name", Canonical: "VARCHAR"}, Words},
		{Column{Name: "active", Canonical: "BOOLEAN"}, Boolean},
		{Column{Name: "price", Canonical: "DECIMAL(5,2)"}, Decimal},
		{Column{Name: "born_on", Canonical: "DATE"}, Date},
		{Column{Name: "created_at", Canonical: "TIMESTAMPTZ"}, Timestamp},
		{Column{Name: "doc", Canonical: "JSON"}, JSON},
		{Column{Name: "price", Type: "numeric", Canonical: "VARCHAR"}, Decimal},
		{Column{Name: "id", Type: "numeric(12,0)", Canonical: "DECIMAL(12,0)", Unique: true}, Sequence},
		{Column{Name: "span", Type: "interval", Canonical: "VARCHAR", Nullable: true}, Null},
		{Column{Name: "addr", Type: "inet", Canonical: "VARCHAR"}, Default},
		{Column{Name: "tags", Type: "text[]", Canonical: "VARCHAR", Nullable: true}, Null},
		{Column{Name: "title", Type: "Nullable(String)", Canonical: "VARCHAR"}, Words},
		{Column{Name: "title", Type: "FixedString(8)", Canonical: "VARCHAR"}, Words},
		{Column{Name: "region_id", Canonical: "BIGINT", PartOfForeignKey: true, References: true}, Default},
	} {
		if got := Suggest(c.col, now); got.Kind != c.want {
			t.Errorf("%s (%s): %s, want %s", c.col.Name, c.col.Canonical, got.Kind.Label(), c.want.Label())
		}
	}
	if g := Suggest(Column{Name: "price", Canonical: "DECIMAL(5,2)"}, now); g.To != "999" || g.Scale != 2 {
		t.Errorf("decimal(5,2): to %s, scale %d", g.To, g.Scale)
	}
	for typ, to := range map[string]string{"tinyint": "100", "Nullable(Int8)": "100", "UInt8": "100", "int8": "1000", "year": "2026"} {
		if g := Suggest(Column{Name: "level", Type: typ, Canonical: "BIGINT"}, now); g.To != to {
			t.Errorf("%s: to %s, want %s", typ, g.To, to)
		}
	}
	if g := Suggest(Column{Name: "born", Type: "Date", Canonical: "DATE"}, now); g.From != "1970-01-01" {
		t.Errorf("ClickHouse's Date: from %s", g.From)
	}
	if g := Suggest(Column{Name: "birthday", Canonical: "DATE"}, now); g.To != "2008-05-01" {
		t.Errorf("birthday: to %s", g.To)
	}
}

func TestValues(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(1, 2))
	values := func(g Generator, n int) []any {
		t.Helper()
		next, err := g.Prepare("ab")
		if err != nil {
			t.Fatalf("%s: %v", g.Kind.Label(), err)
		}
		out := []any{}
		for i := range n {
			out = append(out, next(r, i))
		}
		return out
	}
	for _, v := range values(Generator{Kind: Integer, From: "-5", To: "5"}, 200) {
		if n := v.(int64); n < -5 || n > 5 {
			t.Fatalf("integer %d out of range", n)
		}
	}
	for _, v := range values(Generator{Kind: Decimal, From: "1", To: "2", Scale: 3}, 50) {
		if s := v.(string); len(s) != 5 || s < "1.000" || s > "2.000" {
			t.Fatalf("decimal %q", s)
		}
	}
	if got := values(Generator{Kind: Sequence, From: "41"}, 3); got[0] != int64(41) || got[2] != int64(43) {
		t.Fatalf("sequence %v", got)
	}
	for _, v := range values(Generator{Kind: Date, From: "2024-02-01", To: "2024-02-03"}, 50) {
		if d := v.(time.Time); d.Before(time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC)) || d.After(time.Date(2024, 2, 3, 0, 0, 0, 0, time.UTC)) || d.Hour() != 0 {
			t.Fatalf("date %v", d)
		}
	}
	seen := map[string]bool{}
	for _, v := range values(Generator{Kind: Email, Unique: true, MaxLength: 24}, 300) {
		s := v.(string)
		if seen[s] || len(s) > 24 || !strings.HasSuffix(s, "@example.com") || !strings.Contains(s, ".ab") {
			t.Fatalf("unique e-mail %q", s)
		}
		seen[s] = true
	}
	for i, v := range values(Generator{Kind: Words, Unique: true, MaxLength: 11}, 20) {
		if s := v.(string); len([]rune(s)) > 11 || i == 19 && !strings.HasSuffix(s, "-ab20") {
			t.Fatalf("unique words cut to 11: %q", s)
		}
	}
	for _, v := range values(Generator{Kind: Date, From: "1700-01-01", To: "2200-12-31"}, 50) {
		if y := v.(time.Time).Year(); y < 1700 || y > 2200 {
			t.Fatalf("a date of five centuries: %d", y)
		}
	}
	nulls := 0
	for _, v := range values(Generator{Kind: City, NullPercent: 50}, 1000) {
		if v == nil {
			nulls++
		}
	}
	if nulls < 400 || nulls > 600 {
		t.Fatalf("%d NULLs of 1000 at 50%%", nulls)
	}
	u := values(Generator{Kind: UUID}, 1)[0].(string)
	if len(u) != 36 || u[14] != '4' || !strings.ContainsRune("89ab", rune(u[19])) {
		t.Fatalf("uuid %s", u)
	}
	if _, err := strconv.Atoi(values(Generator{Kind: Words}, 1)[0].(string)); err == nil {
		t.Fatal("words are a number")
	}
}

func TestPrepareRefuses(t *testing.T) {
	t.Parallel()
	for _, g := range []Generator{
		{Kind: Words, Unique: true, MaxLength: 9},
		{Kind: Email, Unique: true, MaxLength: 21},
		{Kind: Integer, From: "9", To: "1"},
		{Kind: Integer, From: "x"},
		{Kind: Integer, From: "-9223372036854775808", To: "9223372036854775807"},
		{Kind: Decimal, To: "inf"},
		{Kind: Date, From: "yesterday", To: "2024-01-01"},
		{Kind: Timestamp, From: "2024-02-01", To: "2024-01-01"},
		{Kind: OneOf},
		{Kind: Reference},
		{Kind: Default},
		{Kind: City, NullPercent: 101},
	} {
		if _, err := g.Prepare("x"); err == nil {
			t.Errorf("%s from %q to %q: accepted", g.Kind.Label(), g.From, g.To)
		}
	}
}

// SQL Server's types, as its catalog names them and CanonicalType reads
// them, get the generators of their values; a rowversion and a computed
// column, which the server writes, and a spatial type are left to the
// server.
func TestSuggestSQLServerTypes(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		col  Column
		want Kind
	}{
		{Column{Name: "level", Type: "tinyint", Canonical: "BIGINT"}, Integer},
		{Column{Name: "active", Type: "bit", Canonical: "BOOLEAN"}, Boolean},
		{Column{Name: "title", Type: "nvarchar(40)", Canonical: "VARCHAR"}, Words},
		{Column{Name: "body", Type: "nvarchar(max)", Canonical: "VARCHAR"}, Paragraph},
		{Column{Name: "price", Type: "money", Canonical: "DECIMAL(19,4)"}, Decimal},
		{Column{Name: "ref", Type: "uniqueidentifier", Canonical: "UUID"}, UUID},
		{Column{Name: "at", Type: "datetimeoffset(7)", Canonical: "TIMESTAMPTZ"}, Timestamp},
		{Column{Name: "at", Type: "smalldatetime", Canonical: "TIMESTAMP"}, Timestamp},
		{Column{Name: "version", Type: "timestamp", Canonical: "BLOB", Generated: true}, Default},
		{Column{Name: "twice", Type: "int", Canonical: "BIGINT", Generated: true}, Default},
		{Column{Name: "place", Type: "geography", Canonical: "VARCHAR", Nullable: true}, Null},
		{Column{Name: "node", Type: "hierarchyid", Canonical: "VARCHAR"}, Default},
		{Column{Name: "doc", Type: "xml", Canonical: "VARCHAR", Nullable: true}, Null},
	} {
		if got := Suggest(c.col, now); got.Kind != c.want {
			t.Errorf("%s (%s): %s, want %s", c.col.Type, c.col.Canonical, got.Kind.Label(), c.want.Label())
		}
	}
	if g := Suggest(Column{Name: "title", Type: "nvarchar(40)", Canonical: "VARCHAR"}, now); g.MaxLength != 40 {
		t.Errorf("nvarchar(40): max length %d", g.MaxLength)
	}
	if g := Suggest(Column{Name: "level", Type: "tinyint", Canonical: "BIGINT"}, now); g.To != "100" {
		t.Errorf("tinyint, which holds 0 to 255: to %s", g.To)
	}
}

// Oracle's types: a NUMBER of one digit, which holds a flag, gets numbers
// that fit; text of bytes, RAW(16), as SQL Server's varbinary(16), no
// more bytes than it holds.
func TestSuggestOracleTypes(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	if g := Suggest(Column{Name: "paid", Type: "NUMBER(1)", Canonical: "DECIMAL(1,0)"}, now); g.Kind != Decimal || g.To != "9" || g.Scale != 0 {
		t.Errorf("NUMBER(1): %+v", g)
	}
	for _, typ := range []string{"RAW(16)", "varbinary(16)", "binary(16)"} {
		if g := Suggest(Column{Name: "raw", Type: typ, Canonical: "BLOB"}, now); g.Kind != Words || g.MaxLength != 16 {
			t.Errorf("%s: %+v", typ, g)
		}
	}
	if g := Suggest(Column{Name: "title", Type: "VARCHAR2(40 CHAR)", Canonical: "VARCHAR"}, now); g.MaxLength != 40 {
		t.Errorf("VARCHAR2(40 CHAR): max length %d", g.MaxLength)
	}
}

func TestDatagenShortNonUniqueEmail(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(1, 2))
	for _, limit := range []int{1, 5, 11, 12} {
		next, err := (Generator{Kind: Email, MaxLength: limit}).Prepare("ab")
		if err != nil {
			t.Fatalf("MaxLength=%d: Prepare failed: %v", limit, err)
		}
		for i := range 20 {
			s := next(r, i).(string)
			if n := len([]rune(s)); n > limit {
				t.Fatalf("MaxLength=%d: got %q (%d runes), exceeds limit", limit, s, n)
			}
		}
	}
}

func TestFloatRangeOverflow(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(1, 2))
	cases := []struct {
		name     string
		from, to string
		min, max float64
		scale    int
	}{
		{"symmetric 1e308", "-1e308", "1e308", -1e308, 1e308, 2},
		{"full float64", "-1.7976931348623157e308", "1.7976931348623157e308", -math.MaxFloat64, math.MaxFloat64, 0},
		{"asymmetric high", "-1e292", "1.7976931348623157e308", -1e292, math.MaxFloat64, 0},
		{"asymmetric low", "-1.7976931348623157e308", "1e292", -math.MaxFloat64, 1e292, 0},
	}
	for _, tc := range cases {
		next, err := (Generator{Kind: Decimal, From: tc.from, To: tc.to, Scale: tc.scale}).Prepare("ab")
		if err != nil {
			t.Fatalf("%s: Prepare failed: %v", tc.name, err)
		}
		var sawNeg, sawPos bool
		for i := range 200 {
			s := next(r, i).(string)
			v, err := strconv.ParseFloat(s, 64)
			if err != nil || math.IsInf(v, 0) || math.IsNaN(v) {
				t.Fatalf("%s[%d]: non-finite decimal %q (err=%v)", tc.name, i, s, err)
			}
			if v < tc.min || v > tc.max {
				t.Fatalf("%s[%d]: %g outside [%g, %g]", tc.name, i, v, tc.min, tc.max)
			}
			if v < 0 {
				sawNeg = true
			} else if v > 0 {
				sawPos = true
			}
		}
		if tc.name == "symmetric 1e308" && (!sawNeg || !sawPos) {
			t.Errorf("%s: expected both negative and positive values (sawNeg=%v, sawPos=%v)", tc.name, sawNeg, sawPos)
		}
	}
}
