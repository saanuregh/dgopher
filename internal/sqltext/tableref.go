package sqltext

import (
	"strings"
)

// TableRef is a table referenced by a statement; names are unquoted.
type TableRef struct {
	Schema, Name, Alias string
	// SchemaQuoted and Quoted are set for a name written quoted, whose
	// case the database keeps.
	SchemaQuoted, Quoted bool
}

// unquote returns the name a quoted-name token stands for, undoing only
// doubled quotes. Unlike DecodeQuoted it needs no dialect and decodes no
// U& or backslash escape, so a column name spelled with escapes is shown
// as written.
func unquote(t Token) string {
	if t.Kind != QuotedIdent || len(t.Text) < 2 {
		return t.Text
	}
	q := t.Text[:1]
	if q == "[" {
		// T-SQL's ]] is one ]; SQLite's [name], which has no escape for
		// ], holds none.
		return strings.ReplaceAll(strings.TrimSuffix(t.Text[1:], "]"), "]]", "]")
	}
	inner := strings.TrimSuffix(t.Text[1:], q)
	return strings.ReplaceAll(inner, q+q, q)
}

// tableRefs collects tables after FROM/JOIN/UPDATE/INTO and comma-continued FROM lists,
// skipping the reference being typed at typingStart.
func tableRefs(toks []Token, typingStart int) []TableRef {
	var out []TableRef
	for i := 0; i < len(toks); i++ {
		w := word(toks[i])
		if toks[i].Kind != Keyword || (w != "FROM" && w != "JOIN" && w != "UPDATE" && w != "INTO") {
			continue
		}
		j := i + 1
		for (w == "FROM" || w == "JOIN") && j < len(toks) && (word(toks[j]) == "ONLY" || word(toks[j]) == "LATERAL") {
			j++
		}
		for {
			ref, next, ok := parseTableRef(toks, j)
			if !ok {
				break
			}
			typing := toks[j].Start == typingStart && ref.Alias == ""
			if !typing {
				out = append(out, ref)
			}
			j = next
			if w == "FROM" && j < len(toks) && isPunct(toks[j], ",") {
				j++
				continue
			}
			break
		}
	}
	return out
}

func parseTableRef(toks []Token, i int) (TableRef, int, bool) {
	if i >= len(toks) || !IsName(toks[i]) {
		return TableRef{}, i, false
	}
	parts := []Token{toks[i]}
	i++
	for i+1 < len(toks) && isPunct(toks[i], ".") && IsName(toks[i+1]) {
		parts = append(parts, toks[i+1])
		i += 2
	}
	last := parts[len(parts)-1]
	ref := TableRef{Name: unquote(last), Quoted: last.Kind == QuotedIdent}
	if len(parts) > 1 {
		schema := parts[len(parts)-2]
		ref.Schema, ref.SchemaQuoted = unquote(schema), schema.Kind == QuotedIdent
	}
	if i < len(toks) && word(toks[i]) == "AS" {
		i++
	}
	if i < len(toks) && IsName(toks[i]) {
		ref.Alias = unquote(toks[i])
		i++
	}
	return ref, i, true
}
