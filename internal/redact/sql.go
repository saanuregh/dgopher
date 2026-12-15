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

// sqlAlwaysHints and sqlFuncHints index lowercase ASCII secret triggers by
// their first byte for the single-pass fast path in mayContainSQLSecret.
// Every word in credentialProcedures and credentialFunctions is registered
// in init so new entries cannot drift out of sync.
var (
	sqlAlwaysHints [256][]string
	sqlFuncHints   [256][]string
)

func init() {
	always := []string{
		// secretWord keywords & suffixes (password covers *_password,
		// secret covers *_secret, token covers *_token and motherduck_token).
		"password", "secret", "token", "access_key", "account_key", "connection_string", "extra_http_headers",
		// IDENTIFIED BY / REPLACE
		"identified",
		// carriesPassword bearer token
		"bearer",
	}
	for _, w := range connPasswordHints {
		if !slices.ContainsFunc(always, func(a string) bool { return strings.Contains(w, a) }) {
			always = append(always, w)
		}
	}
	for _, w := range always {
		sqlAlwaysHints[w[0]] = append(sqlAlwaysHints[w[0]], w)
	}
	for proc := range credentialProcedures {
		sqlAlwaysHints[proc[0]] = append(sqlAlwaysHints[proc[0]], proc)
	}
	for fn := range credentialFunctions {
		sqlFuncHints[fn[0]] = append(sqlFuncHints[fn[0]], fn)
	}
}

// mayContainSQLSecret reports whether s could contain any token that
// sqlSecrets would redact in any dialect. When it returns false,
// sqlSecrets is guaranteed to return no ranges and no found secrets.
func mayContainSQLSecret(s string) bool {
	if len(s) < 2 {
		return false
	}
	hasParen := strings.IndexByte(s, '(') >= 0
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b >= 0x80 {
			// The 4 Unicode code points whose case-folding reaches ASCII:
			// İ (U+0130: c4 b0), ı (U+0131: c4 b1), ſ (U+017F: c5 bf), K (U+212A: e2 84 aa).
			if b == 0xc4 && i+1 < len(s) && (s[i+1] == 0xb0 || s[i+1] == 0xb1) ||
				b == 0xc5 && i+1 < len(s) && s[i+1] == 0xbf ||
				b == 0xe2 && i+2 < len(s) && s[i+1] == 0x84 && s[i+2] == 0xaa {
				return true
			}
			continue
		}
		lb := asciiLower(b)
		if hits := sqlAlwaysHints[lb]; len(hits) > 0 && matchAnyFoldAt(s, i, hits) {
			return true
		}
		if hasParen {
			if hits := sqlFuncHints[lb]; len(hits) > 0 && matchAnyFoldAt(s, i, hits) {
				return true
			}
		}
	}
	return false
}

func matchAnyFoldAt(s string, i int, words []string) bool {
	rem := len(s) - i
	if rem < 2 {
		return false
	}
	b1 := asciiLower(s[i+1])
	for _, w := range words {
		if len(w) <= rem && b1 == w[1] && asciiEqualFold(s[i:i+len(w)], w) {
			return true
		}
	}
	return false
}

// redactSQL cuts the union of the secrets every lexer finds in the
// original text, so a string one lexer ends early is still cut whole.
func redactSQL(s string) string {
	if !mayContainSQLSecret(s) {
		return s
	}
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
	state, identified, identifiedWith := idle, false, false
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
			inCall, identified, identifiedWith = false, false, false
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
			identified, identifiedWith = true, false
		case word == "WITH" && identified:
			identifiedWith = true
		case word == "AS" && identifiedWith:
			state = wantSecret
			identifiedWith = false
		case (word == "BY" || word == "REPLACE") && identified:
			state = wantSecret
			bare = word == "BY" && prevWord == "IDENTIFIED" || word == "REPLACE" && wasSecret
			identifiedWith = false
		default:
			state = idle
		}
		prevIdent = ""
		if t.Kind == sqltext.Identifier || t.Kind == sqltext.Keyword {
			prevIdent = t.Text
		}
		lastWord = word
	}
	if mapDepth > 0 {
		if hasMapValue {
			found = append(found, s[mapValue.Start:mapValue.End])
		}
		ranges = append(ranges, secretRange{mapStart, len(s)})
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
	case "PASSWORD", "SECRET", "TOKEN", "SESSION_TOKEN", "ACCOUNT_KEY", "CONNECTION_STRING", "EXTRA_HTTP_HEADERS":
		return true
	}
	for _, suffix := range []string{"_PASSWORD", "_SECRET", "_TOKEN", "ACCESS_KEY"} {
		if strings.HasSuffix(w, suffix) {
			return true
		}
	}
	return false
}
