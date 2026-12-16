package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"dgopher/internal/connection"
	"dgopher/internal/project"
	"dgopher/internal/ui/panes"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"
)

// openQueryFile opens a .sql file of a project in an editor of the
// connection its header names, or of the active one of the project; then,
// when set, goes on with the editor. It opens unconnected, as a restored
// editor does: running connects it, asking then for a password.
func (a *App) openQueryFile(p *project.Project, rel string, then func(*query.Tab)) {
	path := filepath.Join(p.Queries, filepath.FromSlash(rel))
	if t, ok := a.findTab(func(t widgets.Tab) bool { q, ok := t.(*query.Tab); return ok && q.Path == path }); ok {
		if then != nil {
			then(t.(*query.Tab))
		}
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		a.ShowReport(widgets.ErrorReportOf("Could not open "+rel, err))
		return
	}
	text := string(data)
	open := func(cn *connection.Conn) {
		q := a.openFileTab(cn, "", path, text)
		if then != nil {
			then(q)
		}
	}
	cn := a.activeConn()
	if cn != nil && cn.Project != p {
		cn = nil
	}
	id := project.HeaderConnection(text)
	if named := a.connByID(p.Prefix + id); id != "" && named != nil && named.Config.Engine.IsSQL() {
		open(named)
		return
	}
	if cn != nil && !cn.Config.Engine.IsSQL() {
		cn = nil
	}
	if id != "" {
		// The file names a connection the project lacks. Its editor runs
		// nothing until the line names one of the project's, so it opens on
		// any of them, unconnected, for the line to be fixed.
		if cn == nil {
			cn = a.firstSQLConn(p)
		}
		if cn == nil {
			a.ShowError("No connection "+id, rel+" names the connection "+id+", which "+project.File+" of "+p.Name+" does not have. Add a connection to "+p.Name+" to open it.")
			return
		}
		open(cn)
		return
	}
	if cn == nil {
		// Never a guess, such as the project's first connection: it may be
		// production.
		a.ShowError("Which connection?", "Add a line such as\n\n-- connection: "+a.firstProjectSlug(p)+"\n\nat the top of "+rel+", or choose a connection of "+p.Name+" in the sidebar first.")
		return
	}
	open(cn)
}

// OpenQueryFile opens a query file of a project at a byte offset of its
// text with \n line endings, as its editor has it.
func (a *App) OpenQueryFile(path string, at int) {
	for _, p := range a.projects {
		if rel, err := filepath.Rel(p.Queries, path); err == nil && !strings.HasPrefix(rel, "..") {
			a.openQueryFile(p, filepath.ToSlash(rel), func(q *query.Tab) { q.GoTo(at) })
			return
		}
	}
	a.ShowError("Could not open "+filepath.Base(path), "It is in no project's queries folder.")
}

// firstSQLConn is the first connection of a project an editor can use,
// nil for none.
func (a *App) firstSQLConn(p *project.Project) *connection.Conn {
	for _, cn := range a.projectConns(p) {
		if cn.Config.Engine.IsSQL() {
			return cn
		}
	}
	return nil
}

// SwitchConnection reopens an editor's file on another connection of its
// project, in the editor's place, once the user agrees to what closing
// the editor loses. Running connects it.
func (a *App) SwitchConnection(q *query.Tab, id string) {
	cn := a.connByID(q.Conn.Project.Prefix + id)
	if cn == nil || !cn.Config.Engine.IsSQL() {
		return
	}
	pinned := slices.ContainsFunc(a.windows, func(w *window) bool { return w.pinned(q) })
	a.endTab(q, "Switch "+q.Title()+" to "+cn.Config.Name+"?", func(w *window, g *panes.Group, at int) {
		// Closing saved the editor's text, unless the user chose to lose
		// it to the file on disk: the file is what reopens, or the text
		// of an editor whose file was never written.
		text := q.FileText()
		if q.Path != "" {
			switch data, err := os.ReadFile(q.Path); {
			case err == nil:
				text = string(data)
			case !errors.Is(err, os.ErrNotExist):
				a.ShowReport(widgets.ErrorReportOf("Could not open "+q.Name, err))
				return
			}
		}
		nq := query.New(a, cn, "", q.Name, text)
		nq.Path, nq.Saved = q.Path, text
		g.Tabs.Insert(nq, at, pinned)
		w.panes.Focus(g)
		a.setFocusedWindow(w)
	})
}

// openFileTab opens an editor on a file whose text was just read or
// written: as a script, or as a notebook where its header names that
// view (query.New).
func (a *App) openFileTab(cn *connection.Conn, database, path, text string) *query.Tab {
	return a.openFileTabIn(a.focusedWindow(), cn, database, path, text)
}

func (a *App) openFileTabIn(w *window, cn *connection.Conn, database, path, text string) *query.Tab {
	q := query.New(a, cn, database, filepath.Base(path), text)
	q.Path, q.Saved = path, text
	a.addTabTo(w, q)
	return q
}

func (a *App) firstProjectSlug(p *project.Project) string {
	for _, cn := range a.projectConns(p) {
		return strings.TrimPrefix(cn.Config.ID, p.Prefix)
	}
	return "my-database"
}

