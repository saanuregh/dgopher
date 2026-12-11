package localdb

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/state"
)

const (
	// maxEnvFiles is how many .env files are read, best first.
	maxEnvFiles = 20
	// maxEnvSize is the largest .env file read.
	maxEnvSize = 1 << 20
	// maxEnvValueLen is the largest expanded value kept for one key.
	maxEnvValueLen = 64 << 10
	// maxEnvTotalLen is the most expanded bytes kept across one .env file.
	maxEnvTotalLen = 2 << 20
	// maxEnvDepth is how deep ${...} interpolation may nest.
	maxEnvDepth = 32
)

// envFinds are the server URLs of the folder's .env files: those of
// example files apart, as they rank after every other source. A URL on a
// compose service is rewritten to how this computer reaches it.
func envFinds(dir string, services []service) (env, examples []Found, notes []string) {
	names, total := envFileNames(dir)
	for _, name := range names {
		entries, ok := readEnvFile(filepath.Join(dir, name))
		if !ok {
			notes = append(notes, name+" is over 1 MiB, so it is not read")
			continue
		}
		for _, e := range entries {
			if !strings.Contains(e.value, "://") {
				continue
			}
			// The error is not kept: it may quote the password.
			cfg, err := db.ParseURL(e.value)
			if err != nil || cfg.Engine.IsFile() {
				continue
			}
			f := Found{Config: cfg, Sources: []Source{{Kind: EnvFile, File: name, Name: e.key}}}
			if note, ok := reachFromHere(&f, services); !ok {
				if note != "" {
					notes = append(notes, note)
				}
				continue
			}
			if isExample(name) {
				examples = append(examples, f)
			} else {
				env = append(env, f)
			}
		}
	}
	if total > len(names) {
		notes = append(notes, fmt.Sprintf("only the first %d of %d .env files are read", len(names), total))
	}
	return env, examples, notes
}

// envFileNames are the folder's .env and .env.* files, at most
// maxEnvFiles, best first: *.local, then by name, example files last;
// total counts them all.
func envFileNames(dir string) (names []string, total int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, 0
	}
	for _, e := range entries {
		n := e.Name()
		if n != ".env" && !strings.HasPrefix(n, ".env.") {
			continue
		}
		if !state.Contains(dir, n) {
			continue
		}
		if info, err := os.Stat(filepath.Join(dir, n)); err != nil || !info.Mode().IsRegular() {
			continue
		}
		names = append(names, n)
	}
	rank := func(n string) int {
		switch {
		case isExample(n):
			return 2
		case strings.HasSuffix(n, ".local"):
			return 0
		}
		return 1
	}
	slices.SortFunc(names, func(a, b string) int { return cmp.Or(cmp.Compare(rank(a), rank(b)), strings.Compare(a, b)) })
	total = len(names)
	if total > maxEnvFiles {
		names = names[:maxEnvFiles]
	}
	return names, total
}

// isExample reports whether a .env file is a template for others to copy,
// whose values are placeholders.
func isExample(name string) bool {
	n := strings.ToLower(name)
	return slices.ContainsFunc([]string{"example", "sample", "template", "dist"}, func(w string) bool { return strings.Contains(n, w) })
}

// readEnvFile reads a .env file's entries; false when it is too big. A
// file that cannot be read has none.
func readEnvFile(path string) ([]envEntry, bool) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, true
	}
	if info.Size() > maxEnvSize {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, true
	}
	return parseDotenv(string(data)), true
}

// envEntry is one KEY=value of a .env file.
type envEntry struct{ key, value string }

// parseDotenv reads a .env file as Docker Compose does: blank lines and
// # comments skipped, an optional export, the value after the first =;
// unquoted it ends at " #", in '…' it is literal, in "…" \n, \" and \\
// are escapes; unquoted and "…" values expand $VAR and ${VAR} from the
// keys before. A value over several lines is skipped.
func parseDotenv(text string) []envEntry {
	var out []envEntry
	vars := map[string]string{}
	lookup := func(k string) (string, bool) { v, ok := vars[k]; return v, ok }
	budget := maxEnvTotalLen
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines) && budget > 0; i++ {
		line := strings.TrimSpace(lines[i])
		if line == "" || line[0] == '#' {
			continue
		}
		if rest, ok := strings.CutPrefix(line, "export "); ok {
			line = strings.TrimSpace(rest)
		}
		key, val, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" || strings.ContainsAny(key, " \t") {
			continue
		}
		val = strings.TrimLeft(val, " \t")
		limit := min(maxEnvValueLen, budget)
		var value string
		switch {
		case strings.HasPrefix(val, "'"):
			end := strings.IndexByte(val[1:], '\'')
			if end < 0 {
				i = skipToQuote(lines, i, "'")
				continue
			}
			value = val[1 : 1+end]
			if len(value) > limit {
				value = value[:limit]
			}
		case strings.HasPrefix(val, `"`):
			escaped, closed := unescapeDoubleQuoted(val[1:])
			if !closed {
				i = skipToQuote(lines, i, `"`)
				continue
			}
			value, _ = interpolateBounded(escaped, lookup, limit, 0)
		default:
			for j := 1; j < len(val); j++ {
				if val[j] == '#' && (val[j-1] == ' ' || val[j-1] == '\t') {
					val = val[:j]
					break
				}
			}
			value, _ = interpolateBounded(strings.TrimSpace(val), lookup, limit, 0)
		}
		budget -= len(value)
		vars[key] = value
		out = append(out, envEntry{key, value})
	}
	return out
}

