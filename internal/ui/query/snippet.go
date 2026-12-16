package query

import (
	"slices"
	"strconv"
	"strings"

	"dgopher/internal/project"
	"dgopher/internal/ui/editor"

	"github.com/egoist/mygo/ui"
	code "github.com/egoist/mygo/ui/editor"
)

// builtinSnippets are the snippets every editor completes, by keyword,
// beside its project's.
var builtinSnippets = []project.Snippet{
	{Name: "SELECT rows", Keyword: "sel", SQL: "SELECT ${2:*}\nFROM ${1:table}\nWHERE ${3:condition};$0"},
	{Name: "SELECT count by", Keyword: "selc", SQL: "SELECT ${2:column}, count(*)\nFROM ${1:table}\nGROUP BY ${2:column}\nORDER BY count(*) DESC;$0"},
	{Name: "INSERT a row", Keyword: "ins", SQL: "INSERT INTO ${1:table} (${2:columns})\nVALUES (${3:values});$0"},
	{Name: "UPDATE rows", Keyword: "upd", SQL: "UPDATE ${1:table}\nSET ${2:column} = ${3:value}\nWHERE ${4:condition};$0"},
	{Name: "DELETE rows", Keyword: "del", SQL: "DELETE FROM ${1:table}\nWHERE ${2:condition};$0"},
	{Name: "Join", Keyword: "join", SQL: "JOIN ${1:table} ${2:t} ON ${2:t}.${3:id} = ${4:other}.${5:id}$0"},
}

// snippetField is a field of an inserted snippet, by byte offsets.
type snippetField struct{ start, end int }

// expandSnippet reads a snippet's fields, ${1:default}, $1 and the end
// $0, as VS Code writes them: the text with the defaults in place, and
// the fields in their numbers' order, $0 last. A field written again
// takes the first's default; \$ is a dollar sign. Lines end in \n, as
// the editor's do, whatever file the snippet was kept from.
func expandSnippet(sql string) (string, []snippetField) {
	sql = strings.ReplaceAll(sql, "\r\n", "\n")
	var b strings.Builder
	type numbered struct {
		n     int
		field snippetField
	}
	var found []numbered
	defaults := map[int]string{}
	at := 0 // bytes written
	write := func(s string) {
		b.WriteString(s)
		at += len(s)
	}
	for i := 0; i < len(sql); i++ {
		if sql[i] == '\\' && i+1 < len(sql) && sql[i+1] == '$' {
			write("$")
			i++
			continue
		}
		if sql[i] != '$' || i+1 >= len(sql) {
			write(sql[i : i+1])
			continue
		}
		n, def, size := -1, "", 0
		switch {
		case sql[i+1] >= '0' && sql[i+1] <= '9':
			j := i + 1
			for j < len(sql) && sql[j] >= '0' && sql[j] <= '9' {
				j++
			}
			n, _ = strconv.Atoi(sql[i+1 : j])
			size = j - i
		case sql[i+1] == '{':
			end := strings.IndexByte(sql[i:], '}')
			num, text, _ := strings.Cut(sql[i+2:i+max(end, 2)], ":")
			if v, err := strconv.Atoi(num); end > 0 && err == nil {
				n, def, size = v, text, end+1
			}
		}
		if n < 0 {
			write("$")
			continue
		}
		if d, ok := defaults[n]; ok && def == "" {
			def = d
		}
		if _, ok := defaults[n]; !ok {
			defaults[n] = def
		}
		start := at
		write(def)
		found = append(found, numbered{n, snippetField{start, at}})
		i += size - 1
	}
	slices.SortStableFunc(found, func(x, y numbered) int {
		switch {
		case x.n == y.n:
			return 0
		case x.n == 0:
			return 1
		case y.n == 0:
			return -1
		}
		return x.n - y.n
	})
	var fields []snippetField
	seen := map[int]bool{}
	for _, f := range found {
		if !seen[f.n] { // a number written again is filled in at its first place
			seen[f.n] = true
			fields = append(fields, f.field)
		}
	}
	return b.String(), fields
}

// SnippetText is a snippet's SQL with its fields' defaults in place.
func SnippetText(sql string) string {
	text, _ := expandSnippet(sql)
	return text
}

// snippetSession walks the fields of a snippet just inserted: Tab goes
// to the next, Shift+Tab to the one before, and typing in a field moves
// those after it.
type snippetSession struct {
	fields []snippetField
	at     int
	// length is the editor's text in bytes, at version, when last seen.
	length  int
	version uint64
}

// InsertSnippet puts a snippet's SQL in place of the selection, its first
// field chosen.
func (q *Tab) InsertSnippet(sql string) {
	e := q.Editor
	start, end := e.Selection()
	q.snippet = startSnippet(e, start, end, sql)
	e.Focus()
}

func startSnippet(e *editor.Editor, start, end int, sql string) *snippetSession {
	text, fields := expandSnippet(sql)
	e.Replace(start, end, text)
	if len(fields) == 0 {
		return nil
	}
	for i := range fields {
		fields[i].start += start
		fields[i].end += start
	}
	s := &snippetSession{fields: fields, length: len(e.Text()), version: e.State.Buffer.Version()}
	if !s.selectField(e, 0) {
		return nil
	}
	return s
}

func (s *snippetSession) selectField(e *editor.Editor, i int) bool {
	s.at = i
	f := s.fields[i]
	e.Select(f.start, f.end)
	return i != len(s.fields)-1 || f.start != f.end // false at the end: nothing more to fill in
}

// track follows the text typed into the field: the fields after it move
// by what it grew. It reports false when an edit elsewhere ends the
// session.
func (s *snippetSession) track(e *editor.Editor) bool {
	v := e.State.Buffer.Version()
	if v == s.version {
		return true
	}
	s.version = v
	length := len(e.Text())
	delta := length - s.length
	if delta == 0 {
		return true
	}
	s.length = length
	f := &s.fields[s.at]
	oldEnd := f.end
	caret, _ := e.Selection()
	if caret < f.start || caret > oldEnd+delta || oldEnd+delta < f.start {
		return false
	}
	f.end += delta
	for i := range s.fields {
		if i != s.at && s.fields[i].start >= oldEnd {
			s.fields[i].start += delta
			s.fields[i].end += delta
		}
	}
	return true
}

// key takes Tab, Shift+Tab and Escape while a snippet's fields are being
// filled in, and the completions do not show: their Tab accepts. keep
// reports whether the session stays active.
func (s *snippetSession) key(e *editor.Editor, ev code.InputEvent) (handled, keep bool) {
	if ev.Kind != code.InputKeyDown || e.State.CompletionsOpen() {
		return false, true
	}
	switch mods, key := ev.Mods, ev.Key; {
	case key == ui.KeyTab && mods == 0:
		if s.at+1 < len(s.fields) {
			return true, s.selectField(e, s.at+1)
		}
		return true, false
	case key == ui.KeyTab && mods == ui.Shift && s.at > 0:
		return true, s.selectField(e, s.at-1)
	case key == ui.KeyEscape && mods == 0:
		return true, false
	default:
		return false, true
	}
}
