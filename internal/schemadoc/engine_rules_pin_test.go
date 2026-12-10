package schemadoc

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

// A script with functions starts as pg_dump's does on PostgreSQL.
func TestPinScriptPreamble(t *testing.T) {
	pins.Values(t, "script preamble", map[string]string{
		"postgres with a function":   "SET check_function_bodies = false;\n\nCREATE FUNCTION f() RETURNS int AS 'SELECT 1';\n\nCREATE TABLE t (a int);\n",
		"postgres tables only":       "CREATE TABLE t (a int);\n",
		"mysql with a function":      "CREATE FUNCTION f() RETURNS int AS 'SELECT 1';\n\nCREATE TABLE t (a int);\n",
		"mysql tables only":          "CREATE TABLE t (a int);\n",
		"clickhouse with a function": "CREATE FUNCTION f() RETURNS int AS 'SELECT 1';\n\nCREATE TABLE t (a int);\n",
		"clickhouse tables only":     "CREATE TABLE t (a int);\n",
		"sqlite with a function":     "CREATE FUNCTION f() RETURNS int AS 'SELECT 1';\n\nCREATE TABLE t (a int);\n",
		"sqlite tables only":         "CREATE TABLE t (a int);\n",
		"duckdb with a function":     "CREATE FUNCTION f() RETURNS int AS 'SELECT 1';\n\nCREATE TABLE t (a int);\n",
		"duckdb tables only":         "CREATE TABLE t (a int);\n",
		"redis with a function":      "CREATE FUNCTION f() RETURNS int AS 'SELECT 1';\n\nCREATE TABLE t (a int);\n",
		"redis tables only":          "CREATE TABLE t (a int);\n",
		"unknown with a function":    "CREATE FUNCTION f() RETURNS int AS 'SELECT 1';\n\nCREATE TABLE t (a int);\n",
		"unknown tables only":        "CREATE TABLE t (a int);\n",
	}, func(add func(key, got string)) {
		for _, e := range pinEngines {
			s := &Schema{Engine: e,
				Tables: []Table{{Object: db.Object{Name: "t", Kind: db.KindTable}, Definition: "CREATE TABLE t (a int)"}},
				Items:  []Item{{Item: db.Item{Kind: db.ItemFunction, Name: "f"}, Definition: "CREATE FUNCTION f() RETURNS int AS 'SELECT 1'"}}}
			add(string(e)+" with a function", Script(s))
			s.Items = nil
			add(string(e)+" tables only", Script(s))
		}
	})
}
