// Package redact removes secrets from SQL, Redis and MongoDB commands
// before they are kept in history or the audit log.
package redact

import (
	"regexp"
	"slices"
	"strings"
)

// connPasswordKey finds the key prefix of a connection string password
// or URL query signature. Bare sig= and signature= are matched only after
// ? or & so SQL comparisons like "WHERE sig = 42" stay intact.
var connPasswordKey = regexp.MustCompile(`(?i)(\b(?:password|pwd|passwd|accountkey|motherduck_token|` + urlSignatures + `)\s*=\s*|[?&](?:sig|signature)=)`)

// passwordKey finds the keys of a connection string, URL query or HTTP
// header that hold a secret.
var passwordKey = regexp.MustCompile(`(?i)(?:password|pwd|passwd|accountkey|motherduck_token|` + urlSignatures + `)\s*=|[?&](?:sig|signature)=|bearer\s`)

// urlSignatures are the query parameters that sign a pre-signed URL:
// S3's and Google Cloud Storage's (Azure SAS's sig= and S3/GCS V2's
// signature= are matched with [?&]).
const urlSignatures = `x-amz-signature|x-amz-security-token|x-goog-signature`

// connPasswordHints are fast case-insensitive prefixes checked before running
// connPasswordKey or passwordKey.
var connPasswordHints = []string{"password", "pwd", "passwd", "accountkey", "motherduck_token", "x-amz-", "x-goog-signature", "?sig=", "&sig=", "?signature=", "&signature="}

var bearerToken = regexp.MustCompile(`(?i)(\bbearer\s+)([^\s'",}]+)`)

// authBearerToken matches an unquoted HTTP Authorization: Bearer header so
// unquoted prose such as "the bearer of news" is not redacted.
var authBearerToken = regexp.MustCompile(`(?i)(\bauthorization\s*:\s*bearer\s+)([^\s'",}]+)`)

// urlPassword finds the password of a URL's user information, as in
// postgres://user:password@host. The password runs to the last @ before a
// quote or the end of the line, as it may hold /, @ or spaces unencoded,
// unless what follows the colon is a port: digits then / or a space, as
// in https://host:8080/a@b.
var urlPassword = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.\-]*://[^\s:/@'"]*:)([^\s'"/]*[^\s'"/0-9][^'"\r\n]*|[0-9]+)@`)

// Secrets replaces the secrets of a statement or command with •••,
// for the query history and the audit log.
func Secrets(s string) string {
	if isRedisCredentialCommand(s) {
		s = redactRedisArgs(s)
	} else {
		s = redactSQL(s)
	}
	if mayContainFold(s, "auth") {
		s = redisAuth.ReplaceAllString(s, "${1}•••")
	}
	s = redactRedisSettings(s)
	// In SQL, < and > are operators.
	s = redactACL(s)
	if strings.Contains(s, "=") && mayContainFold(s, connPasswordHints...) {
		s = hideRanges(s, connPasswordSpans(s), "•••")
	}
	if mayContainFold(s, "authorization") && mayContainFold(s, "bearer") {
		s = authBearerToken.ReplaceAllString(s, "${1}•••")
	}
	if !strings.Contains(s, "://") {
		return s
	}
	return urlPassword.ReplaceAllString(s, "${1}•••@")
}

// Error hides in an error the secrets of the statement it is about, which
// a server may quote, as MySQL's syntax errors do, cut off where a lexer
// would not find them; then what Secrets finds.
func Error(msg, stmt string) string {
	if msg == "" {
		return ""
	}
	return Secrets(hideStmtSecrets(msg, stmt))
}

func hideStmtSecrets(msg, stmt string) string {
	if mayContainSQLSecret(stmt) {
		for _, d := range lexDialects {
			_, found := sqlSecrets(stmt, d)
			for _, text := range found {
				for _, v := range secretValues(text) {
					msg = hideValue(msg, v)
				}
			}
		}
	}
	if strings.Contains(stmt, "=") && mayContainFold(stmt, connPasswordHints...) {
		for _, v := range connPasswordValues(stmt) {
			msg = hideValue(msg, v)
		}
	}
	if strings.Contains(stmt, "://") {
		for _, m := range urlPassword.FindAllStringSubmatch(stmt, -1) {
			msg = hideValue(msg, m[2])
		}
	}
	if mayContainFold(stmt, "auth", "acl", "config", "sentinel", "hello", "migrate") {
		for _, secret := range RedisSecrets(lenientRedisArgs(stmt)) {
			msg = hideValue(msg, secret)
		}
	}
	return msg
}

// HideValues hides each secret value (and any embedded connection-string or
// URL password inside it) in msg.
func HideValues(msg string, values []string) string {
	if msg == "" {
		return ""
	}
	for _, v := range values {
		if len([]rune(v)) < 3 {
			continue
		}
		msg = hideValue(msg, v)
		msg = hideStmtSecrets(msg, v)
	}
	return Secrets(msg)
}

