package query

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// identifier is a name in the text: what it names, the name before its
// dot, and where it is. keyword is set for a name spelled as a keyword,
// as a column named status: only then are keywords taken for names.
type identifier struct {
	name, qualifier string
	keyword         bool
	start, end      int // bytes
}

func tokenName(t sqltext.Token, d sqltext.Dialect) string {
	if t.Kind == sqltext.QuotedIdent {
		return sqltext.DecodeQuoted(t.Text, d)
	}
	return t.Text
}

// identifierAt is the name the caret is in or right after.
func identifierAt(text string, caret int, d sqltext.Dialect) (identifier, bool) {
	toks := sqltext.Tokenize(text, d)
	for i, t := range toks {
		if caret < t.Start || caret > t.End || t.Kind != sqltext.Identifier && t.Kind != sqltext.QuotedIdent && t.Kind != sqltext.Keyword {
			continue
		}
		id := identifier{name: tokenName(t, d), keyword: t.Kind == sqltext.Keyword, start: t.Start, end: t.End}
		if i >= 2 && toks[i-1].Text == "." {
			id.qualifier = tokenName(toks[i-2], d)
		}
		return id, true
	}
	return identifier{}, false
}

// occurrences are where a text names what id does, ignoring case, quoted
// or not; keywords count only for a name spelled as one.
func occurrences(text string, id identifier, d sqltext.Dialect) [][2]int {
	var out [][2]int
	for _, t := range sqltext.Tokenize(text, d) {
		named := t.Kind == sqltext.Identifier || t.Kind == sqltext.QuotedIdent || t.Kind == sqltext.Keyword && id.keyword
		if named && strings.EqualFold(tokenName(t, d), id.name) {
			out = append(out, [2]int{t.Start, t.End})
		}
	}
	return out
}

// GoTo puts the caret at a byte offset, in view.
func (q *Tab) GoTo(at int) {
	e := q.Editor
	e.Select(at, at)
	e.State.GoTo(e.State.Buffer.Pos(e.Caret()))
	e.Focus()
}

// goToDefinition opens what the name at the caret names: a table's or a
// view's structure, the table of a column or an alias, or a routine's
// definition.
func (q *Tab) goToDefinition() {
	e := q.Editor
	id, ok := identifierAt(e.Text(), e.Caret(), e.Dialect)
	if !ok {
		q.note("Put the caret in a name to go to what it names.", "", true)
		return
	}
	cn := q.Conn
	if cn.Status != connection.StatusConnected {
		q.note("Connect to go to "+id.name+".", "", true)
		return
	}
	cc := sqltext.CompletionAt(e.Text(), id.start, e.Dialect)
	tableOf := func(name string) (sqltext.TableRef, bool) {
		for _, t := range cc.Tables {
			if strings.EqualFold(t.Alias, name) || strings.EqualFold(t.Name, name) {
				return t, true
			}
		}
		return sqltext.TableRef{}, false
	}
	// reading is set when a schema or a table the name may be in is not
	// read yet: it is being read, for the next try.
	reading := false
	open := func(schema, name string) bool {
		if schema == "" {
			schema = q.currentSchema()
		}
		objs, ok := connection.ObjectsOf(q.a, cn, q.Database, schema)
		if !ok && cn.LoadErr[connection.SchemaKey{Database: q.Database, Schema: schema}] == "" {
			reading = true
		}
		i := slices.IndexFunc(objs, func(o db.Object) bool { return strings.EqualFold(o.Name, name) })
		if i < 0 {
			return false
		}
		q.a.OpenTable(cn, q.Database, objs[i], dataview.PageStructure)
		return true
	}
	hasColumn := func(t sqltext.TableRef, column string) bool {
		schema := t.Schema
		if schema == "" {
			schema = q.currentSchema()
		}
		cols, ok := cn.Columns[connection.ObjectKey{Database: q.Database, Schema: schema, Name: t.Name}]
		if !ok {
			// Asked for, they are read whatever the catalog's depth.
			connection.LoadColumns(q.a, cn, q.Database, schema, t.Name, nil)
			reading = true
		}
		return slices.ContainsFunc(cols, func(c db.Column) bool { return strings.EqualFold(c.Name, column) })
	}
	if id.qualifier != "" {
		// t.column, or schema.table.
		if t, ok := tableOf(id.qualifier); ok && open(t.Schema, t.Name) || open(id.qualifier, id.name) || open("", id.qualifier) {
			return
		}
	} else {
		if t, ok := tableOf(id.name); ok && open(t.Schema, t.Name) || open("", id.name) {
			return
		}
		items := cn.Items[connection.SchemaKey{Database: q.Database, Schema: q.currentSchema()}]
		if i := slices.IndexFunc(items, func(it db.Item) bool { return strings.EqualFold(it.Name, id.name) }); i >= 0 {
			dataview.OpenItemDefinition(q.a, cn, q.Database, items[i])
			return
		}
		for _, t := range cc.Tables {
			if hasColumn(t, id.name) && open(t.Schema, t.Name) {
				return // a column of a table of the statement
			}
		}
	}
	if reading {
		q.note("Reading the catalog to find "+id.name+": go to it again in a moment.", "", false)
		return
	}
	q.note("Found nothing named "+id.name+" in "+q.currentSchema()+": the navigator's Refresh reads the schema again.", "", true)
}

