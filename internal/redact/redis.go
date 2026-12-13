package redact

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// redisAuth finds AUTH [user] password.
var redisAuth = regexp.MustCompile(`(?i)^(\s*auth\s+)(.*)$`)

// aclPassword finds ACL SETUSER's >password, <password (which removes
// one) and #hash rules.
var aclPassword = regexp.MustCompile(`([\s'"])([` + aclSecretPrefixes + `])[^\s'"]+`)

var aclSetUser = regexp.MustCompile(`(?i)\bacl\s+setuser\b`)

// firstWord returns the first whitespace-delimited field of s without
// allocating a slice of all fields (matching strings.Fields(s)[0]).
func firstWord(s string) string {
	s = strings.TrimLeftFunc(s, unicode.IsSpace)
	if i := strings.IndexFunc(s, unicode.IsSpace); i >= 0 {
		return s[:i]
	}
	return s
}

func isRedisCredentialCommand(s string) bool {
	w := firstWord(s)
	return strings.EqualFold(w, "MIGRATE") || strings.EqualFold(w, "HELLO")
}

// redactRedisArgs hides what follows AUTH (one argument) and AUTH2 (two),
// as MIGRATE and HELLO take them.
func redactRedisArgs(s string) string {
	f := strings.Fields(s)
	for i := 0; i < len(f); i++ {
		n := 0
		switch strings.ToUpper(f[i]) {
		case "AUTH":
			n = 1
			if strings.EqualFold(f[0], "HELLO") {
				n = 2 // HELLO … AUTH user password
			}
		case "AUTH2":
			n = 2
		}
		for k := 1; k <= n && i+k < len(f); k++ {
			f[i+k] = "•••"
		}
		i += n
	}
	return strings.Join(f, " ")
}

// redisSettingCommands are the Redis commands that take settings as
// name and value pairs, the argument the pairs start at, and the settings
// whose values are secrets. Redis reads them from arguments and Secrets
// from text.
var redisSettingCommands = map[string]struct {
	firstPair int
	secrets   map[string]bool
}{
	// CONFIG SET parameter value …
	"CONFIG": {2, map[string]bool{
		"requirepass": true, "masterauth": true, "masteruser": true,
		"tls-key-file-pass": true, "tls-client-key-file-pass": true,
	}},
	// SENTINEL SET master option value … and SENTINEL CONFIG SET
	// parameter value …
	"SENTINEL": {3, map[string]bool{"auth-pass": true, "sentinel-pass": true}},
}

// aclSecretPrefixes start the ACL SETUSER rules that hold a password or
// its hash.
const aclSecretPrefixes = "<>#"

// secretSettingValues are the indexes of the values of secret settings
// among a command's arguments. step is 2 to read the pairs as the server
// does, or 1 to find a secret setting at any argument, as in a text that
// may be cut or garbled.
func secretSettingValues(args []string, step int) []int {
	if len(args) == 0 {
		return nil
	}
	command, ok := redisSettingCommands[strings.ToUpper(args[0])]
	if !ok {
		return nil
	}
	var values []int
	for i := command.firstPair; i+1 < len(args); {
		if command.secrets[strings.ToLower(args[i])] {
			values = append(values, i+1)
			i += 2
		} else {
			i += step
		}
	}
	return values
}

// redisSettingCommand finds where a CONFIG SET, SENTINEL SET or SENTINEL
// CONFIG SET may start.
var redisSettingCommand = regexp.MustCompile(`(?i)\b(?:config|sentinel)\s+(?:\S+\s+)?set\b`)

