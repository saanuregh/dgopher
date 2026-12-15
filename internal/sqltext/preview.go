package sqltext

import (
	"slices"
	"strings"
)

// WritePreview is how to read the rows an UPDATE or DELETE would change, without changing them.
type WritePreview struct {
	Verb    string   // "UPDATE" or "DELETE"
	Table   TableRef // the target, as written
	Changed []string // SET columns, unquoted, in order
	Rows    string   // SELECT of the new values then the row
	Count   string   // SELECT COUNT(*) of the same rows
}

// NotAWrite is why Preview Changes refuses a statement that is no UPDATE
// or DELETE.
const NotAWrite = "Preview Changes shows the rows an UPDATE or DELETE would change."

// setEnds are the clauses that end an UPDATE's SET list.
var setEnds = []string{"WHERE", "FROM", "RETURNING", "ORDER", "LIMIT"}

// PreviewWrite rewrites stmt; why is one sentence when it cannot.
// newName quotes the alias of a SET column's new value, as the engine quotes names.
func PreviewWrite(stmt string, d Dialect, newName func(col string) string) (p WritePreview, why string) {
	toks := statementTokens(stmt, d)
	if len(toks) == 0 {
		return WritePreview{}, NotAWrite
	}
	pr := previewReader{stmt: stmt, d: d, toks: toks, depth: depths(toks)}
	pr.verb = previewVerb(toks, pr.depth)
	if pr.verb != "UPDATE" && pr.verb != "DELETE" {
		return WritePreview{}, NotAWrite
	}
	if cause := refusedShape(toks, pr.depth, d); cause != "" {
		return WritePreview{}, pr.refusal(cause)
	}
	target, cause := pr.target()
	if cause != "" {
		return WritePreview{}, pr.refusal(cause)
	}
	set, cause := pr.setItems(target.next, newName)
	if cause != "" {
		return WritePreview{}, pr.refusal(cause)
	}
	where, tail, cause := pr.whereAndTail(set.next)
	if cause != "" {
		return WritePreview{}, pr.refusal(cause)
	}
	return pr.build(target, set, where, tail), ""
}

// previewReader is the statement PreviewWrite reads: its significant
// tokens, their paren depths, and its verb, UPDATE or DELETE.
type previewReader struct {
	stmt  string
	d     Dialect
	toks  []Token
	depth []int
	verb  string
}

// text returns the statement's text from toks[from] through toks[to].
func (pr *previewReader) text(from, to int) string {
	return pr.stmt[pr.toks[from].Start:pr.toks[to].End]
}

// refusal is why Preview Changes refuses the statement, for cause.
func (pr *previewReader) refusal(cause string) string {
	return "Preview Changes reads one table's rows: this " + pr.verb + " " + cause
}

// previewVerb returns the statement's verb: its first word, or after WITH
// or ALTER the first UPDATE or DELETE outside parentheses, "" for none.
func previewVerb(toks []Token, depth []int) string {
	verb := word(toks[0])
	if verb != "WITH" && verb != "ALTER" {
		return verb
	}
	for i, t := range toks {
		if w := word(t); depth[i] == 0 && (w == "UPDATE" || w == "DELETE") {
			return w
		}
	}
	return ""
}

// refusedShape returns why a statement of d is no single write of one
// table that Preview Changes can read, as the end of a refusal, or "".
func refusedShape(toks []Token, depth []int, d Dialect) string {
	for i, t := range toks {
		if depth[i] != 0 {
			continue
		}
		next := ""
		if i+1 < len(toks) {
			next = word(toks[i+1])
		}
		switch w := word(t); {
		case isPunct(t, ";"):
			return "is more than one statement."
		case i == 0 && w == "WITH":
			return "starts with a WITH query."
		case i == 0 && w == "ALTER":
			return "is an ALTER TABLE mutation."
		case w == "USING":
			return "uses USING."
		case w == "JOIN" || w == "STRAIGHT_JOIN" || d == TSQL && w == "APPLY" && i > 0 && (word(toks[i-1]) == "CROSS" || word(toks[i-1]) == "OUTER"):
			return "joins another table."
		case d == TSQL && w == "OUTPUT":
			return "writes its OUTPUT."
		case w == "CURRENT" && next == "OF" && i > 0 && word(toks[i-1]) == "WHERE":
			return "uses WHERE CURRENT OF a cursor."
		case w == "ON" && next == "CLUSTER":
			return "runs ON CLUSTER."
		}
	}
	return ""
}

