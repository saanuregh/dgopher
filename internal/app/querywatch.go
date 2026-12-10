package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"dgopher/internal/project"
	"dgopher/internal/ui/query"
	"github.com/egoist/mygo"
)

// ScanQueries lists the .sql files of the project: when its folder
// changes, or, when it cannot be watched, every few seconds.
func (a *App) ScanQueries(p *project.Project, now bool) {
	if p.Err != "" || !now && (a.queryWatches[p] != nil || time.Since(p.Scanned) < 3*time.Second) {
		return
	}
	a.watchQueries(p)
	p.Scanned = time.Now()
	root, known := p.Queries, p.FileConnections // replaced, never changed
	a.Background(func() func() {
		listed, err := project.List(root, ".sql")
		connections := map[string]project.FileConnection{}
		for _, rel := range listed.Files {
			connections[rel] = fileConnection(filepath.Join(root, filepath.FromSlash(rel)), known[rel])
		}
		return func() {
			if pl := a.palette; pl != nil && !slices.Equal(p.Files, listed.Files) {
				// Files added since the palette opened are offered too.
				defer func() { pl.items, pl.shownQ = a.paletteItems(pl.tables), "\x00" }()
			}
			p.Files, p.QueryFolders, p.FileConnections = listed.Files, listed.Folders, connections
			p.ScanErr = ""
			if err != nil {
				p.ScanErr = err.Error()
			}
		}
	})
}

// watchProjects follows the query folders of the projects loaded before
// the app was ready to watch them.
func (a *App) watchProjects() {
	for _, p := range a.projects {
		a.watchQueries(p)
	}
}

// watchQueries starts following the project's query folder, unless it is
// followed already or gone from the sidebar.
func (a *App) watchQueries(p *project.Project) {
	if a.queryWatches[p] != nil || !slices.Contains(a.projects, p) || time.Now().Before(a.queryWatchAt[p]) {
		return
	}
	w, err := query.WatchFiles(context.Background(), p.Queries, mygo.FileWatchOptions{
		Recursive: true,
		Ignore: func(rel string, isDir bool) bool {
			return isDir && rel != "." && strings.HasPrefix(path.Base(rel), ".")
		},
	})
	if errors.Is(err, query.ErrNotReady) {
		return // watchProjects starts it
	}
	if err != nil {
		if a.queryWatchAt == nil {
			a.queryWatchAt = map[*project.Project]time.Time{}
		}
		a.queryWatchAt[p] = time.Now().Add(time.Minute)
		return
	}
	if a.queryWatches == nil {
		a.queryWatches = map[*project.Project]query.FileWatch{}
	}
	a.queryWatches[p] = w
	query.Follow(w, a.Post, a.ShowReport, func() {
		if a.queryWatches[p] == w {
			a.ScanQueries(p, true)
		}
	}, func() {
		if a.queryWatches[p] == w {
			delete(a.queryWatches, p)
		}
	})
}

// fileConnection is the connection a query file's header names, read
// again only when the file changed since was.
func fileConnection(path string, was project.FileConnection) project.FileConnection {
	info, err := os.Stat(path)
	if err != nil {
		return project.FileConnection{}
	}
	if info.ModTime().Equal(was.Mod) && info.Size() == was.Size {
		return was
	}
	now := project.FileConnection{Mod: info.ModTime(), Size: info.Size()}
	f, err := os.Open(path)
	if err != nil {
		return now
	}
	defer f.Close()
	head := make([]byte, 4096) // more than the header's lines take
	n, _ := io.ReadFull(f, head)
	now.ID = project.HeaderConnection(string(head[:n]))
	return now
}