// newQueryFile opens an editor on a new file of the connection's project,
// query-N.sql, holding text after the connection's header; then, when
// set, goes on with the editor once the connection connects.
func (a *App) newQueryFile(cn *connection.Conn, database, text string, then func(*query.Tab)) {
	// The editor opens at once, connected or not, as a restored one does:
	// a connection that fails leaves it with Retry, not without an editor.
	q := a.createQueryFile(cn, "", database, connection.HeaderLine(cn)+text)
	if q == nil {
		return
	}
	a.Connect(cn, func() {
		if then != nil {
			then(q)
		}
	})
}

// newNotebook opens a new notebook on a connection: a new query file of
// one empty cell, in the notebook view.
func (a *App) newNotebook(cn *connection.Conn) {
	if !cn.Config.Engine.IsSQL() {
		a.ShowError("Not a SQL connection", cn.Config.Name+" runs no SQL: a notebook needs a SQL connection.")
		return
	}
	if q := a.createQueryFile(cn, "", "", connection.HeaderLine(cn)+query.NewNotebookText); q != nil {
		a.Connect(cn, nil)
	}
}

// createQueryFile writes content in the next free query-N.sql of a
// folder of the connection's project's queries, "" for their top, and
// opens an editor on it, which closed with only that removes the file;
// nil when it could not be written.
func (a *App) createQueryFile(cn *connection.Conn, folder, database, content string) *query.Tab {
	return a.createQueryFileIn(a.focusedWindow(), cn, folder, database, content)
}

func (a *App) createQueryFileIn(w *window, cn *connection.Conn, folder, database, content string) *query.Tab {
	p := cn.Project
	dir := queriesSection.path(p, folder)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		a.ShowReport(widgets.ErrorReportOf("Could not create the queries folder", err))
		return nil
	}
	var path string
	for n := 1; ; n++ {
		path = filepath.Join(dir, fmt.Sprintf("query-%d.sql", n))
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err == nil {
			_, err = f.WriteString(content)
			err = errors.Join(err, f.Close())
		}
		if err != nil {
			a.ShowReport(widgets.ErrorReportOf("Could not create the query file", err))
			return nil
		}
		break
	}
	// Listed before the scan finds it, so that the navigator can choose
	// it as the editor opens. Files is replaced, never changed: a scan
	// may hold the old one.
	if rel, _ := queriesSection.rel(p, path); !slices.Contains(p.Files, rel) {
		i, _ := slices.BinarySearch(p.Files, rel)
		p.Files = slices.Insert(slices.Clone(p.Files), i, rel)
		a.bumpProjects()
	}
	a.invalidateBookmarkMissing()
	a.ScanQueries(p, true)
	q := a.openFileTabIn(w, cn, database, path, content)
	q.Created = content
	return q
}

// duplicateQuery opens a copy of an editor in a new file of its project,
// with its text as it is now, on its connection and database; a text
// that names no connection takes the line naming the editor's. The copy
// keeps its file when closed untouched: it may hold the only copy of what
// the editor had, as when the editor then took its file's text instead.
func (a *App) duplicateQuery(q *query.Tab) {
	a.duplicateQueryIn(a.focusedWindow(), q)
}

func (a *App) duplicateQueryIn(w *window, q *query.Tab) {
	a.copyQueryIn(w, q.Conn, q.Database, q.FileText()) // its header names its view
}

// duplicateQueryFile opens a copy of a project's query file, as Duplicate
// does an editor's: of what its open editor holds, else of the file, on
// the connection its line names, else the project's first one, without
// opening the original.
func (a *App) duplicateQueryFile(p *project.Project, rel string) {
	path := filepath.Join(p.Queries, filepath.FromSlash(rel))
	if t, ok := a.findTab(func(t widgets.Tab) bool { q, ok := t.(*query.Tab); return ok && q.Path == path }); ok {
		a.duplicateQuery(t.(*query.Tab))
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		a.ShowReport(widgets.ErrorReportOf("Could not duplicate "+rel, err))
		return
	}
	text := string(data)
	cn := a.connByID(p.Prefix + project.HeaderConnection(text))
	if cn == nil || !cn.Config.Engine.IsSQL() {
		cn = a.firstSQLConn(p)
	}
	if cn == nil {
		a.ShowError("Could not duplicate "+rel, "Add a connection to "+p.Name+" first: the copy opens in an editor of one.")
		return
	}
	a.copyQuery(cn, "", text)
}

// copyQuery opens text in a new query file of the connection's project; a
// text that names no connection takes the line naming cn.
func (a *App) copyQuery(cn *connection.Conn, database, text string) {
	a.copyQueryIn(a.focusedWindow(), cn, database, text)
}

func (a *App) copyQueryIn(w *window, cn *connection.Conn, database, text string) {
	if project.HeaderConnection(text) == "" {
		text = connection.HeaderLine(cn) + text
	}
	if d := a.createQueryFileIn(w, cn, "", database, text); d != nil {
		d.Created = ""
	}
}
