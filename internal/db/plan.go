package db

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Plan is how a server runs a query, as its EXPLAIN tells.
type Plan struct {
	Root *PlanNode
	// Analyzed is set when the query ran and the steps carry what it
	// took, as with EXPLAIN ANALYZE.
	Analyzed bool
}

// PlanNode is a step of a plan, with the steps whose rows it takes.
type PlanNode struct {
	Op     string // what it does, as Seq Scan or Hash Join
	Target string // the table, or index, it reads
	Detail string // its condition, key or other description
	// Cost and Rows are the planner's estimates, ActualRows, Time (in
	// milliseconds, its steps' included) and Loops what running it took;
	// -1 where the engine tells nothing.
	Cost, Rows, ActualRows, Time, Loops float64
	// Props is everything the engine tells of the step.
	Props    [][2]string
	Children []*PlanNode
	// missingIndexes are the indexes the engine found missing, in the
	// order of the step's "Missing index" properties.
	missingIndexes []sqlserverMissingIndex
}

func newNode() *PlanNode { return &PlanNode{Cost: -1, Rows: -1, ActualRows: -1, Time: -1, Loops: -1} }

// childNodes builds a node of each object in the list under key of m, in order.
func childNodes(m map[string]any, key string, build func(map[string]any) *PlanNode) []*PlanNode {
	var out []*PlanNode
	kids, _ := m[key].([]any)
	for _, k := range kids {
		if km, ok := k.(map[string]any); ok {
			out = append(out, build(km))
		}
	}
	return out
}

// Walk calls fn for the node and every node below it, depth first.
func (n *PlanNode) Walk(fn func(*PlanNode, int)) { n.walk(fn, 0) }

func (n *PlanNode) walk(fn func(*PlanNode, int), depth int) {
	fn(n, depth)
	for _, c := range n.Children {
		c.walk(fn, depth+1)
	}
}

// Prop is the value the engine gives a property of the step, "" when it
// gives none.
func (n *PlanNode) Prop(name string) string {
	for _, p := range n.Props {
		if p[0] == name {
			return p[1]
		}
	}
	return ""
}

// explainWithPrefix is the ExplainRun of a statement after an EXPLAIN prefix.
func explainWithPrefix(prefix, statement string) ExplainRun {
	return ExplainRun{Statement: prefix + statement, Offset: len(prefix)}
}

// PlanResults finds the plan among the results of an explained statement,
// each given by its columns' names and rows: SQL Server's Explain Analyze
// returns each statement's rows and then a result holding its plan. The
// plan is read from the rows of every result read as one with the columns
// of the first, whose indexes it returns, that one first; nil when no
// result holds a plan. The results of the same columns are read together,
// once; should they not make a plan together, each is read alone.
func PlanResults(e Engine, names [][]string, rows [][][]any) (*Plan, []int) {
	r, ok := SQL(e)
	if !ok {
		return nil, nil
	}
	tried := map[int]bool{}
	for i := range rows {
		if tried[i] {
			continue
		}
		var at []int
		var all [][]any
		for j := i; j < len(rows); j++ {
			if slices.Equal(names[j], names[i]) {
				tried[j] = true
				at, all = append(at, j), append(all, rows[j]...)
			}
		}
		if plan, ok := r.ParsePlan(names[i], all); ok {
			return plan, at
		}
		if len(at) > 1 {
			return planResultsEach(r, names, rows)
		}
	}
	return nil, nil
}

// planResultsEach is PlanResults reading each result alone, then those
// holding a plan together.
func planResultsEach(r SQLRules, names [][]string, rows [][][]any) (*Plan, []int) {
	var plan *Plan
	var at []int
	var all [][]any
	for i := range rows {
		if len(at) > 0 && !slices.Equal(names[i], names[at[0]]) {
			continue
		}
		p, ok := r.ParsePlan(names[i], rows[i])
		if !ok {
			continue
		}
		plan, at, all = p, append(at, i), append(all, rows[i]...)
	}
	if len(at) > 1 {
		plan, _ = r.ParsePlan(names[at[0]], all)
	}
	return plan, at
}

// planText is the last column of an EXPLAIN's rows, a line each.
func planText(rows [][]any) string {
	var lines []string
	for _, r := range rows {
		if len(r) > 0 {
			lines = append(lines, Display(r[len(r)-1]))
		}
	}
	return strings.Join(lines, "\n")
}

// jsonNumber is a JSON value as a number, -1 when it is none.
func jsonNumber(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(x), 64); err == nil {
			return f
		}
	}
	return -1
}

// props lists the scalar properties of a JSON object, sorted, leaving
// out the keys of its children.
func props(m map[string]any, children ...string) [][2]string {
	var out [][2]string
	for k, v := range m {
		if slices.Contains(children, k) {
			continue
		}
		switch x := v.(type) {
		case map[string]any, []any:
			if b, err := json.Marshal(x); err == nil && len(b) < 2000 {
				out = append(out, [2]string{k, string(b)})
			}
		case nil:
		default:
			out = append(out, [2]string{k, fmt.Sprint(x)})
		}
	}
	slices.SortFunc(out, func(a, b [2]string) int { return strings.Compare(a[0], b[0]) })
	return out
}

func str(m map[string]any, key string) string {
	if s, ok := m[key].(string); ok {
		return s
	}
	return ""
}

var (
	mysqlCost   = regexp.MustCompile(`\(cost=([\d.e+]+)(?:\.\.[\d.e+]+)? rows=([\d.e+]+)\)`)
	mysqlActual = regexp.MustCompile(`\(actual time=([\d.e+]+)\.\.([\d.e+]+) rows=([\d.e+]+) loops=([\d.e+]+)\)`)
	mysqlTarget = regexp.MustCompile(`\bon (\S+)(?: using (\S+))?`)
	// sqliteTarget is the table a SQLite step reads.
	sqliteTarget = regexp.MustCompile(`^(?:SCAN|SEARCH) (\S+)`)
)
