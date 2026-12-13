package query

import (
	"cmp"
	"slices"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/params"
	"dgopher/internal/sqltext"
)

// hoverTarget resolves what the text at off names.
func (q *Tab) hoverTarget(off int) (hoverTarget, bool) {
	e := q.Editor
	text, d := e.Text(), e.Dialect
	toks := q.statementTokens(off)
	i := slices.IndexFunc(toks, func(t sqltext.Token) bool { return t.Start <= off && off < t.End })
	if i < 0 {
		// Right after a name, as the caret is once it is typed.
		i = slices.IndexFunc(toks, func(t sqltext.Token) bool { return t.End == off && t.Start < off && isWord(t) })
	}
	if i < 0 {
		return hoverTarget{}, false
	}
	t := toks[i]
	if ht, ok, handled := hoverTokenSpecial(text, d, toks, i, off); handled {
		return ht, ok
	}
	if !isWord(t) {
		return hoverTarget{}, false
	}
	name := tokenName(t, d)
	qualifier := ""
	if i >= 2 && toks[i-1].Text == "." && isWord(toks[i-2]) {
		qualifier = tokenName(toks[i-2], d)
	}
	refs := tableRefsOf(toks, d)
	derived := derivedTables(toks, d)
	call := i+1 < len(toks) && toks[i+1].Text == "("
	target := hoverTarget{start: t.Start, end: t.End, refs: refs}
	if call && qualifier == "" && !(i > 0 && isTableWord(toks[i-1])) {
		return q.hoverCall(target, d, toks, i, name)
	}
	if dt, ok := derivedByName(derived, refs, cmp.Or(qualifier, name)); ok {
		target.kind, target.derived = hoverDerived, dt
		return target, true
	}
	if qualifier != "" {
		return q.hoverQualified(target, qualifier, name)
	}
	if r, ok := tableRefByName(refs, name); ok {
		if obj, ok := q.object(r.Schema, r.Name); ok {
			target.kind, target.obj = hoverTable, obj
			if strings.EqualFold(r.Alias, name) {
				target.alias = r.Alias
			}
			return target, true
		}
	}
	if !(i > 0 && toks[i-1].Text == ".") {
		if obj, ok := q.object("", name); ok && (i > 0 && isTableWord(toks[i-1]) || t.Kind != sqltext.Keyword) {
			if len(refs) == 0 || i > 0 && isTableWord(toks[i-1]) {
				target.kind, target.obj = hoverTable, obj
				return target, true
			}
		}
	}
	if ht, ok := q.hoverUnqualifiedColumn(target, derived, name); ok {
		return ht, true
	}
	if t.Kind == sqltext.Keyword {
		return hoverTarget{}, false
	}
	if obj, ok := q.object("", name); ok {
		target.kind, target.obj = hoverTable, obj
		return target, true
	}
	if it, ok := q.routine(name); ok {
		target.kind, target.item = hoverRoutine, it
		return target, true
	}
	return hoverTarget{}, false
}

// hoverTokenSpecial resolves a parameter or "*" token at toks[i], reporting
// whether the token was handled as one (even when no target matched).
func hoverTokenSpecial(text string, d sqltext.Dialect, toks []sqltext.Token, i, off int) (target hoverTarget, ok, handled bool) {
	t := toks[i]
	switch {
	case t.Kind == sqltext.Param || t.Text == ":" || t.Text == "$" || t.Text == "@":
		for _, p := range sqltext.Params(text, d) {
			if p.Start <= off && off <= p.End {
				return hoverTarget{kind: hoverParam, start: p.Start, end: p.End, param: params.Key(p)}, true, true
			}
		}
		return hoverTarget{}, false, true
	case t.Text == "*":
		if i > 0 && isSelectListStart(toks[i-1]) {
			return hoverTarget{kind: hoverStar, start: t.Start, end: t.End, refs: tableRefsOf(levelTokens(toks, i), d)}, true, true
		}
		if i > 1 && toks[i-1].Text == "." && sqltext.IsName(toks[i-2]) {
			return hoverTarget{kind: hoverStar, start: toks[i-2].Start, end: t.End, alias: tokenName(toks[i-2], d), refs: tableRefsOf(levelTokens(toks, i), d)}, true, true
		}
		return hoverTarget{}, false, true
	}
	return hoverTarget{}, false, false
}

func (q *Tab) hoverCall(target hoverTarget, d sqltext.Dialect, toks []sqltext.Token, i int, name string) (hoverTarget, bool) {
	if it, ok := q.routine(name); ok {
		target.kind, target.item = hoverRoutine, it
		return target, true
	}
	if toks[i].Kind != sqltext.Keyword || slices.Contains(sqltext.Functions(d), strings.ToLower(name)) {
		target.kind, target.fn, target.args = hoverFunction, name, callArgs(toks, i+1)
		return target, true
	}
	return hoverTarget{}, false
}

