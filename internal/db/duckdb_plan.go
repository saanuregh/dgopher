package db

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
)

// parseDuckDBPlan reads EXPLAIN (FORMAT JSON), a list of operators, or
// EXPLAIN (ANALYZE, FORMAT JSON), the query's profile around them. DuckDB
// 2.0's profile holds them under "operator", wrapped in its own result
// collector and execute steps, and names their time "timing" and their
// rows "intermediate_rows" (DuckDB 1.x: operator_timing and
// operator_cardinality).
func parseDuckDBPlan(text string) (*Plan, bool) {
	text = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "physical_plan"))
	text = strings.TrimSpace(strings.TrimPrefix(text, "analyzed_plan"))
	var doc any
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		return nil, false
	}
	p := &Plan{}
	var build func(m map[string]any) *PlanNode
	build = func(m map[string]any) *PlanNode {
		n := newNode()
		n.Op = str(m, "name")
		if n.Op == "" {
			n.Op = str(m, "operator_name")
		}
		if n.Op == "" {
			n.Op = str(m, "operator_type")
		}
		if extra, ok := m["extra_info"].(map[string]any); ok {
			n.Target = str(extra, "Table")
			for _, key := range []string{"Filters", "Conditions", "Groups", "Aggregates", "Projections"} {
				if v := extra[key]; v != nil {
					n.Detail = key + ": " + strings.Join(strings.Fields(fmt.Sprint(v)), " ")
					break
				}
			}
			n.Rows = jsonNumber(strings.TrimPrefix(str(extra, "Estimated Cardinality"), "~"))
		}
		timing, rows := m["operator_timing"], m["operator_cardinality"]
		if timing == nil {
			timing, rows = m["timing"], m["intermediate_rows"]
		}
		if t := jsonNumber(timing); t >= 0 {
			p.Analyzed = true
			n.Time = t * 1000
			n.ActualRows = jsonNumber(rows)
		}
		n.Props = props(m, "children")
		n.Children = childNodes(m, "children", build)
		return n
	}
	switch doc := doc.(type) {
	case []any:
		if len(doc) == 0 {
			return nil, false
		}
		m, ok := doc[0].(map[string]any)
		if !ok {
			return nil, false
		}
		p.Root = build(m)
	case map[string]any:
		if ops, ok := doc["operator"].([]any); ok {
			doc = duckdbProfile(doc, ops)
		}
		p.Root = build(doc)
		if p.Root.Op == "" {
			p.Root.Op = "QUERY"
		}
		if latency := jsonNumber(doc["latency"]); latency >= 0 {
			p.Analyzed, p.Root.Time = true, latency*1000
		}
	default:
		return nil, false
	}
	// DuckDB times each operator alone: a step's time is its own and its
	// steps'. The query's latency, at the root, holds them all already.
	if p.Analyzed {
		var inclusive func(n *PlanNode) float64
		inclusive = func(n *PlanNode) float64 {
			sum := 0.0
			if n != p.Root {
				sum = max(n.Time, 0)
			}
			for _, c := range n.Children {
				sum += inclusive(c)
			}
			if n == p.Root {
				n.Time = max(n.Time, sum)
			} else {
				n.Time = sum
			}
			return n.Time
		}
		inclusive(p.Root)
	}
	return p, true
}

// duckdbProfile lays DuckDB 2.0's profile out as 1.x's: the query's own
// fields, its time as latency, and its operators as children, below the
// result collector and execute steps that wrap them. The operators keep
// their 2.0 field names, which build reads.
func duckdbProfile(doc map[string]any, ops []any) map[string]any {
	out := map[string]any{}
	if q, ok := doc["query"].(map[string]any); ok {
		maps.Copy(out, q)
		out["latency"] = q["total_time"]
		delete(out, "total_time")
	}
	for len(ops) == 1 {
		m, ok := ops[0].(map[string]any)
		if !ok {
			break
		}
		if op := str(m, "name"); op != "RESULT_COLLECTOR" && op != "EXECUTE" {
			break
		}
		ops, _ = m["children"].([]any)
	}
	out["children"] = ops
	return out
}
