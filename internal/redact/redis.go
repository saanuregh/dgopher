package redact

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// redisAuth finds AUTH [user] password, with or without quotes around AUTH.
var redisAuth = regexp.MustCompile(`(?i)^(\s*(?:"auth"|'auth'|auth)\s+)(.*)$`)

var aclSetUser = regexp.MustCompile(`(?i)\bacl['"]?\s+['"]?setuser\b['"]?`)

// firstWord returns the first whitespace-delimited field of s without
// allocating a slice of all fields (matching strings.Fields(s)[0]).
func firstWord(s string) string {
	s = strings.TrimLeftFunc(s, unicode.IsSpace)
	if i := strings.IndexFunc(s, unicode.IsSpace); i >= 0 {
		return s[:i]
	}
	return s
}

func firstRedisWord(s string) string {
	w := firstWord(s)
	if !strings.ContainsAny(w, `"'`) {
		return w
	}
	return unquoteRedisField(w)
}

func isRedisCredentialCommand(s string) bool {
	w := firstRedisWord(s)
	return strings.EqualFold(w, "MIGRATE") || strings.EqualFold(w, "HELLO")
}

// redactRedisArgs hides what follows AUTH (one argument, or two for HELLO)
// and AUTH2 (two), as MIGRATE and HELLO take them, handling quoted fields.
func redactRedisArgs(s string) string {
	fields, _ := redisCommandFields(s, []int{0})
	if len(fields) == 0 {
		return s
	}
	args := make([]string, len(fields))
	for i, f := range fields {
		args[i] = unquoteRedisField(s[f.start:f.end])
	}
	var hidden []secretRange
	for i := 1; i < len(args); i++ {
		n := 0
		switch strings.ToUpper(args[i]) {
		case "AUTH":
			n = 1
			if strings.EqualFold(args[0], "HELLO") {
				n = 2 // HELLO … AUTH user password
			}
		case "AUTH2":
			n = 2
		}
		for k := 1; k <= n && i+k < len(fields); k++ {
			hidden = append(hidden, fields[i+k])
		}
		i += n
	}
	return hideRanges(s, hidden, "•••")
}

