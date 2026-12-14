package chat

import (
	"slices"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/sqltext"
)

// fileReader is how a statement reads files or URLs, "" when it does not
// that the chat knows of: a call of one of the engine's functions reading
// the server's files or fetching URLs, which the chat's agent is not to
// read through, by its name quoted or not; or, on an engine that reads a
// file named wherever a table goes, as DuckDB, a string or a quoted name
// that looks like a file's or a URL's, wherever it is.
func fileReader(engine db.Engine, sql string) string {
	var readers []string
	namesFiles := false
	if r, ok := db.SQL(engine); ok {
		readers, namesFiles = r.FileReadingFunctions(), r.FileNamesInStrings()
	}
	if len(readers) == 0 && !namesFiles {
		return ""
	}
	d := db.LexDialect(engine)
	for _, raw := range sqltext.TokenizeExecutable(sql, d) {
		if how := fileReaderTokens(raw, d, readers, namesFiles); how != "" {
			return how
		}
	}
	return ""
}

func fileReaderTokens(raw []sqltext.Token, d sqltext.Dialect, readers []string, namesFiles bool) string {
	var toks []sqltext.Token
	uescape := false
	for _, t := range raw {
		if t.Kind == sqltext.Whitespace || t.Kind == sqltext.Comment {
			continue
		}
		if isWord(t, "UESCAPE") {
			uescape = true
		}
		toks = append(toks, t)
	}
	for i, t := range toks {
		open := i + 1
		if open < len(toks) && isWord(toks[open], "UESCAPE") {
			open += 2
		}
		hasOpen := open < len(toks) && toks[open].Kind == sqltext.Punct && toks[open].Text == "("
		hasCall := hasOpen || isMemberCall(toks, open)
		switch t.Kind {
		case sqltext.Identifier, sqltext.Keyword:
			if name := strings.ToLower(t.Text); hasCall && slices.Contains(readers, name) {
				return name
			}
		case sqltext.QuotedIdent:
			if hasCall {
				if uescape && isUnicodeQuoted(t) {
					return t.Text
				}
				if name := strings.ToLower(sqltext.DecodeQuoted(t.Text, d)); slices.Contains(readers, name) {
					return name
				}
			}
		}
		if namesFiles && (t.Kind == sqltext.String || t.Kind == sqltext.QuotedIdent) {
			if uescape && isUnicodeQuoted(t) {
				return "a file or URL named as " + t.Text
			}
			if looksLikeFile(strings.ToLower(sqltext.DecodeQuoted(t.Text, d))) {
				return "a file or URL named as " + t.Text
			}
		}
	}
	return ""
}

// isMemberCall reports whether toks[dot:] begins a package or type member
// call, ".member(", as Oracle's UTL_HTTP.REQUEST(...) or "UTL_HTTP"."REQUEST"(...).
func isMemberCall(toks []sqltext.Token, dot int) bool {
	if dot+2 >= len(toks) || toks[dot].Kind != sqltext.Punct || toks[dot].Text != "." {
		return false
	}
	switch toks[dot+1].Kind {
	case sqltext.Identifier, sqltext.Keyword, sqltext.QuotedIdent:
	default:
		return false
	}
	open := dot + 2
	if open < len(toks) && isWord(toks[open], "UESCAPE") {
		open += 2
	}
	return open < len(toks) && toks[open].Kind == sqltext.Punct && toks[open].Text == "("
}

func isWord(t sqltext.Token, want string) bool {
	return (t.Kind == sqltext.Keyword || t.Kind == sqltext.Identifier) && strings.EqualFold(t.Text, want)
}

func isUnicodeQuoted(t sqltext.Token) bool {
	return (t.Kind == sqltext.QuotedIdent || t.Kind == sqltext.String) &&
		len(t.Text) > 1 && (t.Text[0] == 'U' || t.Text[0] == 'u') && t.Text[1] == '&'
}

// fileExtensions are those of the files DuckDB reads as tables.
var fileExtensions = []string{".csv", ".tsv", ".txt", ".parquet", ".json", ".jsonl", ".ndjson", ".ldjson", ".jsonlines", ".db",
	".duckdb", ".sqlite", ".sqlite3", ".xlsx", ".arrow", ".avro", ".gz", ".zst"}

// looksLikeFile reports whether a name is a path, a URL or a data file's.
func looksLikeFile(s string) bool {
	if strings.ContainsAny(s, "/\\") || strings.Contains(s, "://") || strings.HasPrefix(s, "~") {
		return true
	}
	return slices.ContainsFunc(fileExtensions, func(ext string) bool { return strings.HasSuffix(s, ext) })
}
