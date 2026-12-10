package connection

// Characterization pins: what this package's engine-dependent rules
// give today, for each engine and for an ID no build knows. Each test
// reaches its rule through one local closure; when the rule moves into a
// per-engine method, re-point that closure and leave the pinned values
// alone. A value printed as "unpinned" is one the table lacks.

import (
	"fmt"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/testutil/pins"
)

var pinEngines = pins.Engines[db.Engine]()

// Only PostgreSQL's databases each need a connection, which a tab
// switches between.
func TestPinSwitchesDatabase(t *testing.T) {
	pins.Values(t, "switches database", map[string]string{
		"postgres 1 databases":   "false",
		"postgres 2 databases":   "true",
		"mysql 1 databases":      "false",
		"mysql 2 databases":      "false",
		"clickhouse 1 databases": "false",
		"clickhouse 2 databases": "false",
		"sqlite 1 databases":     "false",
		"sqlite 2 databases":     "false",
		"duckdb 1 databases":     "false",
		"duckdb 2 databases":     "false",
		"redis 1 databases":      "false",
		"redis 2 databases":      "false",
		"unknown 1 databases":    "false",
		"unknown 2 databases":    "false",
	}, func(add func(key, got string)) {
		for _, e := range pinEngines {
			for _, n := range []int{1, 2} {
				cn := &Conn{Config: db.Config{Engine: e}, Databases: make([]string, n)}
				add(fmt.Sprintf("%s %d databases", e, n), fmt.Sprint(cn.SwitchesDatabase()))
			}
		}
	})
}
