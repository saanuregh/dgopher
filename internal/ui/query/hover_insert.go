package query

import (
	"slices"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/dataview"
)

// usedNames are the names, in lower case, the statement around off uses.
func (q *Tab) usedNames(off int) map[string]bool {
	used := map[string]bool{}
	for _, t := range q.statementTokens(off) {
		if sqltext.IsName(t) {
			used[strings.ToLower(tokenName(t, q.Editor.Dialect))] = true
		}
	}
	return used
}

// quoteName writes a name as the editor's dialect reads it, quoted only
// where it must be.
func (q *Tab) quoteName(name string) string {
	return db.QuoteIfNeeded(db.DialectOf(q.Conn.Config.Engine), name)
}

// insertColumn inserts a column of the hovered table at the caret, by
// the table's alias, or its name where the statement reads more tables.
func (q *Tab) insertColumn(h hoverTarget, col string) {
	text := q.quoteName(col)
	switch {
	case h.alias != "":
		text = h.alias + "." + text
	default:
		for _, r := range h.refs {
			if strings.EqualFold(r.Name, h.obj.Name) && r.Alias != "" {
				text = r.Alias + "." + text
				break
			}
		}
		if !strings.Contains(text, ".") && len(h.refs) > 1 {
			text = q.quoteName(h.obj.Name) + "." + text
		}
	}
	q.Editor.State.Insert(text)
	q.Editor.WantFocus = true
}

// insertJoin writes the join of the hovered table to a related one, after
// the statement's FROM clause and its joins.
func (q *Tab) insertJoin(h hoverTarget, r dataview.Relation, at int) {
	from := q.quoteName(h.obj.Name)
	for _, ref := range h.refs {
		if strings.EqualFold(ref.Name, h.obj.Name) && ref.Alias != "" {
			from = ref.Alias
		}
	}
	if h.alias != "" {
		from = h.alias
	}
	table := q.quoteName(r.Table)
	if r.Schema != "" && !strings.EqualFold(r.Schema, q.currentSchema()) {
		table = q.quoteName(r.Schema) + "." + table
	}
	to := q.quoteName(r.Table)
	// A table the statement reads already, as one joined to itself, goes
	// by an alias of its own.
	if strings.EqualFold(r.Table, h.obj.Name) || slices.ContainsFunc(h.refs, func(ref sqltext.TableRef) bool { return strings.EqualFold(ref.Name, r.Table) }) {
		to = q.quoteName(r.Table + "_2")
		table += " " + to
	}
	var on []string
	for i := range min(len(r.Columns), len(r.RefColumns)) {
		if r.Outgoing {
			// Its key points at the hovered table's.
			on = append(on, to+"."+q.quoteName(r.Columns[i])+" = "+from+"."+q.quoteName(r.RefColumns[i]))
		} else {
			on = append(on, to+"."+q.quoteName(r.RefColumns[i])+" = "+from+"."+q.quoteName(r.Columns[i]))
		}
	}
	join := "JOIN " + table + " ON " + strings.Join(on, " AND ")
	toks := q.statementTokens(at)
	at = len(q.Editor.Text())
	if len(toks) > 0 {
		at = toks[len(toks)-1].End
		if toks[len(toks)-1].Text == ";" && len(toks) > 1 {
			at = toks[len(toks)-2].End
		}
	}
	seenFrom, depth := false, 0
	for i, t := range toks {
		switch t.Text {
		case "(":
			depth++
		case ")":
			depth--
		}
		word := strings.ToUpper(t.Text)
		if depth == 0 && word == "FROM" {
			seenFrom = true
		}
		if seenFrom && depth == 0 && i > 0 && joinEnds[word] {
			at = toks[i-1].End
			break
		}
	}
	q.replaceText(at, at, "\n"+join)
}

// joinEnds are the words ending a FROM clause and its joins.
var joinEnds = map[string]bool{"WHERE": true, "GROUP": true, "ORDER": true, "LIMIT": true, "HAVING": true, "UNION": true,
	"EXCEPT": true, "INTERSECT": true, "WINDOW": true, "OFFSET": true, "FETCH": true, "RETURNING": true, "FOR": true,
	"QUALIFY": true, "PREWHERE": true, "SETTINGS": true, "FORMAT": true}

// replaceText replaces the text from start to end, as an edit undone at
// once.
func (q *Tab) replaceText(start, end int, text string) {
	q.Editor.Select(start, end)
	q.Editor.State.Insert(text)
	q.Editor.WantFocus = true
}
