package db

import (
	"slices"
	"strings"
	"testing"
)

// Advice about a full scan that keeps few rows carries the CREATE INDEX
// that would let the scan read only those, written for its engine.
func TestIndexSuggestions(t *testing.T) {
	statements := func(e Engine, p *Plan) []string {
		var out []string
		for _, a := range Advise(e, p) {
			if a.SQL != "" {
				out = append(out, a.SQL)
			}
		}
		return out
	}
	parse := func(e Engine, cols []string, rows [][]any) *Plan {
		r, _ := SQL(e)
		p, ok := r.ParsePlan(cols, rows)
		if !ok {
			t.Fatalf("%s: no plan", e)
		}
		return p
	}
	postgres := `[{"Plan": {"Node Type": "Seq Scan", "Schema": "public", "Relation Name": "orders", "Plan Rows": 10,
  "Actual Rows": 10, "Actual Loops": 1, "Actual Total Time": 4.2,
  "Filter": "((orders.customer_id = 42) AND ((orders.status)::text = 'open'::text))", "Rows Removed by Filter": 9990}}]`
	yugabyte := `[{"Plan": {"Node Type": "Seq Scan", "Relation Name": "t", "Plan Rows": 20000, "Actual Rows": 20, "Actual Loops": 1,
  "Filter": "(t.g = 5)", "Rows Removed by Filter": 19980, "Storage Table Rows Scanned": 20000}}]`
	for _, c := range []struct {
		name string
		e    Engine
		p    *Plan
		want []string
	}{
		{"postgres", Postgres, parse(Postgres, nil, [][]any{{postgres}}),
			[]string{"CREATE INDEX orders_customer_id_status_idx ON public.orders (customer_id, status);"}},
		// A chunk's index belongs on its hypertable, which the plan does
		// not name.
		{"timescaledb chunk", TimescaleDB, parse(TimescaleDB, nil, [][]any{{strings.NewReplacer(`"public"`, `"_timescaledb_internal"`, `"orders"`, `"_hyper_2_5_chunk"`).Replace(postgres)}}), nil},
		{"timescaledb table", TimescaleDB, parse(TimescaleDB, nil, [][]any{{postgres}}),
			[]string{"CREATE INDEX orders_customer_id_status_idx ON public.orders (customer_id, status);"}},
		{"yugabyte", YugabyteDB, parse(YugabyteDB, nil, [][]any{{yugabyte}}), []string{"CREATE INDEX t_g_idx ON t (g);"}},
		// The scan's index and SQL Server's own are the same: offered once.
		{"sqlserver scan", SQLServer, showplan(t, "estimated-scan-1"), []string{"CREATE INDEX plan_rows_pad_idx ON dbo.plan_rows (pad);"}},
		{"sqlserver include", SQLServer, showplan(t, "estimated-lookup-1"),
			[]string{"CREATE INDEX plan_rows_g_idx ON dbo.plan_rows (g) INCLUDE (code, pad);"}},
		{"oracle", Oracle, parse(Oracle, oraclePlanCols, oraclePlanRows),
			[]string{`CREATE INDEX CAP_A_G_IDX ON DGOPHER."cap_a" ("g");`}},
		{"cockroachdb", CockroachDB, parse(CockroachDB, nil, planRows(cockroachExplainedScan)),
			[]string{"CREATE INDEX ON shop.public.it_plan (g) STORING (id);"}},
	} {
		if len(Advise(c.e, c.p)) == 0 {
			t.Errorf("%s: no advice", c.name)
		}
		if got := statements(c.e, c.p); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// The columns of a table a PostgreSQL condition compares, each once, read
// through casts and table names, never a cast's type, a word of a string,
// or another table's column.
func TestIndexColumns(t *testing.T) {
	for cond, want := range map[string][]string{
		"((t.note)::text ~~ '%this is it%'::text)":                     {"note"},
		"((t.kind)::text = 'a = b'::text)":                             {"kind"},
		"((t.kind)::text = 'it''s = x'::text)":                         {"kind"},
		"(a.y = t.x)":                                                  nil,
		"((t.x = a.y) AND (t.z > 1))":                                  {"x", "z"},
		"(t.g = 5)":                                                    {"g"},
		"((t.customer_id = 42) AND ((t.status)::text = 'open'::text))": {"customer_id", "status"},
		"((a > 1) OR (a < 0))":                                         {"a"},
		"((name)::text ~~ 'x%'::text)":                                 {"name"},
		"(lower(email) = 'a@b'::text)":                                 nil,
		"((kind IS NULL) AND (n <> 3))":                                {"kind", "n"},
		"(created_at >= '2026-01-01'::date)":                           {"created_at"},
	} {
		if got := indexColumns(cond, "t"); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", cond, got, want)
		}
	}
}

// An index's name is its table's and columns', in the case the engine
// folds names to, so it needs no quotes, cut to a length every engine
// takes.
func TestCreateIndex(t *testing.T) {
	pg := DialectOf(Postgres)
	if got := createIndex(pg, "", "t", nil, nil); got != "" {
		t.Errorf("no columns: %q", got)
	}
	if got := createIndex(pg, "Sales", "Order Lines", []string{"Kind"}, nil); got != `CREATE INDEX order_lines_kind_idx ON "Sales"."Order Lines" ("Kind");` {
		t.Errorf("quoted: %q", got)
	}
	long := createIndex(pg, "", "t", []string{"a_very_long_column_name_one", "a_very_long_column_name_two", "three"}, nil)
	if want := "CREATE INDEX t_a_very_long_column_name_one_a_very_long_column_name_two_t_idx ON t (a_very_long_column_name_one, a_very_long_column_name_two, three);"; long != want {
		t.Errorf("long: %q", long)
	}
	if got := createIndex(DialectOf(Oracle), "APP", "ORDERS", []string{"STATUS"}, nil); got != "CREATE INDEX ORDERS_STATUS_IDX ON APP.ORDERS (STATUS);" {
		t.Errorf("upper: %q", got)
	}
	if got := createIndex(DialectOf(SQLServer), "dbo", "user", []string{"key"}, []string{"plan"}); got != "CREATE INDEX user_key_idx ON dbo.[user] ([key]) INCLUDE ([plan]);" {
		t.Errorf("keywords: %q", got)
	}
}
