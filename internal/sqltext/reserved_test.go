package sqltext

import "testing"

// A name spelled as a reserved word of its dialect needs quotes; one
// reserved elsewhere, or only a keyword, does not.
func TestNeedsQuoteReserved(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		d    Dialect
		want bool
	}{
		{"user", Postgres, true}, {"order", Postgres, true}, {"name", Postgres, false}, {"date", Postgres, false},
		{"key", MySQL, true}, {"order", MySQL, true}, {"status", MySQL, false},
		{"key", SQLite, true}, {"plan", SQLite, true}, {"status", SQLite, false},
		{"key", TSQL, true}, {"user", TSQL, true}, {"status", TSQL, false},
		{"key", Postgres, false}, {"order", ClickHouse, false},
	} {
		if got := NeedsQuoteIn(c.name, c.d); got != c.want {
			t.Errorf("NeedsQuoteIn(%q, %d) = %v, want %v", c.name, c.d, got, c.want)
		}
	}
}