// skipToQuote is the line that closes a value opened on line i, the last
// line when none does.
func skipToQuote(lines []string, i int, quote string) int {
	for i++; i < len(lines); i++ {
		if strings.Contains(lines[i], quote) {
			return i
		}
	}
	return i
}

// unescapeDoubleQuoted reads a "…" value up to its closing quote, an
// escaped $ written $$ for interpolate; false when the line does not
// close it.
func unescapeDoubleQuoted(s string) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"':
			return b.String(), true
		case c == '\\' && i+1 < len(s):
			i++
			switch s[i] {
			case 'n':
				b.WriteByte('\n')
			case '"', '\\':
				b.WriteByte(s[i])
			case '$':
				b.WriteString("$$")
			default:
				b.WriteByte('\\')
				b.WriteByte(s[i])
			}
		default:
			b.WriteByte(c)
		}
	}
	return "", false
}

// interpolate expands $VAR and ${VAR} as Compose does, with ${VAR:-d}
// and ${VAR-d} defaults, ${VAR:+a} and ${VAR+a} alternatives, and $$ for
// a $. ${VAR:?e} and ${VAR?e} expand to "" when VAR is unset (or, with
// the colon, empty), and missing names it.
func interpolate(s string, lookup func(string) (string, bool)) (string, []string) {
	return interpolateBounded(s, lookup, maxEnvValueLen, 0)
}

func interpolateBounded(s string, lookup func(string) (string, bool), limit, depth int) (string, []string) {
	if limit <= 0 {
		return "", nil
	}
	if depth >= maxEnvDepth {
		return s[:min(len(s), limit)], nil
	}
	var b strings.Builder
	var missing []string
	write := func(chunk string) bool {
		room := limit - b.Len()
		if room <= 0 {
			return false
		}
		if len(chunk) > room {
			b.WriteString(chunk[:room])
			return false
		}
		b.WriteString(chunk)
		return true
	}
	for i := 0; i < len(s) && b.Len() < limit; i++ {
		if s[i] != '$' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		switch next := s[i+1]; {
		case next == '$':
			b.WriteByte('$')
			i++
		case next == '{':
			end := closingBrace(s, i+2)
			if end < 0 {
				write(s[i:])
				return b.String(), missing
			}
			v, miss := expandBraced(s[i+2:end], lookup, limit-b.Len(), depth+1)
			missing = append(missing, miss...)
			if !write(v) {
				return b.String(), missing
			}
			i = end
		case isNameByte(next, true):
			j := i + 1
			for j < len(s) && isNameByte(s[j], false) {
				j++
			}
			v, _ := lookup(s[i+1 : j])
			if !write(v) {
				return b.String(), missing
			}
			i = j - 1
		default:
			b.WriteByte('$')
		}
	}
	return b.String(), missing
}

// closingBrace is the index of the } closing a ${ whose inside starts at
// from, nested ${…} skipped; -1 for none.
func closingBrace(s string, from int) int {
	depth := 0
	for j := from; j < len(s); j++ {
		switch {
		case s[j] == '$' && j+1 < len(s) && s[j+1] == '{':
			depth++
			j++
		case s[j] == '}' && depth == 0:
			return j
		case s[j] == '}':
			depth--
		}
	}
	return -1
}

// expandBraced expands the inside of ${…}.
func expandBraced(inner string, lookup func(string) (string, bool), limit, depth int) (string, []string) {
	if limit <= 0 {
		return "", nil
	}
	if depth >= maxEnvDepth {
		return "${" + inner + "}", nil
	}
	n := 0
	for n < len(inner) && isNameByte(inner[n], n == 0) {
		n++
	}
	name, op := inner[:n], inner[n:]
	v, set := lookup(name)
	nonEmpty := set && v != ""
	for _, form := range []struct {
		op   string
		use  bool // whether the form's word replaces the value
		fail bool
	}{
		{":-", !nonEmpty, false}, {"-", !set, false},
		{":+", nonEmpty, false}, {"+", set, false},
		{":?", !nonEmpty, true}, {"?", !set, true},
	} {
		word, ok := strings.CutPrefix(op, form.op)
		if !ok {
			continue
		}
		switch {
		case form.fail && form.use:
			return "", []string{name}
		case form.fail:
			return v, nil
		case form.use:
			return interpolateBounded(word, lookup, limit, depth)
		case strings.HasSuffix(form.op, "+"):
			return "", nil
		}
		return v, nil
	}
	if op != "" || name == "" {
		return "${" + inner + "}", nil
	}
	return v, nil
}

func isNameByte(c byte, first bool) bool {
	return c == '_' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || !first && '0' <= c && c <= '9'
}
