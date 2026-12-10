package dashboard

// Characterization pins: what this package's engine-dependent rules
// give today, for each engine and for an ID no build knows. Each test
// reaches its rule through one local closure; when the rule moves into a
// per-engine method, re-point that closure and leave the pinned values
// alone. A value printed as "unpinned" is one the table lacks.

import (
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/testutil/pins"
)

var pinEngines = pins.Engines[db.Engine]()

// The read-only transaction a panel's statement runs in, where the engine
// has one.
func TestPinReadOnlyBegin(t *testing.T) {
	begin := func(r db.SQLRules) string { return r.ReadOnlyBeginSQL() }
	pins.Values(t, "read only begin", map[string]string{
		"postgres":   "START TRANSACTION READ ONLY",
		"mysql":      "START TRANSACTION READ ONLY",
		"clickhouse": "",
		"sqlite":     "",
		"duckdb":     "",
	}, func(add func(key, got string)) {
		for _, e := range pinEngines {
			// Redis and an unknown engine open no session, which run needs.
			if r, ok := db.SQL(e); ok {
				add(string(e), begin(r))
			}
		}
	})
}
