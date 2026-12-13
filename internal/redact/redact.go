// Package redact removes secrets from SQL, Redis and MongoDB commands
// before they are kept in history or the audit log.
package redact

import (
	"regexp"
	"slices"
	"strings"
)

// connPassword finds the password of a connection string or URL query
// signature. Azure SAS's bare sig= is matched only after ? or & so SQL
// comparisons like "WHERE sig = 42" stay intact.
var connPassword = regexp.MustCompile(`(?i)(\b(?:password|pwd|passwd|accountkey|motherduck_token|` + urlSignatures + `)\s*=\s*['"]?|[?&]sig=)([^\s'";&]+)`)

// passwordKey finds the keys of a connection string, URL query or HTTP
// header that hold a secret.
var passwordKey = regexp.MustCompile(`(?i)(?:password|pwd|passwd|accountkey|motherduck_token|` + urlSignatures + `)\s*=|[?&]sig=|bearer\s`)

// urlSignatures are the query parameters that sign a pre-signed URL:
// S3's and Google Cloud Storage's (Azure SAS's sig= is matched with [?&]).
const urlSignatures = `x-amz-signature|x-amz-security-token|x-goog-signature`

// connPasswordHints are fast case-insensitive prefixes checked before running
// connPassword or passwordKey.
var connPasswordHints = []string{"password", "pwd", "passwd", "accountkey", "motherduck_token", "x-amz-", "x-goog-signature", "?sig=", "&sig="}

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
	if strings.EqualFold(firstWord(s), "ACL") {
		s = aclPassword.ReplaceAllString(s, "${1}${2}•••")
	} else if mayContainFold(s, "setuser") {
		if loc := aclSetUser.FindStringIndex(s); loc != nil {
			s = s[:loc[1]] + aclPassword.ReplaceAllString(s[loc[1]:], "${1}${2}•••")
		}
	}
	if strings.Contains(s, "=") && mayContainFold(s, connPasswordHints...) {
		s = connPassword.ReplaceAllString(s, "${1}•••")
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
	if strings.Contains(stmt, "://") {
		for _, m := range urlPassword.FindAllStringSubmatch(stmt, -1) {
			if len([]rune(m[2])) >= 3 {
				msg = hideValue(msg, m[2])
			}
		}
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
	if len(r) < minSecret {
		return strings.ReplaceAll(msg, v, "•••")
	}
	for n := len(r); n >= minSecret; n-- {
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
	values := []string{inner, strings.ReplaceAll(inner, "''", "'"), strings.ReplaceAll(inner, `""`, `"`), unescapeBackslashes(inner)}
	for _, v := range values[1:] {
		// an error may name a connection string's password or a token alone
		for _, m := range connPassword.FindAllStringSubmatch(v, -1) {
			values = append(values, m[2])
		}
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
