package sqltext

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// A WHERE always true is as none: the statement changes every row.
func TestAlwaysTrueWhere(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		sql       string
		dangerous bool
	}{
		{"delete from t where true", true},
		{"DELETE FROM t WHERE 1=1;", true},
		{"update t set a = 1 where (1 = 1)", true},
		{"update t set a = 1 where id = id", true},
		{"update t set a = 1 where t.id = t.id returning *", true},
		{"delete from t where 1", true},
		{"delete from t where not false", true},
		{"delete from t where 'a' <> 'b'", true},
		{"delete from t where 2 > 1", true},
		{"delete from t where id = 5 or 1 = 1", true},
		{"delete from t where id = 5", false},
		{"delete from t where id = 5 and 1 = 1", false},
		{"delete from t where a = b", false},
		{"delete from t where 1 = 2", false},
		{"delete from t where id in (select id from u where 1 = 1)", false},
		{"update t set a = 1 where (id = 1) or (id = 2)", false},
		{"delete from t where 1 = 1 and 2 = 2", true},
		{"delete from t where (1 = 1 and true) or id = 4", true},
		{"delete from t where id = 4 and (1 = 1 or id = 5)", false},
		{"delete from t where 1 between 0 and 2", true},
		{"delete from t where 1 between 2 and 3", false},
		{"delete from t where 1 not between 2 and 3", true},
		{"delete from t where 3 between symmetric 4 and 2", true},
		{"delete from t where id between 0 and 2", false},
		{"delete from t where 1 = 1 and 1 between 0 and 2", true},
		{"delete from t where id = 4 and 1 between 0 and 2", false},
		{"delete from t where 1 in (1)", true},
		{"delete from t where null in (null)", false},
		{"delete from t where 1 in (2, 1)", true},
		{"delete from t where id in (id)", true},
		{"delete from t where 'a' in ('a')", true},
		{"delete from t where 1 in (2)", false},
		{"delete from t where 1 not in (2)", true},
		{"delete from t where 1 not in (1)", false},
		{"delete from t where id in (1)", false},
		{"delete from t where id in (select id from u)", false},
		{"delete from t where null is null", true},
		{"delete from t where 1 is not null", true},
		{"delete from t where id is null", false},
		{"delete from t where null is not null", false},
		{"update t set a = 1 where t.id = id", true},
		{"update t set a = 1 where id = t.id", true},
		{"update t set a = 1 where s.t.id = id", true},
		{"update t set a = 1 where t.id = u.id", false},
		{"update t set a = 1 where t.id = t.a", false},
		{"delete from t where 1 = 1 && 2 = 2", true},
		{"delete from t where id = 4 && 1 = 1", false},
		{"delete from t where id between 1 and 1 = 1", false},
		{"delete from t where TRUE::bool", true},
		{"delete from t where 1::int", true},
		{"delete from t where 1::int = 1::int", true},
		{"delete from t where CAST(1 AS bool)", true},
		{"delete from t where 't'::boolean", true},
		{"delete from t where NOT FALSE::bool", true},
		{"delete from t where 'Yes'::bool", true},
		{"delete from t where not 'off'::boolean", true},
		{"delete from t where cast(id as int) = cast(id as int)", true},
		{"delete from t where 1::numeric(10,2) = 1", true},
		{"delete from t where TRUE::pg_catalog.bool", true},
		{"delete from t where 'f'::bool", false},
		{"delete from t where 't'::text", false},
		{"delete from t where id::int = 5", false},
		{"delete from t where 1::int = 2", false},
		{"delete from t where d::date = '2024-01-01'::date", false},
		{"DELETE FROM jobs WHERE output = output", true},
		{"DELETE FROM jobs WHERE offset = offset", true},
		{"UPDATE t SET output = 1 WHERE offset = 0 OR 1 = 1", true},
		{"UPDATE t SET limit = 1 WHERE 1 = 1 LIMIT 5", true},
		{"UPDATE t SET order = 1 WHERE 1 = 1 ORDER BY id", true},
		{"UPDATE t SET returning = 1 WHERE 1 = 1 RETURNING *", true},
		{"UPDATE t SET offset = 1 WHERE output = 2", false},
	} {
		a := Classify(c.sql, Postgres)
		if a.Dangerous != c.dangerous {
			t.Errorf("%s: dangerous %v (%s)", c.sql, a.Dangerous, a.Reason)
		}
	}
}

func TestAlwaysTrueAdversarial(t *testing.T) {
	t.Parallel()
	deepParens := func(n int, inner string) string {
		return "DELETE FROM t WHERE " + strings.Repeat("(", n) + inner + strings.Repeat(")", n)
	}
	deepCasts := func(n int, inner string) string {
		return strings.Repeat("CAST(", n) + inner + strings.Repeat(" AS int)", n)
	}
	deepOr := func(n int) string {
		var b strings.Builder
		b.WriteString("DELETE FROM t WHERE ")
		for range n {
			b.WriteString("(id = 1 OR ")
		}
		b.WriteString("id = 2")
		b.WriteString(strings.Repeat(")", n))
		return b.String()
	}
	inCasts := func(items, depth int) string {
		item := deepCasts(depth, "x")
		var b strings.Builder
		b.WriteString("DELETE FROM t WHERE id IN (")
		for i := range items {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(item)
		}
		b.WriteString(")")
		return b.String()
	}
	var plainIn strings.Builder
	plainIn.WriteString("DELETE FROM t WHERE id IN (")
	for i := range 1000 {
		if i > 0 {
			plainIn.WriteString(", ")
		}
		fmt.Fprintf(&plainIn, "%d", i)
	}
	plainIn.WriteString(")")

	for _, c := range []struct {
		name      string
		sql       string
		dangerous bool
	}{
		{"deep parens tautology", deepParens(10000, "1 = 1"), true},
		{"deep parens safe", deepParens(10000, "id = 5"), false},
		{"deep nested OR fails closed", deepOr(100), true},
		{"deep nested OR then AND fails closed", deepOr(100) + " AND id = 0", true},
		{"deep CAST fails closed", "DELETE FROM t WHERE " + deepCasts(200, "id") + " = 5", true},
		{"very deep CAST fails closed", "DELETE FROM t WHERE " + deepCasts(2000, "id") + " = 5", true},
		{"large IN with nested CAST work budget fails closed", inCasts(100, 40), true},
		{"large IN with deep CAST depth fails closed", inCasts(50, 70), true},
		{"large IN with plain literals stays safe", plainIn.String(), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			start := time.Now()
			a := Classify(c.sql, Postgres)
			if took := time.Since(start); took > 500*time.Millisecond {
				t.Errorf("%s took %v", c.name, took)
			}
			if a.Class != Write || a.Dangerous != c.dangerous {
				t.Errorf("%s: got %+v, want Write dangerous=%v", c.name, a, c.dangerous)
			}
		})
	}
}
