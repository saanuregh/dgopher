package modelview

// Characterization pins: what this package's engine-dependent rules
// give today, for each engine and for an ID no build knows. Each test
// reaches its rule through one local closure; when the rule moves into a
// per-engine method, re-point that closure and leave the pinned values
// alone. A value printed as "unpinned" is one the table lacks.

import (
	"fmt"
	"testing"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil/pins"
)

var pinEngines = pins.Engines[db.Engine]()

// The schema a connection's tables are in unless named: the connection's
// database where the engine has no default schema.
func TestPinDefaultSchema(t *testing.T) {
	schemaOf := func(e db.Engine, cn *connection.Conn) string { return defaultSchema(e, cn) }
	pins.Values(t, "default schema", map[string]string{
		"postgres no connection":         "public",
		"postgres connection":            "public",
		"postgres connection's schema":   "mine",
		"mysql no connection":            "",
		"mysql connection":               "shop",
		"mysql connection's schema":      "mine",
		"clickhouse no connection":       "default",
		"clickhouse connection":          "default",
		"clickhouse connection's schema": "mine",
		"sqlite no connection":           "main",
		"sqlite connection":              "main",
		"sqlite connection's schema":     "mine",
		"duckdb no connection":           "main",
		"duckdb connection":              "main",
		"duckdb connection's schema":     "mine",
		"redis no connection":            "",
		"redis connection":               "shop",
		"redis connection's schema":      "mine",
		"unknown no connection":          "",
		"unknown connection":             "shop",
		"unknown connection's schema":    "mine",
	}, func(add func(key, got string)) {
		for _, e := range pinEngines {
			add(string(e)+" no connection", schemaOf(e, nil))
			cn := &connection.Conn{Config: db.Config{Engine: e, Database: "shop"}}
			add(string(e)+" connection", schemaOf(e, cn))
			cn.DefaultSchema = "mine"
			add(string(e)+" connection's schema", fmt.Sprint(schemaOf(e, cn)))
		}
	})
}