func tableRefByName(refs []sqltext.TableRef, n string) (sqltext.TableRef, bool) {
	for _, r := range refs {
		if strings.EqualFold(r.Alias, n) {
			return r, true
		}
	}
	for _, r := range refs {
		if strings.EqualFold(r.Name, n) {
			return r, true
		}
	}
	return sqltext.TableRef{}, false
}

// derivedByName is the CTE or subquery a name or an alias of one names.
func derivedByName(derived map[string]derivedTable, refs []sqltext.TableRef, n string) (derivedTable, bool) {
	if dt, ok := derived[strings.ToLower(n)]; ok {
		return dt, true
	}
	if r, ok := tableRefByName(refs, n); ok {
		dt, ok := derived[strings.ToLower(r.Name)]
		return dt, ok
	}
	return derivedTable{}, false
}

func (q *Tab) hoverQualified(target hoverTarget, qualifier, name string) (hoverTarget, bool) {
	if r, ok := tableRefByName(target.refs, qualifier); ok {
		if obj, ok := q.object(r.Schema, r.Name); ok {
			if col, ok := q.columnOf(obj, name); ok {
				target.kind, target.obj, target.col, target.alias = hoverColumn, obj, col, r.Alias
				return target, true
			}
		}
		return hoverTarget{}, false
	}
	if obj, ok := q.object(qualifier, name); ok {
		target.kind, target.obj = hoverTable, obj
		return target, true
	}
	return hoverTarget{}, false
}

// hoverUnqualifiedColumn resolves an unqualified column against the
// statement's referenced tables.
func (q *Tab) hoverUnqualifiedColumn(target hoverTarget, derived map[string]derivedTable, name string) (hoverTarget, bool) {
	var found []db.Object
	var col db.Column
	for _, r := range target.refs {
		if _, ok := derived[strings.ToLower(r.Name)]; ok {
			continue
		}
		if obj, ok := q.object(r.Schema, r.Name); ok && !slices.ContainsFunc(found, func(o db.Object) bool { return o.Schema == obj.Schema && o.Name == obj.Name }) {
			if c, ok := q.columnOf(obj, name); ok {
				found, col = append(found, obj), c
				target.alias = r.Alias
			}
		}
	}
	switch len(found) {
	case 0:
		return hoverTarget{}, false
	case 1:
		target.kind, target.obj, target.col = hoverColumn, found[0], col
		return target, true
	default:
		target.kind, target.col = hoverColumns, col
		for _, o := range found {
			target.tables = append(target.tables, o.Name)
		}
		return target, true
	}
}

func isWord(t sqltext.Token) bool {
	return t.Kind == sqltext.Identifier || t.Kind == sqltext.QuotedIdent || t.Kind == sqltext.Keyword
}

// isSelectListStart reports whether a * after t is a select list's.
func isSelectListStart(t sqltext.Token) bool {
	switch strings.ToUpper(t.Text) {
	case "SELECT", ",", "DISTINCT", "ALL":
		return true
	}
	return false
}

// isTableWord reports whether a table's name follows t.
func isTableWord(t sqltext.Token) bool {
	switch strings.ToUpper(t.Text) {
	case "FROM", "JOIN", "UPDATE", "INTO", "TABLE":
		return true
	}
	return false
}

// tableRefsOf are the tables a statement's tokens name, with aliases.
func tableRefsOf(toks []sqltext.Token, d sqltext.Dialect) []sqltext.TableRef {
	refs, _ := tableRefs(toks, d)
	out := make([]sqltext.TableRef, len(refs))
	for i, r := range refs {
		out[i] = sqltext.TableRef{Schema: r.schema, Name: r.name, Alias: r.alias, Quoted: r.quoted}
	}
	// A subquery's alias, which tableRefs passes over, names its derived
	// table.
	for i := 0; i+1 < len(toks); i++ {
		if toks[i].Text != ")" {
			continue
		}
		j := i + 1
		if j < len(toks) && strings.EqualFold(toks[j].Text, "AS") {
			j++
		}
		if j < len(toks) && sqltext.IsName(toks[j]) && !clauseWords[strings.ToUpper(toks[j].Text)] {
			if open := openingParen(toks, i); open > 0 && isTableWord(toks[open-1]) || open > 0 && toks[open-1].Text == "," {
				out = append(out, sqltext.TableRef{Name: tokenName(toks[j], d), Alias: tokenName(toks[j], d)})
			}
		}
	}
	return out
}

// levelTokens are the tokens of the query the token at i is in: those
// inside the parentheses around it, or the statement's, with what their
// own parentheses hold left out, so that a subquery's or a CTE's tables
// are not taken for the query's.
func levelTokens(toks []sqltext.Token, i int) []sqltext.Token {
	from, to := 0, len(toks)
	depth := 0
	for j := i - 1; j >= 0; j-- {
		switch toks[j].Text {
		case ")":
			depth++
		case "(":
			if depth == 0 {
				from = j + 1
				if end := sqltext.MatchingParen(toks, j); end >= 0 {
					to = end
				}
				j = -1
			} else {
				depth--
			}
		}
	}
	var out []sqltext.Token
	for j := from; j < to; j++ {
		out = append(out, toks[j])
		if toks[j].Text == "(" {
			end := sqltext.MatchingParen(toks[:to], j)
			if end < 0 {
				break
			}
			out = append(out, toks[end])
			j = end
		}
	}
	return out
}

