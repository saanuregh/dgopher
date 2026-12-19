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
	if a.shuttingDown.Load() || p.Err != "" || !now && (a.projectFiles.queryWatches[p] != nil || time.Since(p.Scanned) < 3*time.Second) {
		return
	}
	a.watchQueries(p)
	p.Scanned = time.Now()
	root, known := p.Queries, p.FileConnections // replaced, never changed
	a.Background(func() func() {
		listed, connections, err, ok := a.scanQueryDir(root, known)
		if !ok {
			return nil
		}
		return func() {
			if pl := a.dialogSlots.palette.Peek(); pl != nil && !slices.Equal(p.Files, listed.Files) {
				// Files added since the palette opened are offered too.
				defer func() { pl.refreshFiles(a) }()
			}
			p.Files, p.QueryFolders, p.FileConnections = listed.Files, listed.Folders, connections
			p.ScanErr = ""
			if err != nil {
				p.ScanErr = err.Error()
			}
			a.bumpProjects()
		}
	})
}

func (a *App) scanQueryDir(root string, known map[string]project.FileConnection) (project.Listing, map[string]project.FileConnection, error, bool) {
	a.projectFiles.scanMu.RLock()
	defer a.projectFiles.scanMu.RUnlock()
	if a.shuttingDown.Load() {
		return project.Listing{}, nil, nil, false
	}
	listed, err := project.List(root, ".sql")
	connections := map[string]project.FileConnection{}
	for _, rel := range listed.Files {
		connections[rel] = fileConnection(filepath.Join(root, filepath.FromSlash(rel)), known[rel])
	}
	return listed, connections, err, true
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
	if a.projectFiles.queryWatches[p] != nil || !slices.Contains(a.projects, p) || time.Now().Before(a.projectFiles.queryWatchAt[p]) {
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
		if a.projectFiles.queryWatchAt == nil {
			a.projectFiles.queryWatchAt = map[*project.Project]time.Time{}
		}
		a.projectFiles.queryWatchAt[p] = time.Now().Add(time.Minute)
		return
	}
	if a.projectFiles.queryWatches == nil {
		a.projectFiles.queryWatches = map[*project.Project]query.FileWatch{}
	}
	a.projectFiles.queryWatches[p] = w
	query.Follow(w, a.Post, a.ShowReport, func() {
		if a.projectFiles.queryWatches[p] == w {
			a.ScanQueries(p, true)
		}
	}, func() {
		if a.projectFiles.queryWatches[p] == w {
			delete(a.projectFiles.queryWatches, p)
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