// redactACL hides ACL SETUSER password and hash rules (>, <, #, !),
// including quoted values with spaces, keeping the leading prefix intact.
func redactACL(s string) string {
	start, skip := -1, 0
	if strings.EqualFold(firstRedisWord(s), "ACL") {
		start, skip = 0, 2
	} else if mayContainFold(s, "setuser") {
		if loc := aclSetUser.FindStringIndex(s); loc != nil {
			start, skip = loc[1], 0
		}
	}
	if start < 0 {
		return s
	}
	fields, _ := redisCommandFields(s, []int{start})
	var b strings.Builder
	last := 0
	changed := false
	for i, f := range fields {
		if i < skip {
			continue
		}
		u := unquoteRedisField(s[f.start:f.end])
		if len(u) > 1 && strings.ContainsRune(aclSecretPrefixes, rune(u[0])) {
			b.WriteString(s[last:f.start])
			b.WriteByte(u[0])
			b.WriteString("•••")
			last = f.end
			changed = true
		}
	}
	if !changed {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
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
// its hash (>pass, <pass, #hash, !hash).
const aclSecretPrefixes = "<>#!"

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
var redisSettingCommand = regexp.MustCompile(`(?i)(?:"(?:config|sentinel)"|'(?:config|sentinel)'|\b(?:config|sentinel)\b)\s+(?:\S+\s+)?(?:"set"|'set'|\bset\b)`)

// redactRedisSettings hides the values of secret settings in each CONFIG
// SET, SENTINEL SET and SENTINEL CONFIG SET of a text, wherever it starts,
// as an error may quote one. Its pairs follow SET. SQL statements such as
// `UPDATE [ONLY] config SET name = 'requirepass'` and quoted RHS tokens
// immediately after `=` are left intact.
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
		start := starts[0]
		if precededByUpdate(s, start) {
			starts = starts[1:]
			continue
		}
		var fields []secretRange
		fields, starts = redisCommandFields(s, starts)
		if len(fields) == 0 {
			continue
		}
		args := make([]string, len(fields))
		for i, f := range fields {
			raw := s[f.start:f.end]
			quoted := raw != "" && (raw[0] == '"' || raw[0] == '\'')
			if quoted && i > 0 && strings.HasSuffix(s[fields[i-1].start:fields[i-1].end], "=") {
				args[i] = raw
			} else {
				args[i] = unquoteRedisField(raw)
			}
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

func prevWord(s string, pos int) (word string, start int) {
	end := pos
	for end > 0 && isRedisSpace(s[end-1]) {
		end--
	}
	start = end
	for start > 0 && !isRedisSpace(s[start-1]) {
		start--
	}
	return s[start:end], start
}

func precededByUpdate(s string, pos int) bool {
	if pos > 0 && s[pos-1] == '.' {
		for pos > 0 && !isRedisSpace(s[pos-1]) {
			pos--
		}
	}
	w, wStart := prevWord(s, pos)
	if strings.EqualFold(w, "UPDATE") {
		return true
	}
	if strings.EqualFold(w, "ONLY") {
		w2, _ := prevWord(s, wStart)
		return strings.EqualFold(w2, "UPDATE")
	}
	return false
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

// forEachRedisSecret calls onSecret for each secret argument index in args
// and onACL for each ACL secret rule argument index (starting with <, >, # or !).
// settingStep is passed to secretSettingValues (2 for parsed args, 1 for
// lenient/unparsed args).
func forEachRedisSecret(args []string, settingStep int, onSecret, onACL func(int)) {
	if len(args) == 0 {
		return
	}
	switch strings.ToUpper(args[0]) {
	case "AUTH":
		for i := 1; i < len(args); i++ {
			onSecret(i)
		}
	case "ACL":
		for i := 2; i < len(args); i++ {
			if args[i] != "" && strings.ContainsRune(aclSecretPrefixes, rune(args[i][0])) {
				onACL(i)
			}
		}
	case "HELLO", "MIGRATE":
		for i := 1; i < len(args); i++ {
			n := 0
			switch strings.ToUpper(args[i]) {
			case "AUTH":
				n = 1
				if strings.EqualFold(args[0], "HELLO") {
					n = 2
				}
			case "AUTH2":
				n = 2
			}
			for k := 1; k <= n; k++ {
				onSecret(i + k)
			}
			i += n
		}
	}
	for _, i := range secretSettingValues(args, settingStep) {
		onSecret(i)
	}
}

// Redis hides the secrets among a Redis command's arguments, read
// as the server reads them, and writes the command for the logs.
func Redis(args []string) string {
	return redactRedis(args, 2)
}

func redactRedis(args []string, settingStep int) string {
	if len(args) == 0 {
		return ""
	}
	out := append([]string(nil), args...)
	forEachRedisSecret(out, settingStep,
		func(i int) {
			if i < len(out) {
				out[i] = "•••"
			}
		},
		func(i int) {
			out[i] = out[i][:1] + "•••"
		},
	)
	return quoteArgs(out)
}

// lenientRedisArgs splits line with redisCommandFields and unquotes each field.
func lenientRedisArgs(line string) []string {
	fields, _ := redisCommandFields(line, []int{0})
	if len(fields) == 0 {
		return nil
	}
	args := make([]string, len(fields))
	for i, f := range fields {
		args[i] = unquoteRedisField(line[f.start:f.end])
	}
	return args
}

// RedisLine hides secrets in a raw Redis console line that failed strict
// splitting (such as an unclosed quote or a shifted setting name), parsing
// fields leniently with redisCommandFields and redacting with step 1.
func RedisLine(line string) string {
	args := lenientRedisArgs(line)
	if len(args) == 0 {
		return Secrets(line)
	}
	if len(RedisSecrets(args)) > 0 {
		return Secrets(redactRedis(args, 1))
	}
	return Secrets(line)
}

// unquoteRedisField removes surrounding quotes from a leniently split Redis
// field so ACL prefixes (">secret) and setting names ("requirepass") match
// when an opening quote was never closed.
func unquoteRedisField(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		q := s[i]
		if q != '"' && q != '\'' {
			b.WriteByte(q)
			continue
		}
		for i++; i < len(s) && s[i] != q; i++ {
			if s[i] == '\\' && i+1 < len(s) && (q == '"' || s[i+1] == '\'') {
				i++
				if q == '"' {
					switch s[i] {
					case 'n':
						b.WriteByte('\n')
						continue
					case 't':
						b.WriteByte('\t')
						continue
					case 'r':
						b.WriteByte('\r')
						continue
					}
				}
			}
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// RedisSecrets returns the secret argument values carried by a Redis command's
// arguments, matching the positions Redis hides.
func RedisSecrets(args []string) []string {
	var secrets []string
	forEachRedisSecret(args, 1,
		func(i int) {
			if i < len(args) && args[i] != "" {
				secrets = append(secrets, args[i])
			}
		},
		func(i int) {
			a := args[i]
			secrets = append(secrets, a)
			if len(a) > 1 {
				secrets = append(secrets, a[1:])
			}
		},
	)
	return secrets
}

// RedisError hides in an error any secret carried by a Redis command's
// arguments or text, then whatever Error and Secrets find.
func RedisError(msg, line string, args []string) string {
	if msg == "" {
		return ""
	}
	msg = Error(msg, line)
	if len(args) == 0 && line != "" {
		args = lenientRedisArgs(line)
	}
	return HideValues(msg, RedisSecrets(args))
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