// openingParen is the index of the "(" the ")" at close closes, -1 for
// none.
func openingParen(toks []sqltext.Token, close int) int {
	depth := 0
	for i := close; i >= 0; i-- {
		switch toks[i].Text {
		case ")":
			depth++
		case "(":
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}

// derivedTables are the CTEs of a statement and its subqueries' aliases,
// by lower-case name, with the columns they give.
func derivedTables(toks []sqltext.Token, d sqltext.Dialect) map[string]derivedTable {
	out := map[string]derivedTable{}
	for i := 0; i+2 < len(toks); i++ {
		// name [(columns)] AS ( body )
		if !sqltext.IsName(toks[i]) || i > 0 && toks[i-1].Text == "." {
			continue
		}
		j := i + 1
		var named []string
		if toks[j].Text == "(" && (i == 0 || strings.EqualFold(toks[i-1].Text, "WITH") || toks[i-1].Text == "," || strings.EqualFold(toks[i-1].Text, "RECURSIVE")) {
			end := sqltext.MatchingParen(toks, j)
			if end < 0 {
				continue
			}
			for _, t := range toks[j+1 : end] {
				if sqltext.IsName(t) {
					named = append(named, tokenName(t, d))
				}
			}
			j = end + 1
		}
		if j+1 >= len(toks) || !strings.EqualFold(toks[j].Text, "AS") || toks[j+1].Text != "(" {
			continue
		}
		end := sqltext.MatchingParen(toks, j+1)
		if end < 0 {
			continue
		}
		cols := named
		if cols == nil {
			cols = selectOutputs(toks[j+2:end], d)
		}
		out[strings.ToLower(tokenName(toks[i], d))] = derivedTable{name: tokenName(toks[i], d), cte: true, columns: cols, at: toks[i].Start}
	}
	for i := 0; i+1 < len(toks); i++ {
		if toks[i].Text != "(" || i == 0 || !(isTableWord(toks[i-1]) || toks[i-1].Text == ",") {
			continue
		}
		end := sqltext.MatchingParen(toks, i)
		if end < 0 || i+1 >= len(toks) || !strings.EqualFold(toks[i+1].Text, "SELECT") {
			continue
		}
		j := end + 1
		if j < len(toks) && strings.EqualFold(toks[j].Text, "AS") {
			j++
		}
		if j < len(toks) && sqltext.IsName(toks[j]) && !clauseWords[strings.ToUpper(toks[j].Text)] {
			name := tokenName(toks[j], d)
			out[strings.ToLower(name)] = derivedTable{name: name, columns: selectOutputs(toks[i+1:end], d), at: toks[j].Start}
		}
	}
	return out
}

// selectOutputs are the names of the columns a SELECT gives: an alias, or
// the column a plain name or t.name reads, "?" for an expression.
func selectOutputs(toks []sqltext.Token, d sqltext.Dialect) []string {
	if len(toks) == 0 || !strings.EqualFold(toks[0].Text, "SELECT") {
		return nil
	}
	var out []string
	var item []sqltext.Token
	flush := func() {
		if len(item) == 0 {
			return
		}
		last := item[len(item)-1]
		switch {
		case len(item) >= 2 && strings.EqualFold(item[len(item)-2].Text, "AS") && sqltext.IsName(last):
			out = append(out, tokenName(last, d))
		case sqltext.IsName(last) && (len(item) == 1 || item[len(item)-2].Text == "." || sqltext.IsName(item[len(item)-2]) || item[len(item)-2].Text == ")"):
			out = append(out, tokenName(last, d))
		default:
			out = append(out, "?")
		}
		item = item[:0]
	}
	depth := 0
	for _, t := range toks[1:] {
		switch {
		case t.Text == "(":
			depth++
		case t.Text == ")":
			depth--
		case depth == 0 && t.Text == ",":
			flush()
			continue
		case depth == 0 && t.Kind == sqltext.Keyword && clauseWords[strings.ToUpper(t.Text)] || depth == 0 && strings.EqualFold(t.Text, "FROM"):
			flush()
			return out
		case depth == 0 && len(item) == 0 && strings.EqualFold(t.Text, "DISTINCT"):
			continue
		}
		item = append(item, t)
	}
	flush()
	return out
}

// callArgs counts the arguments of a call whose "(" is at open.
func callArgs(toks []sqltext.Token, open int) int {
	end := sqltext.MatchingParen(toks, open)
	if end < 0 {
		end = len(toks)
	}
	if end == open+1 {
		return 0
	}
	n, depth := 1, 0
	for _, t := range toks[open+1 : end] {
		switch t.Text {
		case "(":
			depth++
		case ")":
			depth--
		case ",":
			if depth == 0 {
				n++
			}
		}
	}
	return n
}