// previewTarget is the table an UPDATE or DELETE writes, as the preview's
// SELECTs read it.
type previewTarget struct {
	ref       TableRef
	top       string // T-SQL's TOP (n) and a space, or ""
	only      string // PostgreSQL's "ONLY ", or ""
	target    string // the table as FROM names it
	qualifier string // what qualifies its columns: its alias, or name
	next      int    // the index of the token after it
}

// target reads the table after the verb, its MySQL modifiers, T-SQL TOP,
// DELETE's FROM and PostgreSQL's ONLY; cause is the end of a refusal, or "".
func (pr *previewReader) target() (t previewTarget, cause string) {
	toks, d := pr.toks, pr.d
	i := 1
	for i < len(toks) && d == MySQL && (word(toks[i]) == "LOW_PRIORITY" || word(toks[i]) == "IGNORE" || pr.verb == "DELETE" && word(toks[i]) == "QUICK") {
		i++
	}
	if d == TSQL && i+1 < len(toks) && word(toks[i]) == "TOP" && isPunct(toks[i+1], "(") {
		end := MatchingParen(toks, i+1)
		if end < 0 {
			return t, "has a TOP it cannot read."
		}
		t.top = pr.text(i, end) + " "
		i = end + 1
		if i < len(toks) && word(toks[i]) == "PERCENT" {
			return t, "updates a percent of the rows (TOP … PERCENT)."
		}
	}
	from := pr.verb == "DELETE" && i < len(toks) && word(toks[i]) == "FROM"
	if from {
		i++
	}
	if d == Postgres && i < len(toks) && word(toks[i]) == "ONLY" {
		t.only = "ONLY "
		i++
	}
	ref, next, ok := parseTableRef(toks, i)
	if !ok {
		return t, "names no table it can read."
	}
	nameEnd := next - 1
	if ref.Alias != "" {
		nameEnd--
		if word(toks[nameEnd]) == "AS" {
			nameEnd--
		}
	}
	t.ref, t.next = ref, next
	t.qualifier = pr.text(i, nameEnd)
	t.target = pr.text(i, next-1)
	if ref.Alias != "" {
		t.qualifier = toks[next-1].Text
		if d == Oracle {
			t.target = pr.text(i, nameEnd) + " " + t.qualifier
		}
	}
	if next < len(toks) && (isPunct(toks[next], ",") || pr.verb == "DELETE" && !from && word(toks[next]) == "FROM") {
		return t, "names more than one table."
	}
	return t, ""
}

// previewSet is what an UPDATE's SET list gives the preview.
type previewSet struct {
	items   []string // each new value AS its newName alias
	changed []string // the columns set, unquoted, in order
	// params is whether a SET value holds a parameter, which the count
	// must take too, as the statement's values come in its order.
	params bool
	next   int // the index of the token after the list
}