// redactRedisSettings hides the values of secret settings in each CONFIG
// SET, SENTINEL SET and SENTINEL CONFIG SET of a text, wherever it starts,
// as an error may quote one. Its pairs follow SET. A setting's name counts
// only unquoted, as `UPDATE config SET name = 'requirepass'` is SQL.
// Scripts, as EVAL's, are not read: a CONFIG SET inside one stays.
func redactRedisSettings(s string) string {
	if !mayContainFold(s, "config", "sentinel") {
		return s
	}
	var starts []int
	for _, loc := range redisSettingCommand.FindAllStringIndex(s, -1) {
		starts = append(starts, loc[0])
	}
	var hidden []secretRange
	for len(starts) > 0 {
		var fields []secretRange
		fields, starts = redisCommandFields(s, starts)
		args := make([]string, len(fields))
		for i, f := range fields {
			args[i] = s[f.start:f.end]
		}
		command, ok := redisSettingCommands[strings.ToUpper(args[0])]
		if !ok || !slices.ContainsFunc(args[1:min(command.firstPair, len(args))], func(a string) bool { return strings.EqualFold(a, "SET") }) {
			continue
		}
		for _, i := range secretSettingValues(args, 1) {
			hidden = append(hidden, fields[i])
		}
	}
	return hideRanges(s, hidden, "•••")
}

// redisCommandFields splits the command of s that starts at starts[0]
// into fields as redis-cli's sdssplitargs splits a line: by spaces, a
// newline among them; a quote, even mid-word, keeps spaces up to its
// closing quote; \ escapes a character inside double quotes, and \' a
// quote inside single quotes. A quote left open runs to the end of the
// line, and one closed mid-word, which redis-cli refuses, goes on with
// the field. The command ends where a later start falls outside a quote;
// rest are the starts from there on, so the text is read once.
func redisCommandFields(s string, starts []int) (fields []secretRange, rest []int) {
	next := 1
	atNextCommand := func(i int) bool {
		for next < len(starts) && starts[next] < i {
			next++
		}
		return next < len(starts) && starts[next] == i
	}
	for i := starts[0]; i < len(s); {
		if atNextCommand(i) {
			return fields, starts[next:]
		}
		if isRedisSpace(s[i]) {
			i++
			continue
		}
		start := i
		for i < len(s) && !isRedisSpace(s[i]) && (i == start || !atNextCommand(i)) {
			q := s[i]
			if q != '"' && q != '\'' {
				i++
				continue
			}
			for i++; i < len(s) && s[i] != q && s[i] != '\n'; i++ {
				if s[i] == '\\' && i+1 < len(s) && (q == '"' && s[i+1] != '\n' || s[i+1] == '\'') {
					i++
				}
			}
			if i < len(s) && s[i] == q {
				i++
			}
		}
		fields = append(fields, secretRange{start, i})
	}
	return fields, nil
}

// isRedisSpace reports whether c separates fields, as C's isspace does
// for sdssplitargs.
func isRedisSpace(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\v', '\f', '\r':
		return true
	}
	return false
}

// Redis hides the secrets among a Redis command's arguments, read
// as the server reads them, and writes the command for the logs.
func Redis(args []string) string {
	out := append([]string(nil), args...)
	hide := func(i int) {
		if i < len(out) {
			out[i] = "•••"
		}
	}
	if len(out) == 0 {
		return ""
	}
	switch strings.ToUpper(out[0]) {
	case "AUTH":
		for i := 1; i < len(out); i++ {
			hide(i)
		}
	case "ACL":
		for i := 2; i < len(out); i++ {
			if out[i] != "" && strings.ContainsRune(aclSecretPrefixes, rune(out[i][0])) {
				out[i] = out[i][:1] + "•••"
			}
		}
	}
	for _, i := range secretSettingValues(out, 2) {
		hide(i)
	}
	for i := 1; i < len(out); i++ {
		switch strings.ToUpper(out[i]) {
		case "AUTH":
			hide(i + 1)
			if strings.EqualFold(out[0], "HELLO") {
				hide(i + 2)
			}
		case "AUTH2":
			hide(i + 1)
			hide(i + 2)
		}
	}
	return quoteArgs(out)
}

// quoteArgs writes a Redis command's words for a log, in double quotes
// with backslash escapes, the form redis-cli shows; trust's commandText
// writes a shell's single quotes instead, for a command run in a terminal.
func quoteArgs(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		if a == "" || strings.ContainsAny(a, " \t\n\"'") {
			out[i] = strconv.Quote(a)
		} else {
			out[i] = a
		}
	}
	return strings.Join(out, " ")
}
