package redact

import (
	"slices"
	"strings"

	"dgopher/internal/sqltext"
)

// credentialFunctions take credentials among their arguments: their
// strings are redacted whole.
var credentialFunctions = map[string]bool{
	"dblink": true, "dblink_connect": true, "dblink_connect_u": true, "dblink_exec": true, "dblink_open": true,
	"mysql": true, "postgresql": true, "mongodb": true, "redis": true, "remote": true, "remotesecure": true,
	"s3": true, "s3cluster": true, "gcs": true, "azureblobstorage": true, "azureblobstoragecluster": true,
	"url": true, "deltalake": true, "iceberg": true, "hudi": true,
	"materializedpostgresql": true, "materializedmysql": true, "s3queue": true, "azurequeue": true,
	"icebergs3": true, "icebergazure": true, "iceberghdfs": true, "icebergs3cluster": true,
	"deltalakecluster": true, "hudicluster": true, "externaldistributed": true, "odbc": true, "jdbc": true,
}

// credentialProcedures are SQL Server's procedures that take a password
// among their arguments: the strings after one are cut, to the end of the
// statement.
var credentialProcedures = map[string]bool{
	"sp_addlinkedsrvlogin": true, "sp_password": true, "sp_addlogin": true, "sp_setapprole": true,
	"sp_addapprole": true, "sp_change_users_login": true,
}

// lexDialects are the lexers whose secrets are all redacted: callers do
// not know the engine, and each reads strings its own way (PostgreSQL's
// dollar quotes, MySQL's and ClickHouse's backslash escapes, Oracle's
// q'[…]' quotes).
var lexDialects = []sqltext.Dialect{sqltext.Postgres, sqltext.MySQL, sqltext.ClickHouse, sqltext.Oracle}

// redactSQL cuts the union of the secrets every lexer finds in the
// original text, so a string one lexer ends early is still cut whole.
func redactSQL(s string) string {
	var ranges []secretRange
	for _, d := range lexDialects {
		r, _ := sqlSecrets(s, d)
		ranges = append(ranges, r...)
	}
	return hideRanges(s, ranges, "'•••'")
}

// secretRange is a secret's bytes [start, end) in a text.
type secretRange struct{ start, end int }

// hideRanges replaces each union of overlapping ranges of s with mask, so
// a range inside another never leaves part of the outer one shown.
func hideRanges(s string, ranges []secretRange, mask string) string {
	if len(ranges) == 0 {
		return s
	}
	slices.SortFunc(ranges, func(a, b secretRange) int { return a.start - b.start })
	var b strings.Builder
	last := 0
	for i := 0; i < len(ranges); {
		start, end := ranges[i].start, ranges[i].end
		for i++; i < len(ranges) && ranges[i].start < end; i++ {
			end = max(end, ranges[i].end)
		}
		b.WriteString(s[last:start])
		b.WriteString(mask)
		last = end
	}
	b.WriteString(s[last:])
	return b.String()
}

