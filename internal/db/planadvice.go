package db

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"dgopher/internal/lists"
)

// Advice is what a plan suggests to make its query faster, about a step.
type Advice struct {
	Node *PlanNode
	Text string
	// SQL is a statement that acts on the advice, as the CREATE INDEX it
	// names; "" when there is none.
	SQL string
	// index is the index SQL creates, to move onto the table its table is
	// part of (IndexesOnParents).
	index *indexTarget
	// parentOnly holds back SQL until the table its index's table is part
	// of is known, as for a TimescaleDB chunk.
	parentOnly bool
}

// indexTarget is an index advice offers: its table, its columns and those
// it holds beside them, in dialect d.
type indexTarget struct {
	d             Dialect
	schema, table string
	columns       []string
	include       []string
}

// suggestIndex offers the CREATE INDEX of the columns of a table, with
// the include columns beside them; nothing without columns.
func (a *Advice) suggestIndex(d Dialect, schema, table string, columns, include []string) {
	if len(columns) == 0 {
		return
	}
	a.index = &indexTarget{d, schema, table, columns, include}
	if !a.parentOnly {
		a.SQL = createIndex(d, schema, table, columns, include)
	}
}

// adviseRows is how many rows a step must read for advice about reading
// them to be worth it.
const adviseRows = 1000

// rowsOf is how many rows a step gives: what it did when it ran, else
// what the planner thinks.
func rowsOf(n *PlanNode) float64 {
	if n.ActualRows >= 0 {
		return n.ActualRows
	}
	return n.Rows
}

// filterColumns finds each column a PostgreSQL filter compares, with the
// table name before it and a cast after it; the type after "::" never
// reads as a column.
var filterColumns = regexp.MustCompile(`(?:^|[^:\w.])(?:([A-Za-z_]\w*)\.)?([A-Za-z_]\w*)(?:\)?::[A-Za-z_][\w ]*?(?:\[\])?)?\s*(?:=|<>|!=|<=|>=|<|>|!?~~\*?|\b(?i:LIKE|ILIKE|IN|IS)\b)`)

// stringLiteral is a string of SQL, whose words are no columns.
var stringLiteral = regexp.MustCompile(`'(?:[^']|'')*'`)

// indexColumns are the columns of table, as the plan names it, that a
// condition compares, each once, as an index would hold them: a column
// named with another table's name, as an outer query's, is not one.
func indexColumns(cond, table string) []string {
	var cols []string
	for _, m := range filterColumns.FindAllStringSubmatch(stringLiteral.ReplaceAllString(cond, "''"), -1) {
		if m[1] != "" && table != "" && m[1] != table || slices.Contains(cols, m[2]) {
			continue
		}
		cols = append(cols, m[2])
	}
	return cols
}

// columnsIn are the columns of table a condition compares, as an index
// would hold them.
func columnsIn(cond, table string) string { return strings.Join(indexColumns(cond, table), ", ") }

// indexNameMax is the longest index name every engine takes whole:
// PostgreSQL's.
const indexNameMax = 63

// createIndex is the CREATE INDEX of the columns of a table, with the
// include columns held beside them, in dialect d; "" without columns. Its
// name is the table's and the columns', in the case d folds names to.
func createIndex(d Dialect, schema, table string, columns, include []string) string {
	if len(columns) == 0 {
		return ""
	}
	name := strings.Map(func(r rune) rune {
		if r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return '_'
	}, strings.ToLower(table+"_"+strings.Join(columns, "_")))
	if len(name) > indexNameMax-len("_idx") {
		name = strings.ToValidUTF8(name[:indexNameMax-len("_idx")], "")
	}
	name += "_idx"
	if r, ok := SQL(d.Engine()); ok && r.NameFolding() == NamesFoldToUpper {
		name = strings.ToUpper(name)
	}
	quoteOne := func(n string) string { return QuoteIfNeeded(d, n) }
	quote := func(names []string) string { return strings.Join(lists.Map(names, quoteOne), ", ") }
	on := quoteOne(table)
	if schema != "" {
		on = quoteOne(schema) + "." + on
	}
	stmt := "CREATE INDEX " + quoteOne(name) + " ON " + on + " (" + quote(columns) + ")"
	if len(include) > 0 {
		stmt += " INCLUDE (" + quote(include) + ")"
	}
	return stmt + ";"
}

// Advise reads a plan for what would make its query faster.
func Advise(e Engine, p *Plan) []Advice {
	if p == nil || p.Root == nil {
		return nil
	}
	var out []*Advice
	add := func(n *PlanNode, format string, args ...any) *Advice {
		a := &Advice{Node: n, Text: fmt.Sprintf(format, args...)}
		out = append(out, a)
		return a
	}
	r, ok := SQL(e)
	p.Root.Walk(func(n *PlanNode, _ int) {
		if ok {
			r.AdvisePlanStep(n, add)
		}
		// An estimate far from what ran misleads the planner's choices.
		if n.ActualRows >= adviseRows && n.Rows >= 0 && (n.ActualRows > 10*max(n.Rows, 1) || n.Rows > 10*n.ActualRows) && n.Target != "" {
			add(n, "The planner expected %s rows of %s and found %s: fresher statistics (ANALYZE) may give it a better plan.",
				count(n.Rows), n.Target, count(n.ActualRows))
		}
	})
	advice := lists.Map(out, func(a *Advice) Advice { return *a })
	offerOnce(advice)
	return advice
}

// offerOnce offers each statement once: SQL Server's own missing index
// and the scan's may be the same, as may the indexes of the partitions of
// one table moved onto it.
func offerOnce(advice []Advice) {
	var offered []string
	for i := range advice {
		if slices.Contains(offered, advice[i].SQL) {
			advice[i].SQL = ""
		} else if advice[i].SQL != "" {
			offered = append(offered, advice[i].SQL)
		}
	}
}

// IndexesOnParents moves the indexes the advice offers onto the table
// each one's table is part of, as a partitioned table of its partition or
// a hypertable of its chunk, which the catalog tells: an index there
// covers every part. It reads aside on sess; ran reports what it sent.
func IndexesOnParents(ctx context.Context, sess *Session, advice []Advice, ran func(sql string, took time.Duration, err error)) error {
	r, ok := SQL(sess.db.Config.Engine)
	if !ok {
		return nil
	}
	var tables [][2]string
	for _, a := range advice {
		if a.index != nil && !slices.Contains(tables, [2]string{a.index.schema, a.index.table}) {
			tables = append(tables, [2]string{a.index.schema, a.index.table})
		}
	}
	sql, args := r.IndexParentsSQL(tables)
	if sql == "" {
		return nil
	}
	parents := map[[2]string][2]string{}
	err := sess.ReadAside(ctx, func(ctx context.Context) error {
		start := time.Now()
		_, results, err := queryResults(ctx, sess, sql, args...)
		ran(sql, time.Since(start), err)
		for _, res := range results {
			for _, row := range res {
				if len(row) >= 4 {
					parents[[2]string{Display(row[0]), Display(row[1])}] = [2]string{Display(row[2]), Display(row[3])}
				}
			}
		}
		return err
	})
	if err != nil {
		return err
	}
	for i := range advice {
		ix := advice[i].index
		if ix == nil {
			continue
		}
		if p, ok := parents[[2]string{ix.schema, ix.table}]; ok {
			advice[i].SQL = createIndex(ix.d, p[0], p[1], ix.columns, ix.include)
		}
	}
	offerOnce(advice)
	return nil
}

func count(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }
