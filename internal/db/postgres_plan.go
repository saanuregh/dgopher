package db

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"dgopher/internal/lists"
)

func (postgresEngine) Explain(statement string, analyze bool) (ExplainRun, bool) {
	return postgresExplain(statement, analyze)
}

func postgresExplain(statement string, analyze bool) (ExplainRun, bool) {
	if analyze {
		return explainWithPrefix("EXPLAIN (ANALYZE, BUFFERS, VERBOSE, FORMAT JSON) ", statement), true
	}
	return explainWithPrefix("EXPLAIN (VERBOSE, FORMAT JSON) ", statement), true
}

func (postgresEngine) parsePlan(_ []string, rows [][]any) (*Plan, bool) {
	return parsePostgresPlan(planText(rows))
}

func (postgresEngine) advisePlanStep(n *PlanNode, add func(n *PlanNode, format string, args ...any) *Advice) {
	postgresAdvisePlanStep(postgresDialect{}, n, add)
}

// postgresAdvisePlanStep is advisePlanStep for PostgreSQL and its
// flavors, whose own dialect d writes the index it suggests.
func postgresAdvisePlanStep(d Dialect, n *PlanNode, add func(n *PlanNode, format string, args ...any) *Advice) {
	switch {
	case strings.HasPrefix(n.Op, "Seq Scan"):
		// Only a plan that ran tells how few rows the filter keeps.
		removed, _ := strconv.ParseFloat(n.Prop("Rows Removed by Filter"), 64)
		if filter := n.Prop("Filter"); filter != "" && removed >= adviseRows && removed > 10*rowsOf(n) {
			add(n, "Seq Scan reads every row of %s to keep the few of %s: an index on (%s) may let it read only those.", n.Target, filter, columnsIn(filter, n.Prop("Alias"))).
				suggestIndex(d, n.Prop("Schema"), n.Prop("Relation Name"), indexColumns(filter, n.Prop("Alias")), nil)
		}
	case n.Op == "Sort" && n.Prop("Sort Space Type") == "Disk":
		add(n, "The sort spills to disk (%s kB): more work_mem, or an index in the sort's order, avoids it.", n.Prop("Sort Space Used"))
	case n.Op == "Hash":
		if batches, _ := strconv.Atoi(n.Prop("Hash Batches")); batches > 1 {
			add(n, "The hash is built in %d batches on disk: more work_mem would keep it in memory.", batches)
		}
	case strings.HasPrefix(n.Op, "Nested Loop") && len(n.Children) == 2:
		inner := n.Children[1]
		if strings.HasPrefix(inner.Op, "Seq Scan") && inner.Loops >= adviseRows {
			add(inner, "The nested loop reads all of %s %s times: an index on its join columns may let each loop find its rows.", inner.Target, count(inner.Loops))
		}
	}
}

func (postgresEngine) scanCheck(statement string) (ExplainRun, bool) {
	return postgresExplain(statement, false)
}

func (postgresEngine) scansOf(names [][]string, rows [][][]any) []Scan {
	return planScans(Postgres, names, rows, postgresScan)
}

// postgresScan takes a Seq Scan, whose Plan Rows are those its filter
// keeps: the rows it reads are the table's, which the catalog tells.
func postgresScan(n *PlanNode) (Scan, bool) {
	if n.Op != "Seq Scan" {
		return Scan{}, false
	}
	return Scan{Schema: n.Prop("Schema"), Table: n.Prop("Relation Name"), Step: n.Op, Rows: -1}, true
}

// tableRowsSQL reads pg_class's reltuples, the rows the last VACUUM or
// ANALYZE counted; -1 for a table never counted.
func (postgresEngine) tableRowsSQL(scans []Scan) (string, []any) {
	tables := unknownRowScans(scans)
	if len(tables) == 0 {
		return "", nil
	}
	return "SELECT n.nspname, c.relname, c.reltuples FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE (n.nspname, c.relname) IN (" +
		postgresTablePairs(len(tables)) + ")", flatPairs(tables)
}

// indexParentsSQL finds the partitioned table at the top of each
// partition's, as rows of (schema, table, its schema, its table); a table
// that is no partition is left out. A table without its schema, as a plan
// without VERBOSE names it, is found on the search path.
func (postgresEngine) indexParentsSQL(tables [][2]string) (string, []any) {
	return postgresIndexParentsSQL(tables, "")
}