// setItems reads an UPDATE's SET list from toks[i]; a DELETE has none.
// cause is the end of a refusal, or "".
func (pr *previewReader) setItems(i int, newName func(col string) string) (set previewSet, cause string) {
	toks, depth := pr.toks, pr.depth
	set.next = i
	if pr.verb != "UPDATE" {
		return set, ""
	}
	if i >= len(toks) || word(toks[i]) != "SET" {
		return set, "has a form it cannot read."
	}
	i++
	start := i
	for i < len(toks) && !(depth[i] == 0 && slices.Contains(setEnds, word(toks[i]))) {
		i++
	}
	set.next = i
	for _, a := range splitAt(toks[start:i], depth[start:i], start) {
		eq := -1
		for k := a[0]; k < a[1]; k++ {
			if depth[k] == 0 && isOperator(toks[k], "=") {
				eq = k
				break
			}
		}
		if eq <= a[0] || eq+1 >= a[1] || !isColumnName(toks[eq-1]) {
			return set, "sets columns it cannot read."
		}
		col := unquote(toks[eq-1])
		if pr.d == MySQL {
			// MySQL sets the columns in order, so a value that reads one
			// set before it reads the new value, which a SELECT does not.
			for k := eq + 1; k < a[1]; k++ {
				if isColumnName(toks[k]) && slices.ContainsFunc(set.changed, func(c string) bool { return strings.EqualFold(c, unquote(toks[k])) }) {
					return set, "sets " + col + " from " + unquote(toks[k]) + ", which it sets before: MySQL reads the new value."
				}
			}
		}
		set.changed = append(set.changed, col)
		value := pr.text(eq+1, a[1]-1)
		if eq+2 == a[1] && word(toks[eq+1]) == "DEFAULT" {
			// DEFAULT is no value a SELECT can read: it is shown as said.
			value = "'(DEFAULT)'"
		}
		for k := eq + 1; k < a[1]; k++ {
			// DuckDB's ? lexes as PostgreSQL's operator.
			set.params = set.params || toks[k].Kind == Param || toks[k].Text == "?"
		}
		set.items = append(set.items, value+" AS "+newName(col))
	}
	if len(set.items) == 0 {
		return set, "sets columns it cannot read."
	}
	return set, ""
}

// isColumnName reports whether t can name a column in an UPDATE's SET list,
// including unreserved keywords such as offset or output.
func isColumnName(t Token) bool {
	return IsName(t) || t.Kind == Keyword
}

// whereAndTail reads, from toks[i], the WHERE clause as " WHERE …" and an
// ORDER BY or LIMIT tail as " …", each "" when absent, up to a RETURNING
// or the end. cause is the end of a refusal, or "".
func (pr *previewReader) whereAndTail(i int) (where, tail, cause string) {
	toks, depth := pr.toks, pr.depth
	if i < len(toks) && word(toks[i]) == "FROM" {
		name := "another table"
		if i+1 < len(toks) && IsName(toks[i+1]) {
			name = unquote(toks[i+1])
		}
		return "", "", "also reads " + name + " (FROM)."
	}
	if i < len(toks) && word(toks[i]) == "WHERE" {
		i++
		start := i
		for i < len(toks) && !(depth[i] == 0 && slices.Contains(whereEnds, word(toks[i]))) {
			i++
		}
		if i > start {
			where = " WHERE " + pr.text(start, i-1)
		}
	}
	if i < len(toks) && (word(toks[i]) == "ORDER" || word(toks[i]) == "LIMIT") {
		start := i
		for i < len(toks) && !(depth[i] == 0 && word(toks[i]) == "RETURNING") {
			i++
		}
		tail = " " + pr.text(start, i-1)
	}
	if i < len(toks) && word(toks[i]) != "RETURNING" {
		return "", "", "has a form it cannot read."
	}
	return where, tail, ""
}

// build writes the preview's two SELECTs: the new values then the rows,
// and their count.
func (pr *previewReader) build(t previewTarget, set previewSet, where, tail string) WritePreview {
	body := " FROM " + t.only + t.target + where
	items := append(set.items, t.qualifier+".*")
	p := WritePreview{Verb: pr.verb, Table: t.ref, Changed: set.changed}
	p.Rows = "SELECT " + t.top + strings.Join(items, ", ") + body + tail
	p.Count = "SELECT COUNT(*)" + body
	switch {
	case set.params:
		p.Count = "SELECT COUNT(*) FROM (" + p.Rows + ") x"
	case t.top != "" || tail != "":
		p.Count = "SELECT COUNT(*) FROM (SELECT " + t.top + "1 AS n" + body + tail + ") x"
	}
	return p
}
