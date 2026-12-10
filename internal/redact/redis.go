package redact

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// redisAuth finds AUTH [user] password.
var redisAuth = regexp.MustCompile(`(?i)^(\s*auth\s+)(.*)$`)

// aclPassword finds ACL SETUSER's >password, <password (which removes
// one) and #hash rules.
var aclPassword = regexp.MustCompile(`([\s'"])([` + aclSecretPrefixes + `])[^\s'"]+`)

var aclSetUser = regexp.MustCompile(`(?i)\bacl\s+setuser\b`)

func isRedisCredentialCommand(s string) bool {
	f := strings.Fields(s)
	if len(f) == 0 {
		return false
	}
	switch strings.ToUpper(f[0]) {
	case "MIGRATE", "HELLO":
		return true
	}
	return false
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

var redisSettingCommand = regexp.MustCompile(`(?i)\b(?:config|sentinel)\b`)

// redactRedisSettings hides the values of secret settings in each CONFIG
// SET, SENTINEL SET and SENTINEL CONFIG SET of a text, wherever it starts,
// as an error may quote one. Its pairs follow SET.
func redactRedisSettings(s string) string {
	if !mayContainFold(s, "config", "sentinel") {
		return s
	}
	var hidden []textField
	for _, loc := range redisSettingCommand.FindAllStringIndex(s, -1) {
		fields := redisFields(s, loc[0])
		args := make([]string, len(fields))
		for i, f := range fields {
			args[i] = f.text
		}
		command, ok := redisSettingCommands[strings.ToUpper(args[0])]
		if !ok || !slices.ContainsFunc(args[1:min(command.firstPair, len(args))], func(a string) bool { return strings.EqualFold(a, "SET") }) {
			continue
		}
		for _, i := range secretSettingValues(args, 1) {
			hidden = append(hidden, fields[i])
		}
	}
	slices.SortFunc(hidden, func(a, b textField) int { return b.start - a.start })
	for i, f := range hidden {
		if i > 0 && f.end > hidden[i-1].start {
			continue
		}
		s = s[:f.start] + "•••" + s[f.end:]
	}
	return s
}

// textField is a field of a text, with its bytes [start, end).
type textField struct {
	text       string
	start, end int
}

// redisFields splits the line of s that starts at from into fields as
// redis-cli splits a command: by spaces, a 'quoted' or "quoted" field
// keeping its spaces. The text of a quoted field is what its quotes hold,
// escapes left as written. A quote left open runs to the end of the line.
func redisFields(s string, from int) []textField {
	var fields []textField
	for i := from; i < len(s) && s[i] != '\n'; {
		if s[i] == ' ' || s[i] == '\t' || s[i] == '\r' {
			i++
			continue
		}
		start := i
		if q := s[i]; q == '"' || q == '\'' {
			for i++; i < len(s) && s[i] != q && s[i] != '\n'; i++ {
				if s[i] == '\\' && q == '"' && i+1 < len(s) && s[i+1] != '\n' {
					i++
				}
			}
			text := s[start+1 : i]
			if i < len(s) && s[i] == q {
				i++
			}
			fields = append(fields, textField{text, start, i})
			continue
		}
		for i < len(s) && !strings.ContainsRune(" \t\r\n", rune(s[i])) {
			i++
		}
		fields = append(fields, textField{s[start:i], start, i})
	}
	return fields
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
