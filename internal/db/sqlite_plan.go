package db

import (
	"strconv"
)

// parseSQLitePlan reads EXPLAIN QUERY PLAN: rows of id, parent, notused
// and detail.
func parseSQLitePlan(cols []string, rows [][]any) (*Plan, bool) {
	if len(cols) != 4 || cols[0] != "id" || cols[1] != "parent" || cols[3] != "detail" {
		return nil, false
	}
	root := newNode()
	root.Op = "QUERY PLAN"
	byID := map[int64]*PlanNode{0: root}
	for _, r := range rows {
		id, _ := strconv.ParseInt(Display(r[0]), 10, 64)
		parent, _ := strconv.ParseInt(Display(r[1]), 10, 64)
		n := newNode()
		n.Op = Display(r[3])
		if m := sqliteTarget.FindStringSubmatch(n.Op); m != nil {
			n.Target = m[1]
		}
		n.Props = [][2]string{{"detail", n.Op}}
		byID[id] = n
		if p, ok := byID[parent]; ok {
			p.Children = append(p.Children, n)
		} else {
			root.Children = append(root.Children, n)
		}
	}
	return &Plan{Root: root}, true
}
