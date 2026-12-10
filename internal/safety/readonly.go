package safety

import (
	"strings"

	"dgopher/internal/sqltext"
)

// disablesReadOnly reports whether a statement could turn the session's
// read-only mode off: SET and BEGIN … READ WRITE, set_config(), the
// settings that hold the mode, DuckDB's access_mode among them, and an
// ATTACH's READ_WRITE. It reads the tokens, so that comments and spacing
// between the words hide nothing, under every quoting rule the session
// could be in, as the classifier does.
func disablesReadOnly(sql string, d sqltext.Dialect) bool {
	for _, toks := range sqltext.TokenizeExecutable(sql, d) {
		if tokensDisableReadOnly(toks, d) {
			return true
		}
	}
	return false
}

// tokensDisableReadOnly is disablesReadOnly of one quoting rule's tokens.
func tokensDisableReadOnly(toks []sqltext.Token, d sqltext.Dialect) bool {
	var words []string
	for _, t := range toks {
		switch t.Kind {
		case sqltext.Whitespace, sqltext.Comment:
			continue
		case sqltext.String, sqltext.QuotedIdent:
			words = append(words, strings.ToLower(sqltext.DecodeQuoted(t.Text, d)))
		default:
			words = append(words, strings.ToLower(t.Text))
		}
	}
	for i, w := range words {
		switch {
		// A custom escape character is not decoded: the name could be anything.
		case w == "uescape",
			strings.Contains(w, "read_only"), strings.Contains(w, "readonly"), strings.Contains(w, "query_only"),
			strings.Contains(w, "access_mode"), strings.Contains(w, "read_write"),
			w == "set_config", w == "read" && i+1 < len(words) && words[i+1] == "write":
			return true
		}
	}
	return false
}