// usage is a place a name is used: a file, the line, and its text.
type usage struct {
	path  string // "" for the editor's own text
	file  string // its name as shown
	at    int    // byte offset, of the text with \n line endings
	line  int    // 1-based
	text  string
	match [2]int // the name within text, in runes, as TextRanges counts
}

// usagesDialog lists where a name is used, to go to one.
type usagesDialog struct {
	open   *ui.Signal[bool]
	q      *Tab
	name   string
	usages []usage
	sel    *ui.Signal[int]
}

// usagesIn lists where a text names what id does.
func usagesIn(text string, id identifier, path, file string, d sqltext.Dialect) []usage {
	var out []usage
	for _, o := range occurrences(text, id, d) {
		lineStart := strings.LastIndexByte(text[:o[0]], '\n') + 1
		lineEnd := o[1] + strings.IndexByte(text[o[1]:], '\n')
		if lineEnd < o[1] {
			lineEnd = len(text)
		}
		line := text[lineStart:lineEnd]
		trimmed := strings.TrimLeft(line, " \t")
		from := lineStart + len(line) - len(trimmed)
		out = append(out, usage{path: path, file: file, at: o[0], line: strings.Count(text[:o[0]], "\n") + 1,
			text: trimmed, match: [2]int{utf8.RuneCountInString(text[from:o[0]]), utf8.RuneCountInString(text[from:o[1]])}})
	}
	return out
}

// findUsages lists where the name at the caret is used: in the editor,
// then in the other query files of its project.
func (q *Tab) findUsages() {
	e := q.Editor
	id, ok := identifierAt(e.Text(), e.Caret(), e.Dialect)
	if !ok {
		q.note("Put the caret in a name to find where it is used.", "", true)
		return
	}
	d := &usagesDialog{
		open: ui.NewSignal(true),
		q:    q,
		name: id.name,
		sel:  ui.NewSignal(0),
	}
	d.usages = usagesIn(e.Text(), id, "", q.Name, e.Dialect)
	p := q.Conn.Project
	for _, rel := range p.Files {
		path := filepath.Join(p.Queries, filepath.FromSlash(rel))
		if path == q.Path {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue // gone since the folder was read
		}
		// Offsets of the text as the editor opening it has it: lines ending in \n.
		text := strings.ReplaceAll(string(data), "\r\n", "\n")
		d.usages = append(d.usages, usagesIn(text, id, path, rel, e.Dialect)...)
	}
	q.a.QueryDialogs().usages.set(d)
}