// postgresIndexParentsSQL is indexParentsSQL, the tables matching also
// taken as parts, as TimescaleDB's chunks of their hypertable, which are
// no partitions.
func postgresIndexParentsSQL(tables [][2]string, also string) (string, []any) {
	if len(tables) == 0 {
		return "", nil
	}
	part := "c.relispartition"
	if also != "" {
		part = "(" + part + " OR " + also + ")"
	}
	return `WITH RECURSIVE asked(schema, tab) AS (VALUES ` + postgresTablePairs(len(tables)) + `),
up(schema, tab, parent) AS (
  SELECT a.schema, a.tab, i.inhparent
  FROM asked a
  JOIN pg_class c ON c.oid = to_regclass(CASE WHEN a.schema = '' THEN quote_ident(a.tab) ELSE quote_ident(a.schema) || '.' || quote_ident(a.tab) END)
  JOIN pg_inherits i ON i.inhrelid = c.oid
  WHERE ` + part + `
  UNION ALL
  SELECT up.schema, up.tab, i.inhparent
  FROM up JOIN pg_class c ON c.oid = up.parent JOIN pg_inherits i ON i.inhrelid = c.oid
  WHERE c.relispartition
)
SELECT up.schema::text, up.tab::text, n.nspname::text, c.relname::text
FROM up JOIN pg_class c ON c.oid = up.parent JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE NOT c.relispartition`, flatPairs(tables)
}

// postgresTablePairs are the placeholders of n (schema, table) pairs, as
// flatPairs gives their values.
func postgresTablePairs(n int) string {
	d := postgresDialect{}
	pairs := make([]string, n)
	for i := range pairs {
		pairs[i] = "(" + d.Placeholder(2*i+1) + ", " + d.Placeholder(2*i+2) + ")"
	}
	return strings.Join(pairs, ", ")
}

// flatPairs are the values of (schema, table) pairs, one after another.
func flatPairs(tables [][2]string) []any {
	var args []any
	for _, t := range tables {
		args = append(args, t[0], t[1])
	}
	return args
}

func (postgresEngine) PreviewNewName(col string) string { return quoteDouble(col + " → new") }

func parsePostgresPlan(text string) (*Plan, bool) {
	var doc []map[string]any
	if err := json.Unmarshal([]byte(text), &doc); err != nil || len(doc) == 0 {
		return nil, false
	}
	root, ok := doc[0]["Plan"].(map[string]any)
	if !ok {
		return nil, false
	}
	p := &Plan{}
	var build func(m map[string]any) *PlanNode
	build = func(m map[string]any) *PlanNode {
		n := newNode()
		n.Op = str(m, "Node Type")
		// An extension's custom scan, named by the extension's step, as
		// TimescaleDB's ChunkAppend or Citus's.
		if provider := str(m, "Custom Plan Provider"); n.Op == "Custom Scan" && provider != "" {
			n.Op += " (" + provider + ")"
		}
		if j := str(m, "Join Type"); j != "" && j != "Inner" {
			n.Op += " (" + j + ")"
		}
		n.Target = str(m, "Relation Name")
		if idx := str(m, "Index Name"); idx != "" {
			n.Target = strings.TrimSpace(n.Target + " using " + idx)
		}
		for _, key := range []string{"Index Cond", "Hash Cond", "Merge Cond", "Join Filter", "Filter", "Recheck Cond"} {
			if v := str(m, key); v != "" {
				n.Detail = key + ": " + v
				break
			}
		}
		if n.Detail == "" {
			for _, key := range []string{"Sort Key", "Group Key"} {
				if keys, ok := m[key].([]any); ok {
					parts := lists.Map(keys, func(k any) string { return fmt.Sprint(k) })
					n.Detail = key + ": " + strings.Join(parts, ", ")
					break
				}
			}
		}
		n.Cost, n.Rows = jsonNumber(m["Total Cost"]), jsonNumber(m["Plan Rows"])
		if loops := jsonNumber(m["Actual Loops"]); loops >= 0 {
			p.Analyzed = true
			n.Loops = loops
			// Times and rows are those of one loop.
			n.Time = jsonNumber(m["Actual Total Time"]) * loops
			n.ActualRows = jsonNumber(m["Actual Rows"]) * loops
		}
		n.Props = props(m, "Plans")
		n.Children = childNodes(m, "Plans", build)
		return n
	}
	p.Root = build(root)
	return p, true
}