// minSecret is the fewest runes of a secret, or of its start, that an
// error is searched for: fewer would hide ordinary words.
const minSecret = 6

// hideValue hides a secret in a message, or the longest start of it the
// message holds, as an error that quotes so many characters of the text
// cuts it off.
func hideValue(msg, v string) string {
	r := []rune(v)
	if len(r) < 3 {
		return msg
	}
	if len(r) < minSecret {
		return strings.ReplaceAll(msg, v, "•••")
	}
	if !strings.Contains(msg, string(r[:minSecret])) {
		return msg
	}
	for n := min(len(r), len(msg)); n >= minSecret; n-- {
		if part := string(r[:n]); strings.Contains(msg, part) {
			return strings.ReplaceAll(msg, part, "•••")
		}
	}
	return msg
}

// secretValues are how a server may write a string token's value: as it
// is written, with doubled quotes undone, and with backslash escapes
// undone. A value too short to tell from other text is left out.
func secretValues(text string) []string {
	if i := strings.IndexAny(text, `'"$`); i >= 0 {
		text = text[i:]
	}
	inner := strings.Trim(text, `'"`)
	if strings.HasPrefix(text, "$") {
		if j := strings.Index(text[1:], "$"); j >= 0 {
			tag := text[:j+2]
			inner = strings.TrimSuffix(strings.TrimPrefix(text, tag), tag)
		}
	}
	values := []string{inner}
	for _, v := range []string{strings.ReplaceAll(inner, "''", "'"), strings.ReplaceAll(inner, `""`, `"`), unescapeBackslashes(inner)} {
		if !slices.Contains(values, v) {
			values = append(values, v)
		}
	}
	for _, v := range values {
		// an error may name a connection string's password or a token alone
		values = append(values, connPasswordValues(v)...)
		for _, m := range bearerToken.FindAllStringSubmatch(v, -1) {
			values = append(values, m[2])
		}
	}
	var out []string
	for _, v := range values {
		if len([]rune(v)) >= 3 && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// unescapeBackslashes undoes MySQL's and ClickHouse's backslash escapes
// by keeping the character each backslash escapes.
func unescapeBackslashes(s string) string {
	var b strings.Builder
	escaped := false
	for _, r := range s {
		if r == '\\' && !escaped {
			escaped = true
			continue
		}
		escaped = false
		b.WriteRune(r)
	}
	return b.String()
}

// carriesPassword reports whether a string holds a connection string's
// password or a token, as 'host=h password=x', 'md:db?motherduck_token=x'
// and 'Bearer x' do.
func carriesPassword(text string) bool {
	return (mayContainFold(text, "bearer") || mayContainFold(text, connPasswordHints...)) &&
		passwordKey.MatchString(text)
}

// scanConnPasswords finds each connection-string password or URL signature
// value in s, calling fn with its [start, end) byte span and the surrounding
// quote byte (0 when unquoted).
func scanConnPasswords(s string, fn func(start, end int, quote byte)) {
	pos := 0
	for _, loc := range connPasswordKey.FindAllStringIndex(s, -1) {
		if loc[0] < pos {
			continue
		}
		i := loc[1]
		if i >= len(s) {
			break
		}
		isQuerySig := s[loc[0]] == '?' || s[loc[0]] == '&'
		if !isQuerySig && (s[i] == '\'' || s[i] == '"') {
			q := s[i]
			start := i + 1
			j := start
			for j < len(s) {
				if s[j] == '\r' || s[j] == '\n' {
					break
				}
				if s[j] == '\\' && j+1 < len(s) && s[j+1] != '\r' && s[j+1] != '\n' {
					j += 2
					continue
				}
				if s[j] == q {
					if j+1 < len(s) && s[j+1] == q {
						j += 2
						continue
					}
					break
				}
				j++
			}
			end := j
			if j < len(s) && s[j] == q {
				pos = j + 1
			} else {
				pos = j
			}
			if end > start {
				fn(start, end, q)
			}
			continue
		}
		j := i
		for j < len(s) && !isConnValueStop(s[j]) {
			j++
		}
		pos = j
		if j > i {
			fn(i, j, 0)
		}
	}
}

func isConnValueStop(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\r', '\f', '\v', '\'', '"', ';', '&':
		return true
	}
	return false
}

func connPasswordSpans(s string) []secretRange {
	var ranges []secretRange
	scanConnPasswords(s, func(start, end int, _ byte) {
		ranges = append(ranges, secretRange{start, end})
	})
	return ranges
}

func connPasswordValues(s string) []string {
	var vals []string
	scanConnPasswords(s, func(start, end int, quote byte) {
		raw := s[start:end]
		vals = append(vals, raw)
		switch quote {
		case '\'':
			vals = append(vals, strings.ReplaceAll(raw, "''", "'"), unescapeBackslashes(raw))
		case '"':
			vals = append(vals, strings.ReplaceAll(raw, `""`, `"`), unescapeBackslashes(raw))
		}
	})
	return vals
}
