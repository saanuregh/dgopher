package designer

import (
	"fmt"
	"strings"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/pins"
	"dgopher/internal/ui/host/hosttest"
)

var pinEngines = []db.Engine{db.Postgres, db.MySQL, db.ClickHouse, db.SQLite, db.DuckDB, db.Redis, db.MongoDB, "unknown"}

var sqlDialectEngines = []db.Engine{db.Postgres, db.MySQL, db.ClickHouse, db.SQLite, db.DuckDB}

// The key column a new table starts with.
func TestPinFirstColumn(t *testing.T) {
	t.Parallel()
	first := func(e db.Engine) db.ColumnDesign { return FirstColumn(e) }
	pins.Values(t, "first column", map[string]string{
		"postgres":   "{Was: Name:id Type:bigint Nullable:false Default: PrimaryKey:true AutoIncrement:true Comment: Extra: Generated:false}",
		"mysql":      "{Was: Name:id Type:bigint Nullable:false Default: PrimaryKey:true AutoIncrement:true Comment: Extra: Generated:false}",
		"clickhouse": "{Was: Name:id Type:UInt64 Nullable:false Default: PrimaryKey:true AutoIncrement:false Comment: Extra: Generated:false}",
		"sqlite":     "{Was: Name:id Type:INTEGER Nullable:false Default: PrimaryKey:true AutoIncrement:false Comment: Extra: Generated:false}",
		"duckdb":     "{Was: Name:id Type:BIGINT Nullable:false Default: PrimaryKey:true AutoIncrement:false Comment: Extra: Generated:false}",
		"redis":      "{Was: Name:id Type: Nullable:false Default: PrimaryKey:true AutoIncrement:false Comment: Extra: Generated:false}",
		"mongodb":    "{Was: Name:id Type: Nullable:false Default: PrimaryKey:true AutoIncrement:false Comment: Extra: Generated:false}",
		"unknown":    "{Was: Name:id Type: Nullable:false Default: PrimaryKey:true AutoIncrement:false Comment: Extra: Generated:false}",
	}, func(add func(key, got string)) {
		for _, e := range pinEngines {
			add(string(e), fmt.Sprintf("%+v", first(e)))
		}
	})
}

// What the table form shows, and what it cannot change, by engine.
func TestPinTableForm(t *testing.T) {
	t.Parallel()
	labels := []string{"Columns", "Indexes", "Foreign Keys", "Checks", "Auto", "Comment", "Name", "Type"}
	pins.Values(t, "table form", map[string]string{
		"postgres fixed":   "",
		"mysql fixed":      "",
		"clickhouse fixed": "A ClickHouse table's sorting key is fixed when it is made.",
		"sqlite fixed":     "",
		"duckdb fixed":     "DuckDB cannot change the keys or checks of a table it made.",
		"redis fixed":      "",
		"mongodb fixed":    "",
		"unknown fixed":    "",
		"postgres shows":   "Columns=true Indexes=true Foreign Keys=true Checks=true Auto=true Comment=true Name=true Type=true",
		"mysql shows":      "Columns=true Indexes=true Foreign Keys=true Checks=true Auto=true Comment=true Name=true Type=true",
		"clickhouse shows": "Columns=false Indexes=false Foreign Keys=false Checks=false Auto=false Comment=true Name=true Type=true",
		"sqlite shows":     "Columns=true Indexes=true Foreign Keys=true Checks=true Auto=true Comment=false Name=true Type=true",
		"duckdb shows":     "Columns=true Indexes=true Foreign Keys=true Checks=true Auto=false Comment=true Name=true Type=true",
	}, func(add func(key, got string)) {
		for _, e := range pinEngines {
			made := &Designer{engine: e, was: &db.TableDesign{}}
			add(string(e)+" fixed", made.fixed())
		}
		// Redis and an unknown engine have no dialect to write a table in:
		// no table form opens on them.
		for _, e := range sqlDialectEngines {
			a := hosttest.NewFakeHost(t)
			start := db.TableDesign{Schema: "s", Name: "t", Columns: []db.ColumnDesign{FirstColumn(e)}}
			f := NewModelTableForm(a, e, start, func() []string { return nil }, func(string) []string { return nil }, func(db.TableDesign) error { return nil })
			tt := testutil.NewTester(t, f.View, 1200, 700)
			tt.Frame()
			var shown []string
			for _, l := range labels {
				shown = append(shown, fmt.Sprintf("%s=%v", l, tt.HasText(l)))
			}
			add(string(e)+" shows", strings.Join(shown, " "))
		}
	})
}