func usagesView(a Host, d *usagesDialog) {
	jump := func(i int) {
		if i < 0 || i >= len(d.usages) {
			return
		}
		u := d.usages[i]
		d.open.Set(false)
		if u.path == "" {
			d.q.GoTo(u.at)
			return
		}
		a.OpenQueryFile(u.path, u.at)
	}
	indices := make([]int, len(d.usages))
	for i := range indices {
		indices[i] = i
	}
	accent := widgets.WindowAccent()
	widgets.Picker(d.open, func(panel ui.Element) {
		panel.Label("Usages")
		ui.Row().Style(s.Padding(widgets.PadSectionY, widgets.PadSectionX), s.Gap(widgets.Space(widgets.SpaceSM)), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Text(d.name).Style(s.Font(widgets.MonoFont), s.FontWeight(s.Bold))
			files := map[string]bool{}
			for _, u := range d.usages {
				files[u.file] = true
			}
			ui.Textf("used %d time%s, in %d file%s", len(d.usages), widgets.Plural(len(d.usages)), len(files), widgets.Plural(len(files))).
				Style(widgets.FontSize(widgets.TextBody), s.TextColor(widgets.MutedColor()))
		})
		widgets.ChosenRows(func() {
			list := ui.List(indices, func(i int) int { return i }, func(i int, _ ui.ListRow) {
				u := d.usages[i]
				ui.Row().Style(s.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceLG)), s.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
					ui.Textf("%s:%d", u.file, u.line).Style(widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()), s.Width(180), s.SingleLine(true))
					runes := []rune(u.text)
					from, to := max(0, min(u.match[0], len(runes))), max(0, min(u.match[1], len(runes)))
					ui.Spans(func() []ui.Span {
						var spans []ui.Span
						if from > 0 {
							spans = append(spans, ui.Span{Text: string(runes[:from])})
						}
						if to > from {
							spans = append(spans, ui.Span{Text: string(runes[from:to]), Style: s.Of(s.TextColor(accent()), s.FontWeight(700))})
						}
						if to < len(runes) {
							spans = append(spans, ui.Span{Text: string(runes[to:])})
						}
						return spans
					}).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody), s.SingleLine(true), s.Grow(1), s.Shrink(1)).Label(u.text)
				})
			}).Select(d.sel).OnActivate(jump)
			list.AutoFocus().Style(s.MaxHeight(440)).Label("Usages list")
			if len(d.usages) == 0 {
				ui.Text("Not used in the project's query files.").Style(s.TextColor(widgets.MutedColor()), s.Padding(widgets.Pad(widgets.SpaceLG)))
			}
		})
	})
}

// renameForm renames a name everywhere in the editor's text.
type renameForm struct {
	open *ui.Signal[bool]
	q    *Tab
	id   identifier
	name *ui.Signal[string]
	err  *ui.Signal[string]
}

func (q *Tab) askRename() {
	e := q.Editor
	id, ok := identifierAt(e.Text(), e.Caret(), e.Dialect)
	if !ok {
		q.note("Put the caret in a name to rename it.", "", true)
		return
	}
	q.a.QueryDialogs().rename.set(&renameForm{
		open: ui.NewSignal(true),
		q:    q,
		id:   id,
		name: ui.NewSignal(id.name),
		err:  ui.NewSignal(""),
	})
}

// renameInText renames every place a text names what id names, quoting
// the new name where it needs it.
func renameInText(text string, id identifier, name string, d sqltext.Dialect, quote func(string) string) string {
	written := name
	if sqltext.NeedsQuoteIn(name, d) {
		written = quote(name)
	}
	occ := occurrences(text, id, d)
	for i := len(occ) - 1; i >= 0; i-- {
		text = text[:occ[i][0]] + written + text[occ[i][1]:]
	}
	return text
}

func renameView(f *renameForm) {
	q := f.q
	n := len(occurrences(q.Editor.Text(), f.id, q.Editor.Dialect))
	confirm := func() {
		name := strings.TrimSpace(f.name.Peek())
		if name == "" {
			f.err.Set("A name may not be empty.")
			return
		}
		q.Editor.SetText(renameInText(q.Editor.Text(), f.id, name, q.Editor.Dialect, db.DialectOf(q.Conn.Config.Engine).Quote))
		f.open.Set(false)
	}
	widgets.Modal(f.open, widgets.DialogSmall, func() {
		ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle("Rename " + f.id.name)
			ui.TextInput(f.name).OnSubmit(confirm).AutoFocus().Label("New name").Style(s.Font(widgets.MonoFont))
			ui.Textf("Renames its %d place%s in %s, not in the database: the navigator's Rename renames there.", n, widgets.Plural(n), q.Name).
				Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
			ui.Show(func() bool { return f.err.Get() != "" }, func() {
				widgets.FormError(f.err)
			})
			widgets.DialogFooter(f.open, "Rename", confirm)
		})
	})
}
