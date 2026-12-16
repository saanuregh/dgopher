package query

import (
	"regexp"
	"slices"
	"strings"

	"dgopher/internal/project"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/editor"
)

// The notebook view shows an editor's SQL as cells, as Jupyter does: each
// cell runs on its own, shows its own results under it, and every cell
// runs on the editor's one session, as a notebook's cells run on one
// kernel, so that what one sets, as a temporary table or a transaction,
// the next sees. The file stays SQL that runs as a script: a cell starts
// at a line "-- %%", a Markdown cell at "-- %% [markdown]", its lines
// commented, as jupytext's percent format writes them. Results are not
// kept in the file: it is shared, and they may hold what should not be.

// cellMarker starts a cell in the file.
const cellMarker = "-- %%"

// NewNotebookText is a new notebook's text: one empty cell, its header
// naming the notebook view.
const NewNotebookText = "-- view: " + project.NotebookView + "\n\n" + cellMarker + "\n"

// markerLine is a line starting a cell, its tag after the marker.
var markerLine = regexp.MustCompile(`^--\s?%%(.*)$`)

// cellSource is a cell as the file holds it.
type cellSource struct {
	Markdown bool
	Text     string
	// Tag is what follows the marker, as a title, the Markdown tag and
	// jupytext's metadata, kept as the file has it.
	Tag string
}

// HasCells reports whether a text is a notebook's: a line of it starts a
// cell.
func HasCells(text string) bool {
	for line := range strings.Lines(text) {
		if markerLine.MatchString(strings.TrimRight(line, "\r\n")) {
			return true
		}
	}
	return false
}

// parseCells reads a notebook's text: what comes before the first cell,
// as the line naming the connection, and the cells. A text without cells
// is one cell for each statement, with the comments before it, after its
// header.
func parseCells(text string, d sqltext.Dialect, opts sqltext.SplitOptions) (preamble string, cells []cellSource) {
	if !HasCells(text) {
		return statementCells(text, d, opts)
	}
	var pre, body strings.Builder
	var cur *cellSource
	flush := func() {
		if cur != nil {
			cur.Text = cellText(body.String(), cur.Markdown)
			cells = append(cells, *cur)
		}
		body.Reset()
	}
	for line := range strings.Lines(text) {
		if m := markerLine.FindStringSubmatch(strings.TrimRight(line, "\r\n")); m != nil {
			flush()
			cur = &cellSource{Markdown: markdownTag(m[1]), Tag: strings.TrimSpace(m[1])}
			continue
		}
		if cur == nil {
			pre.WriteString(line)
		} else {
			body.WriteString(line)
		}
	}
	flush()
	return pre.String(), cells
}

// markdownTagged matches the tag of a Markdown cell, as markdownTag finds
// it.
var markdownTagged = regexp.MustCompile(`(?i)\[(markdown|md)\]`)

// retag is a marker's tag for a cell of the other kind: its Markdown tag
// taken out, or put in after the title and before the metadata
// (key=value), as jupytext writes it.
func retag(tag string, md bool) string {
	fields := strings.Fields(markdownTagged.ReplaceAllString(tag, ""))
	if md {
		at := slices.IndexFunc(fields, func(f string) bool { return strings.Contains(f, "=") })
		if at < 0 {
			at = len(fields)
		}
		fields = slices.Insert(fields, at, "[markdown]")
	}
	return strings.Join(fields, " ")
}

// markdownTag reports whether a marker's tag makes a Markdown cell, as
// "[markdown]" or "[md]".
func markdownTag(tag string) bool { return markdownTagged.MatchString(tag) }

// cellText is a cell's text as the file holds it, without the blank lines
// after it, and a Markdown cell's lines without their comment.
func cellText(body string, md bool) string {
	body = strings.TrimRight(body, " \t\r\n")
	if !md {
		return body
	}
	lines := strings.Split(body, "\n")
	for i, l := range lines {
		l = strings.TrimRight(l, "\r")
		switch {
		case strings.HasPrefix(l, "-- "):
			l = l[3:]
		case strings.HasPrefix(l, "--"):
			l = l[2:]
		}
		lines[i] = l
	}
	return strings.Join(lines, "\n")
}

// statementCells cuts a text without cells into a cell for each
// statement, the comments before a statement in its cell; the line
// naming the connection, and the blank lines after it, stay before them.
func statementCells(text string, d sqltext.Dialect, opts sqltext.SplitOptions) (string, []cellSource) {
	at := project.HeaderEnd(text)
	preamble, rest := text[:at], text[at:]
	stmts := sqltext.SplitWith(rest, d, opts)
	if len(stmts) <= 1 {
		return preamble, []cellSource{{Text: strings.TrimRight(rest, " \t\r\n")}}
	}
	var cells []cellSource
	from := 0
	for i := range stmts {
		to := len(rest)
		if i+1 < len(stmts) {
			// After the line where this statement ends: the comments
			// before the next go with it.
			to = stmts[i].End
			if nl := strings.IndexByte(rest[to:], '\n'); nl >= 0 {
				to += nl + 1
			} else {
				to = len(rest)
			}
		}
		cells = append(cells, cellSource{Text: strings.Trim(rest[from:to], "\r\n")})
		from = to
	}
	return preamble, cells
}

// joinCells writes a notebook's text: what comes before the cells, then
// each cell after its marker, a blank line between two.
func joinCells(preamble string, cells []cellSource) string {
	var b strings.Builder
	b.WriteString(preamble)
	for i, cl := range cells {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(cellMarker)
		tag := cl.Tag
		if markdownTag(tag) != cl.Markdown {
			tag = retag(tag, cl.Markdown) // its kind changed
		}
		if tag != "" {
			b.WriteString(" " + tag)
		}
		text := cl.Text
		if cl.Markdown {
			lines := strings.Split(text, "\n")
			for j, l := range lines {
				if l == "" {
					lines[j] = "--"
				} else {
					lines[j] = "-- " + l
				}
			}
			text = strings.Join(lines, "\n")
		}
		b.WriteString("\n")
		if cl.Text != "" {
			b.WriteString(text)
			b.WriteString("\n")
		}
	}
	return b.String()
}

// setHeaderView has the file's header name the view it shows in, as one
// change undo takes back, the caret staying where it was in the rest.
func setHeaderView(ed *editor.Editor, notebook bool) {
	old := ed.Text()
	text := project.SetHeaderView(old, notebook)
	if text == old {
		return
	}
	pre := 0
	for pre < len(old) && pre < len(text) && old[pre] == text[pre] {
		pre++
	}
	suf := 0
	for suf < len(old)-pre && suf < len(text)-pre && old[len(old)-1-suf] == text[len(text)-1-suf] {
		suf++
	}
	start, end := ed.Selection()
	ed.Replace(pre, len(old)-suf, text[pre:len(text)-suf])
	shift := func(at int) int {
		if at >= len(old)-suf {
			return at + len(text) - len(old)
		}
		return at
	}
	ed.Select(shift(start), shift(end))
}
