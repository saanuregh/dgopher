package db

import (
	"strconv"
	"strings"
)

func (mysqlEngine) Explain(statement string, analyze bool) (ExplainRun, bool) {
	return mysqlExplain(statement, analyze)
}

func mysqlExplain(statement string, analyze bool) (ExplainRun, bool) {
	if analyze {
		return explainWithPrefix("EXPLAIN ANALYZE ", statement), true
	}
	return explainWithPrefix("EXPLAIN FORMAT=TREE ", statement), true
}

func (mysqlEngine) parsePlan(_ []string, rows [][]any) (*Plan, bool) {
	return parseMySQLTree(planText(rows))
}

func (mysqlEngine) scanCheck(statement string) (ExplainRun, bool) {
	return mysqlExplain(statement, false)
}

// scansOf takes a Table scan, whose rows are those it reads, of a table
// of the server's: not one the query made, as <temporary>.
func (mysqlEngine) scansOf(names [][]string, rows [][][]any) []Scan {
	return planScans(MySQL, names, rows, func(n *PlanNode) (Scan, bool) {
		if !strings.HasPrefix(n.Op, "Table scan on ") || strings.HasPrefix(n.Target, "<") {
			return Scan{}, false
		}
		return Scan{Table: n.Target, Step: "Table scan", Rows: n.Rows}, true
	})
}

func (mysqlEngine) tableRowsSQL([]Scan) (string, []any) { return "", nil }

// indexParentsSQL is "": the plans advise no index on a part of a table.
func (mysqlEngine) indexParentsSQL([][2]string) (string, []any) { return "", nil }

func (mysqlEngine) PreviewNewName(col string) string { return quoteBacktick(col + " → new") }

func (mysqlEngine) advisePlanStep(n *PlanNode, add func(n *PlanNode, format string, args ...any) *Advice) {
	adviseMySQLFamilyStep("MySQL", n, add)
}

// adviseMySQLFamilyStep advises on a step of MySQL's plan, or one named
// as MySQL names it, server naming the server.
func adviseMySQLFamilyStep(server string, n *PlanNode, add func(n *PlanNode, format string, args ...any) *Advice) {
	switch {
	case strings.HasPrefix(n.Op, "Table scan") && rowsOf(n) >= adviseRows:
		add(n, "A table scan reads every row of %s: an index on the columns of the WHERE may let it read only those it keeps.", n.Target)
	case strings.HasPrefix(n.Op, "Temporary table") && rowsOf(n) >= adviseRows:
		add(n, "A temporary table holds the rows to group: an index on the GROUP BY columns may let %s read them in order instead.", server)
	case strings.HasPrefix(n.Op, "Sort") && rowsOf(n) >= adviseRows:
		add(n, "The rows are sorted after they are read: an index in the ORDER BY's order may give them sorted.")
	}
}

// parseMySQLTree reads EXPLAIN FORMAT=TREE, or EXPLAIN ANALYZE: a step a
// line, "-> what (cost=… rows=…) (actual time=…)", four spaces deeper
// than the step it feeds.
func parseMySQLTree(text string) (*Plan, bool) {
	if !strings.HasPrefix(strings.TrimSpace(text), "->") {
		return nil, false
	}
	p := &Plan{}
	var stack []*PlanNode // by depth
	var depths []int
	for line := range strings.Lines(text) {
		trimmed := strings.TrimLeft(line, " ")
		if !strings.HasPrefix(trimmed, "-> ") {
			continue
		}
		depth := len(line) - len(trimmed)
		body := strings.TrimSpace(strings.TrimPrefix(trimmed, "-> "))
		n := newNode()
		if m := mysqlActual.FindStringSubmatch(body); m != nil {
			p.Analyzed = true
			last, _ := strconv.ParseFloat(m[2], 64)
			rows, _ := strconv.ParseFloat(m[3], 64)
			loops, _ := strconv.ParseFloat(m[4], 64)
			n.Time, n.ActualRows, n.Loops = last*loops, rows*loops, loops
			body = strings.TrimSpace(strings.Replace(body, m[0], "", 1))
		}
		if m := mysqlCost.FindStringSubmatch(body); m != nil {
			n.Cost, _ = strconv.ParseFloat(m[1], 64)
			n.Rows, _ = strconv.ParseFloat(m[2], 64)
			body = strings.TrimSpace(strings.Replace(body, m[0], "", 1))
		}
		n.Op, n.Detail, _ = strings.Cut(body, ": ")
		if m := mysqlTarget.FindStringSubmatch(body); m != nil {
			n.Target = strings.Trim(m[1], "`")
			if m[2] != "" {
				n.Target += " using " + strings.Trim(m[2], "`")
			}
		}
		n.Props = [][2]string{{"Step", body}}
		for len(depths) > 0 && depths[len(depths)-1] >= depth {
			stack, depths = stack[:len(stack)-1], depths[:len(depths)-1]
		}
		if len(stack) == 0 {
			if p.Root != nil {
				return nil, false // two roots: not a plan's tree
			}
			p.Root = n
		} else {
			parent := stack[len(stack)-1]
			parent.Children = append(parent.Children, n)
		}
		stack, depths = append(stack, n), append(depths, depth)
	}
	return p, p.Root != nil
}
