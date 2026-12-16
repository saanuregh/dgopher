package sqltext

import "strings"

// ParamKind distinguishes the parameter syntaxes Params recognises.
type ParamKind int

const (
	ParamNamed ParamKind = iota // :name
	ParamVar                    // ${name}
	ParamTyped                  // {name:Type}, ClickHouse only
)

// Parameter is a parameter reference; Start and End are byte offsets within the statement.
type Parameter struct {
	Name       string
	Start, End int
	Kind       ParamKind
	Type       string // the type of a ParamTyped
	Sigil      rune   // ':', or '@' or '$' in SQLite, for a ParamNamed
}

// Params finds :name and ${name} outside strings, comments, quoted identifiers
// and dollar quotes; also {name:Type} in ClickHouse, and @name and $name in
// SQLite; in Oracle :1 too. A ':' inside a subscript's [ ] is an array
// slice, but not inside ARRAY[ ] or a list's [ ]; in MySQL and ClickHouse
// a ':' directly after a name (such as {id:UInt32}) is part of it, as in
// T-SQL, where it ends a label. An Oracle CREATE has no :name
// parameter: DDL takes no bind variables, and a trigger's :new and :old
// name its rows.
func Params(stmt string, d Dialect) []Parameter {
	toks := Tokenize(stmt, d)
	var out []Parameter
	ddl := false
	if d == Oracle {
		for _, t := range toks {
			if t.Significant() {
				ddl = isWord(t, "CREATE")
				break
			}
		}
	}
	// slices holds, per open '[', whether it is a subscript, where a ':'
	// is a slice, not an array's or a list's elements.
	var slices []bool
	var prev, last Token
	skipUntil := 0
	for i, t := range toks {
		if t.Significant() {
			prev, last = last, t
		}
		if t.Start < skipUntil {
			continue
		}
		switch {
		case isPunct(t, "["):
			slices = append(slices, subscripted(prev) && word(prev) != "ARRAY")
		case isPunct(t, "]"):
			if len(slices) > 0 {
				slices = slices[:len(slices)-1]
			}
		case t.Text == "$" && i+1 < len(toks) && isPunct(toks[i+1], "{") && toks[i+1].Start == t.End:
			if p, ok := varParam(toks[i+2:], stmt, t.Start, toks[i+1].End); ok {
				out = append(out, p)
				skipUntil = p.End
			}
		case d == ClickHouse && isPunct(t, "{"):
			if p, ok := typedParam(toks[i+1:], stmt, t.Start); ok {
				out = append(out, p)
				skipUntil = p.End
			}
		case d == SQLite && (t.Text == "@" || t.Text == "$") && i+1 < len(toks) &&
			(toks[i+1].Kind == Identifier || toks[i+1].Kind == Keyword) && !gluedToName(toks, i):
			n := toks[i+1]
			out = append(out, Parameter{Name: n.Text, Start: t.Start, End: n.End, Kind: ParamNamed, Sigil: rune(stmt[t.Start])})
			skipUntil = n.End
		case t.Kind == Param && stmt[t.Start] == ':' && (len(slices) == 0 || !slices[len(slices)-1]) && !ddl:
			if (d == MySQL || d == ClickHouse || d == TSQL) && i > 0 && toks[i-1].End == t.Start &&
				(toks[i-1].Kind == Identifier || toks[i-1].Kind == Keyword || toks[i-1].Kind == QuotedIdent) {
				continue
			}
			end := t.Start + 1
			for end < t.End && isASCIIName(stmt[end], end > t.Start+1) {
				end++
			}
			// Oracle names a bind by a number too, as :1.
			if d == Oracle && end == t.Start+1 {
				for end < t.End && isDigit(stmt[end]) {
					end++
				}
			}
			if end > t.Start+1 {
				out = append(out, Parameter{Name: stmt[t.Start+1 : end], Start: t.Start, End: end, Kind: ParamNamed, Sigil: ':'})
			}
		}
	}
	return out
}

// varParam reads name} from the tokens after "${" at start, bounded to one
// line without crossing quotes, comments, dollar-quotes, nested braces or
// statement boundaries.
func varParam(toks []Token, stmt string, start, nameStart int) (Parameter, bool) {
	for _, tk := range toks {
		switch {
		case isPunct(tk, "}"):
			name := stmt[nameStart:tk.Start]
			if strings.TrimSpace(name) == "" {
				return Parameter{}, false
			}
			return Parameter{Name: name, Start: start, End: tk.End, Kind: ParamVar}, true
		case isPunct(tk, "{"), isPunct(tk, ";"),
			tk.Kind == String, tk.Kind == QuotedIdent, tk.Kind == Comment:
			return Parameter{}, false
		case tk.Kind == Whitespace && strings.ContainsAny(tk.Text, "\r\n"):
			return Parameter{}, false
		case strings.ContainsAny(tk.Text, "'\"`"):
			return Parameter{}, false
		case tk.Text == "$" && strings.HasPrefix(stmt[tk.Start:], "$$"):
			return Parameter{}, false
		}
	}
	return Parameter{}, false
}

// typedParam reads name:Type} from the tokens after a ClickHouse '{' at start.
func typedParam(toks []Token, stmt string, start int) (Parameter, bool) {
	k := 0
	skipSpace := func() {
		for k < len(toks) && toks[k].Kind == Whitespace {
			k++
		}
	}
	skipSpace()
	if k >= len(toks) || (toks[k].Kind != Identifier && toks[k].Kind != Keyword) {
		return Parameter{}, false
	}
	name := toks[k].Text
	k++
	skipSpace()
	if k >= len(toks) {
		return Parameter{}, false
	}
	var typeStart int
	switch t := toks[k]; {
	case t.Text == ":":
		k++
		skipSpace()
		if k >= len(toks) {
			return Parameter{}, false
		}
		typeStart = toks[k].Start
	case t.Kind == Param && stmt[t.Start] == ':':
		// The lexer reads ":UInt32" as one :name token.
		typeStart = t.Start + 1
		k++
	default:
		return Parameter{}, false
	}
	depth := 0
	for ; k < len(toks); k++ {
		t := toks[k]
		switch {
		case isPunct(t, "("):
			depth++
		case isPunct(t, ")"):
			depth--
		case isPunct(t, "}") && depth == 0:
			typ := strings.TrimSpace(stmt[typeStart:t.Start])
			if typ == "" {
				return Parameter{}, false
			}
			return Parameter{Name: name, Type: typ, Start: start, End: t.End, Kind: ParamTyped}, true
		case isPunct(t, "{"), isPunct(t, ";"), t.Kind == Comment:
			return Parameter{}, false
		}
		if depth < 0 {
			return Parameter{}, false
		}
	}
	return Parameter{}, false
}

// gluedToName reports whether toks[i] starts right where a name ends.
func gluedToName(toks []Token, i int) bool {
	if i == 0 || toks[i-1].End != toks[i].Start {
		return false
	}
	switch toks[i-1].Kind {
	case Identifier, Keyword, QuotedIdent, Number:
		return true
	}
	return false
}

func isASCIIName(c byte, allowDigit bool) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (allowDigit && isDigit(c))
}
