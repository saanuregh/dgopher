package app

import (
	"os"
	"path/filepath"
	"strings"

	"dgopher/internal/cloudstorage"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/fileimport"
	"dgopher/internal/project"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// openDropped opens files dropped on the window, by their kind: database
// files as connections, SQL as editors, data files queried by DuckDB.
func (a *App) openDropped(paths []string) {
	for _, p := range paths {
		if cloudstorage.IsURL(p) {
			a.openURL(a.currentProject(), p)
			continue
		}
		switch strings.ToLower(filepath.Ext(p)) {
		case ".sqlite", ".sqlite3", ".db", ".db3":
			a.openFileDatabase(db.SQLite, p)
		case ".duckdb", ".ddb":
			a.openFileDatabase(db.DuckDB, p)
		case ".sql":
			data, err := os.ReadFile(p)
			if err != nil {
				a.ShowReport(widgets.ErrorReportOf("Could not open "+filepath.Base(p), err))
				continue
			}
			cn := a.activeConn()
			if cn == nil || !cn.Config.Engine.IsSQL() {
				a.ShowError("Which connection?", "Choose a connection in the navigator, then drop "+filepath.Base(p)+" again.")
				continue
			}
			text := string(data)
			path := p
			a.Connect(cn, func() {
				q := query.New(a, cn, "", filepath.Base(path), text)
				q.Path, q.Saved = path, text
				a.AddTab(q)
				addRecent(path)
			})
		default:
			format, ok := fileimport.FormatOf(p)
			if !ok {
				a.ShowError("Not a file DGopher opens", filepath.Base(p)+": drop a SQLite or DuckDB database, a .sql script, a CSV, Parquet or JSON file, or an Excel or XML file to import.")
				continue
			}
			if format.Reader() != "" {
				a.queryDataFile(p, format)
				continue
			}
			// DuckDB reads neither Excel nor XML in place: they become a table.
			cn := a.activeConn()
			if cn == nil || !cn.Config.Engine.IsSQL() {
				a.ShowError("Which connection?", "Choose a connection in the navigator, then drop "+filepath.Base(p)+" again: it is imported into a new table there.")
				continue
			}
			path := p
			a.Connect(cn, func() { a.openImportOf(cn, "", cn.DefaultSchema, nil, path) })
		}
	}
}

// openFileDatabase connects to a database file, adding it once.
func (a *App) openFileDatabase(e db.Engine, path string) {
	for _, cn := range a.conns {
		if cn.Config.Engine == e && cn.Config.Database == path {
			a.activate(navNode{kind: nodeConn, conn: cn.Config.ID})
			addRecent(path)
			return
		}
	}
	a.withProject(func(p *project.Project) {
		cn := a.addConn(p, db.Config{Name: filepath.Base(path), Engine: e, Database: path, Env: db.Development})
		if cn == nil {
			return
		}
		a.activate(navNode{kind: nodeConn, conn: cn.Config.ID})
		addRecent(path)
	})
}

// queryDataFile opens an editor querying a data file with an in-memory
// DuckDB, which reads CSV, Parquet and JSON itself, from a local path or
// a URL.
func (a *App) queryDataFile(path string, format fileimport.Format) {
	a.withProject(func(p *project.Project) { a.queryDataFileIn(p, path, format) })
}

func (a *App) queryDataFileIn(p *project.Project, path string, format fileimport.Format) {
	cn := a.filesConnection(p)
	if cn == nil {
		return
	}
	name, lit := filepath.Base(path), db.Literal(db.DuckDB, fileimport.EscapeGlob(path))
	url := cloudstorage.IsURL(path)
	if url {
		// A URL's glob is DuckDB's pattern, as typed. Its query string,
		// where a pre-signed URL keeps its signature, is left out of the
		// comment and the editor's name.
		name, lit = cloudstorage.WithoutQuery(path), db.Literal(db.DuckDB, path)
	}
	// The name goes in a comment: a newline in it would end the comment
	// and run what follows, as this editor runs at once.
	text := sqltext.LineComment(name+", read in place by DuckDB") + "\nSELECT *\nFROM " + format.Reader() + "(" + lit + ")\nLIMIT 1000;\n"
	if url && cloudstorage.WithoutQuery(path) != path {
		// A pre-signed URL's signature would stay in a query file of the
		// project, which may be committed: its editor keeps no file, and
		// asks before closing what was typed in it (query.Tab.Mark).
		text = connection.HeaderLine(cn) + text
		q := query.New(a, cn, "", cloudstorage.DisplayName(path), text)
		q.Created = text
		q.NoFileWhy = "Not saved to a file: the URL carries a signature"
		a.AddTab(q)
		a.Connect(cn, func() { q.Run(query.RunScript) })
		return
	}
	a.newQueryFile(cn, "", text, func(q *query.Tab) {
		if url {
			q.Name = cloudstorage.DisplayName(path)
		}
		q.Run(query.RunScript)
	})
}

// filesConnection is p's in-memory DuckDB, Files (DuckDB), added when p
// has none; nil when it cannot be added.
func (a *App) filesConnection(p *project.Project) *connection.Conn {
	var cn *connection.Conn
	for _, c := range a.projectConns(p) {
		if c.Config.Engine == db.DuckDB && c.Config.Database == ":memory:" {
			cn = c
		}
	}
	if cn == nil {
		cn = a.addConn(p, db.Config{Name: "Files (DuckDB)", Engine: db.DuckDB, Database: ":memory:", Env: db.Development})
	}
	return cn
}

// dropZone takes files dropped anywhere on the window, and shows where
// they would go while they are dragged over it.
func (a *App) dropZone(root ui.Element) {
	over := ui.NewSignal(false)
	root.OnFileDrop(a.openDropped).OnFileDragOver(over.Set)
	ui.Show(over, func() {
		ui.Overlay(func() {
			ui.Column().Style(
				s.Position(s.Absolute), s.Left(12), s.Top(12), s.Right(12), s.Bottom(12),
				s.Align(s.Center), s.Justify(s.Center), s.Gap(widgets.Space(widgets.SpaceSM)), s.Radius(widgets.RadiusLarge),
				s.BorderWidth(2), s.BorderColor(s.Palette.Accent), s.BorderStyle(s.Dashed),
				s.Background(widgets.TintSubtle(s.Palette.Accent)),
			).PassThrough(true).Children(func() {
				// Each part passes the pointer too: a drop on one goes to
				// the window, not to the overlay.
				ui.Icon(widgets.IconDownload).Style(s.FontSize(widgets.IconDisplay), s.TextColor(s.Palette.Accent)).PassThrough(true)
				ui.Text("Drop to open").Style(widgets.FontSize(widgets.TextTitle), s.FontWeight(s.Bold)).PassThrough(true)
				ui.Text("SQLite or DuckDB databases, .sql scripts, CSV, Parquet or JSON files to query, Excel or XML files to import").Style(s.TextColor(widgets.MutedColor())).PassThrough(true)
			})
		})
	})
}
