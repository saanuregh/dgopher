package cloudstorage

import (
	"slices"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/sqltext"
)

// urlSchemes are the schemes DuckDB reads remotely.
var urlSchemes = []string{"s3", "s3a", "s3n", "gs", "gcs", "r2", "az", "azure", "abfss", "http", "https"}

// IsURL reports whether s names a remote file DuckDB reads, rather than a
// local path.
func IsURL(s string) bool {
	i := strings.Index(s, "://")
	return i > 0 && slices.Contains(urlSchemes, strings.ToLower(s[:i]))
}

// Scheme is the URL's scheme in lower case, empty for a local path.
func Scheme(url string) string {
	if !IsURL(url) {
		return ""
	}
	return strings.ToLower(url[:strings.Index(url, "://")])
}

// Service is url's scheme folded to the one DuckDB treats it as ("s3a"
// reads as "s3"), empty for a local path.
func Service(url string) string { return canonicalScheme(Scheme(url)) }

// canonicalScheme folds the schemes DuckDB treats as one service together.
func canonicalScheme(scheme string) string {
	switch scheme {
	case "gcs":
		return "gs"
	case "s3a", "s3n":
		return "s3"
	}
	return scheme
}

// WithoutQuery drops the query string and fragment, where pre-signed URLs
// carry their signatures, so they are not saved in Recent.
func WithoutQuery(url string) string {
	if i := strings.IndexAny(url, "?#"); i >= 0 {
		return url[:i]
	}
	return url
}

// DisplayName is the URL's last path segment, a tab's title.
func DisplayName(url string) string {
	rest := WithoutQuery(url)
	if i := strings.Index(rest, "://"); i >= 0 {
		rest = rest[i+3:]
	}
	segments := strings.Split(rest, "/")
	for i := len(segments) - 1; i >= 0; i-- {
		if segments[i] != "" {
			return segments[i]
		}
	}
	return url
}

// readString decodes the string literal at toks[i], merging any following
// String tokens separated only by whitespace or comments containing a
// newline (SQL string literal continuation), and returns the decoded value
// and the index of the last String token consumed.
func readString(toks []sqltext.Token, i int, d sqltext.Dialect) (string, int) {
	s := sqltext.DecodeQuoted(toks[i].Text, d)
	var b strings.Builder
	merged := false
	last := i
	for {
		sawNewline := false
		j := last + 1
		for j < len(toks) && (toks[j].Kind == sqltext.Whitespace || toks[j].Kind == sqltext.Comment) {
			if strings.ContainsAny(toks[j].Text, "\n\r") {
				sawNewline = true
			}
			j++
		}
		if !sawNewline || j >= len(toks) || toks[j].Kind != sqltext.String {
			break
		}
		if !merged {
			b.WriteString(s)
			merged = true
		}
		b.WriteString(sqltext.DecodeQuoted(toks[j].Text, d))
		last = j
	}
	if merged {
		return b.String(), last
	}
	return s, last
}

// URLsIn returns the string literals of sql that are storage URLs, in
// order and without repeats. Reading tokens keeps comments and quoted
// names out.
func URLsIn(e db.Engine, sql string) []string {
	d := db.LexDialect(e)
	toks := sqltext.Tokenize(sql, d)
	var urls []string
	for i := 0; i < len(toks); i++ {
		if toks[i].Kind != sqltext.String {
			continue
		}
		var s string
		s, i = readString(toks, i, d)
		if IsURL(s) && !slices.Contains(urls, s) {
			urls = append(urls, s)
		}
	}
	return urls
}

// WriteTargets returns the URLs that COPY … TO and EXPORT DATABASE
// statements in sql write, in order and without repeats. A TO inside the
// COPY's parenthesised query is not the target; EXPORT DATABASE writes
// under the first string after it, whatever options follow.
func WriteTargets(e db.Engine, sql string) []string {
	d := db.LexDialect(e)
	toks := sqltext.Tokenize(sql, d)
	var urls []string
	add := func(i int) int {
		if toks[i].Kind != sqltext.String {
			return i
		}
		s, last := readString(toks, i, d)
		if IsURL(s) && !slices.Contains(urls, s) {
			urls = append(urls, s)
		}
		return last
	}
	inCopy, afterTo, depth := false, false, 0
	// prev is the word of the token before, "" for another token, and
	// "EXPORT DATABASE" after those two words. prevText is its raw text,
	// so a table named "to" after COPY or "." is not mistaken for the TO
	// keyword.
	prev, prevText := "", ""
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.Kind == sqltext.Whitespace || t.Kind == sqltext.Comment {
			continue
		}
		word := ""
		if t.Kind == sqltext.Keyword || t.Kind == sqltext.Identifier {
			word = strings.ToUpper(t.Text)
		}
		before, beforeText := prev, prevText
		prev, prevText = word, t.Text
		if before == "EXPORT" && word == "DATABASE" {
			prev = "EXPORT DATABASE"
		}
		switch {
		case t.Text == ";":
			inCopy, afterTo, depth = false, false, 0
		case before == "EXPORT DATABASE":
			i = add(i)
		case afterTo:
			afterTo = false
			i = add(i)
			inCopy = false
		case word == "COPY" && !inCopy:
			inCopy, depth = true, 0
		case !inCopy:
		case t.Text == "(":
			depth++
		case t.Text == ")":
			depth--
		case word == "TO" && depth == 0 && before != "COPY" && beforeText != ".":
			afterTo = true
		}
	}
	return urls
}
