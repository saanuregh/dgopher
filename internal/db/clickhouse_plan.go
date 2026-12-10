package db

import (
	"encoding/json"
	"strings"
)

// parseClickHousePlan reads EXPLAIN json = 1: a list holding the plan,
// whose steps are Node Type and Description, with their Plans.
func parseClickHousePlan(text string) (*Plan, bool) {
	var doc []map[string]any
	if err := json.Unmarshal([]byte(text), &doc); err != nil || len(doc) == 0 {
		return nil, false
	}
	root, ok := doc[0]["Plan"].(map[string]any)
	if !ok {
		return nil, false
	}
	var build func(m map[string]any) *PlanNode
	build = func(m map[string]any) *PlanNode {
		n := newNode()
		n.Op = str(m, "Node Type")
		n.Detail = str(m, "Description")
		if strings.HasPrefix(n.Op, "ReadFrom") {
			n.Target = n.Detail
		}
		n.Props = props(m, "Plans")
		n.Children = childNodes(m, "Plans", build)
		return n
	}
	return &Plan{Root: build(root)}, true
}
