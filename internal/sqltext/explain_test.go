package sqltext

import "testing"

// EXPLAIN ANALYZE runs the statement it explains, so it keeps that
// statement's class and danger; a danger is never dropped for a Read.
func TestExplainAnalyzeKeepsDanger(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		sql   string
		d     Dialect
		class Class
	}{
		{"EXPLAIN ANALYZE DELETE FROM t", Postgres, Write},
		{"EXPLAIN (ANALYZE) UPDATE t SET a = 1", Postgres, Write},
		{"EXPLAIN ANALYZE DELETE FROM t", MySQL, Write},
	} {
		a := Classify(c.sql, c.d)
		if a.Class != c.class || !a.Dangerous {
			t.Errorf("Classify(%q) = %+v, want class %v and dangerous", c.sql, a, c.class)
		}
	}
	if a := Classify("EXPLAIN ANALYZE SELECT 1", Postgres); a.Class != Read || a.Dangerous || a.Verb != "EXPLAIN" {
		t.Errorf("Classify(EXPLAIN ANALYZE SELECT 1) = %+v, want a safe EXPLAIN read", a)
	}
}