// sqlSecrets finds, as one lexer reads them, the strings that carry
// passwords: after PASSWORD (PASSWORD FOR 'u' = 'x' included) or
// IDENTIFIED … BY, the strings among the arguments of credentialFunctions,
// Oracle's bare-word password right after IDENTIFIED BY, and after the
// REPLACE that follows it,
// and the MAP {…} after a word such as EXTRA_HTTP_HEADERS. It reads the
// tokens, so a string that only mentions a password stays. found are the
// tokens cut that are secrets for certain, as written.
func sqlSecrets(s string, d sqltext.Dialect) (ranges []secretRange, found []string) {
	toks := sqltext.Tokenize(s, d)
	// known is a secret for certain: a password, not any argument of a
	// function that takes credentials among others.
	cut := func(t sqltext.Token, known bool) {
		ranges = append(ranges, secretRange{t.Start, t.End})
		if known {
			found = append(found, s[t.Start:t.End])
		}
	}
	const (
		idle = iota
		wantSecret
		wantEquals // after PASSWORD FOR: the user, then =
	)
	state, identified := idle, false
	// bare: the token may be a bare-word password, as right after
	// IDENTIFIED BY, or after the REPLACE that follows that password;
	// afterSecret: the last token was that password.
	bare, afterSecret, lastWord := false, false, ""
	depth, inFunc := 0, false
	inCall := false // the arguments of a credentialProcedures call
	prevIdent := ""
	// A secret MAP {…} is cut whole; its values, not its keys, are found.
	mapDepth, mapStart := 0, 0
	var mapValue sqltext.Token
	hasMapValue := false
	for i, t := range toks {
		switch t.Kind {
		case sqltext.Whitespace, sqltext.Comment:
			continue
		}
		wasBare, wasSecret, prevWord := bare, afterSecret, lastWord
		bare, afterSecret, lastWord = false, false, ""
		if mapDepth > 0 {
			switch {
			case t.Kind == sqltext.String:
				if hasMapValue {
					found = append(found, s[mapValue.Start:mapValue.End])
				}
				mapValue, hasMapValue = t, true
			case t.Text == ":":
				hasMapValue = false // the string before : is a key
			case t.Text == "{":
				mapDepth++
			case t.Text == "}":
				if mapDepth--; mapDepth == 0 {
					if hasMapValue {
						found = append(found, s[mapValue.Start:mapValue.End])
					}
					ranges = append(ranges, secretRange{mapStart, t.End})
					state = idle
				}
			}
			continue
		}
		switch t.Kind {
		case sqltext.String, sqltext.QuotedIdent:
			if (inFunc || inCall) && t.Kind == sqltext.String || state == wantSecret || t.Kind == sqltext.String && carriesPassword(t.Text) {
				cut(t, state == wantSecret || inCall || carriesPassword(t.Text))
				if state == wantSecret {
					state, afterSecret = idle, wasBare
				}
			}
			prevIdent = ""
			continue
		}
		word := strings.ToUpper(t.Text)
		if wasBare && state == wantSecret && (t.Kind == sqltext.Identifier || t.Kind == sqltext.Keyword) && !keywordAfterBy(toks, i) {
			if word == "VALUES" || prefixesString(toks, i) {
				bare = true // the secret is the string that follows
			} else {
				cut(t, true)
				state, afterSecret = idle, true
			}
			continue
		}
		switch {
		case word == ";":
			inCall = false
		case t.Kind == sqltext.Identifier || t.Kind == sqltext.Keyword:
			inCall = inCall || credentialProcedures[strings.ToLower(t.Text)]
		}
		if word == "{" && state == wantSecret {
			mapDepth, mapStart, hasMapValue = 1, t.Start, false
			continue
		}
		switch {
		case word == "(" && credentialFunctions[strings.ToLower(prevIdent)] && !inFunc:
			inFunc, depth = true, 1
		case word == "(" && inFunc:
			depth++
		case word == ")" && inFunc:
			if depth--; depth == 0 {
				inFunc = false
			}
		}
		switch {
		case secretWord(word):
			state = wantSecret
		case word == "FOR" && state == wantSecret:
			state = wantEquals
		case word == "=" && (state == wantEquals || state == wantSecret):
			state = wantSecret
		case state == wantEquals:
			// the user and host before =
		case state == wantSecret && (word == "(" || word == "U" || word == "E" || word == "N" || word == "&" || word == "MAP"):
			// PASSWORD('x'), U&'x', E'x', MAP {…}: the secret is what follows
		case word == "IDENTIFIED":
			identified = true
		case (word == "BY" || word == "REPLACE") && identified:
			state = wantSecret
			bare = word == "BY" && prevWord == "IDENTIFIED" || word == "REPLACE" && wasSecret
		default:
			state = idle
		}
		prevIdent = ""
		if t.Kind == sqltext.Identifier || t.Kind == sqltext.Keyword {
			prevIdent = t.Text
		}
		lastWord = word
	}
	return ranges, found
}

// keywordAfterBy reports a word at toks[i], after IDENTIFIED BY, that is
// no password: MySQL's RANDOM PASSWORD and PASSWORD 'hash', whose hash
// PASSWORD makes a secret, and Oracle's EXTERNAL STORE.
func keywordAfterBy(toks []sqltext.Token, i int) bool {
	var next sqltext.Token
	for _, t := range toks[i+1:] {
		if t.Kind != sqltext.Whitespace && t.Kind != sqltext.Comment {
			next = t
			break
		}
	}
	switch strings.ToUpper(toks[i].Text) {
	case "RANDOM":
		return strings.EqualFold(next.Text, "PASSWORD")
	case "PASSWORD":
		return next.Kind == sqltext.String
	case "EXTERNAL":
		return strings.EqualFold(next.Text, "STORE")
	}
	return false
}

// prefixesString reports a word written against the string or & after
// it, as the E of E'x', the q of q'[x]' a lexer other than Oracle's
// reads, and the U of U&'x'.
func prefixesString(toks []sqltext.Token, i int) bool {
	if i+1 >= len(toks) || toks[i+1].Start != toks[i].End {
		return false
	}
	return toks[i+1].Kind == sqltext.String || toks[i+1].Text == "&"
}

// secretWord reports whether a keyword introduces a secret, as
// PASSWORD, SECRET, MySQL's SOURCE_PASSWORD, or DuckDB's CONNECTION_STRING
// and EXTRA_HTTP_HEADERS.
func secretWord(w string) bool {
	switch w {
	case "PASSWORD", "SECRET", "TOKEN", "SESSION_TOKEN", "CONNECTION_STRING", "EXTRA_HTTP_HEADERS":
		return true
	}
	for _, suffix := range []string{"_PASSWORD", "_SECRET", "_TOKEN", "ACCESS_KEY"} {
		if strings.HasSuffix(w, suffix) {
			return true
		}
	}
	return false
}
