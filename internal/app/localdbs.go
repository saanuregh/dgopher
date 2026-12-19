package app

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/localdb"
	"dgopher/internal/project"
	"dgopher/internal/ui/widgets"
)

// localTimeout bounds a search for local databases; the containers'
// engines are given less inside it (localdb.All).
const localTimeout = 3 * time.Second

// findLocal finds the databases of a project's files and this computer's
// containers; nil p reads the containers alone. Off the UI thread.
func findLocal(p *project.Project) localdb.Result {
	ctx, cancel := context.WithTimeout(context.Background(), localTimeout)
	defer cancel()
	dir := ""
	if p != nil {
		dir = p.Dir
	}
	return localdb.All(ctx, dir, localdb.Endpoints())
}

// localProject is the project Find Local Databases reads and adds to:
// the current one, else the first that can take a connection; nil for
// none, when only containers are read.
func (a *App) localProject() *project.Project {
	if p := a.currentProject(); p != nil && p.Err == "" {
		return p
	}
	if ps := a.usableProjects(); len(ps) > 0 {
		return ps[0]
	}
	return nil
}

// openLocalDatabases lists the databases found for p, to add one through
// the connection sheet. The rows land at once, when the search ends, so
// the chosen row never moves under the keys.
func (a *App) openLocalDatabases(p *project.Project) {
	p = a.listedProject(p)
	where := "on this computer"
	if p != nil {
		where = "in " + a.projectLabel(p)
	}
	picker := newPaletteState()
	picker.label = "Local databases"
	picker.hint = "Add a database found " + where + "…"
	picker.message = "Looking for databases " + where + " and running containers…"
	a.dialogSlots.palette.Set(picker)
	a.Background(func() func() {
		res := findLocal(p)
		return func() {
			if a.dialogSlots.palette.Peek() != picker {
				return
			}
			found, saved := a.unsavedFound(p, res.Found)
			for _, f := range found {
				picker.items = append(picker.items, a.foundRow(p, f))
			}
			picker.message = localMessage(where, len(found), saved, res.Notes)
			picker.shownQ = "\x00"
			picker.ver.Set(picker.ver.Peek() + 1)
		}
	})
}

// unsavedFound are the servers found that p has no connection to yet,
// and how many it has.
func (a *App) unsavedFound(p *project.Project, found []localdb.Found) (out []localdb.Found, saved int) {
	var configs []db.Config
	if p != nil {
		configs = a.ProjectConfigs(p)
	}
	for _, f := range found {
		if hasServer(configs, &f.Config) {
			saved++
			continue
		}
		out = append(out, f)
	}
	return out, saved
}

func hasServer(configs []db.Config, cfg *db.Config) bool {
	for i := range configs {
		if localdb.Same(&configs[i], cfg) {
			return true
		}
	}
	return false
}

// foundRow is a picker's row of a found server: where it is, its engine
// and user, and where it was found, all of which the filter searches.
func (a *App) foundRow(p *project.Project, f localdb.Found) paletteItem {
	cfg := &f.Config
	detail := []string{cfg.Engine.Label()}
	if cfg.User != "" {
		detail = append(detail, cfg.User)
	}
	detail = append(detail, sourcesShort(f.Sources))
	row := paletteItem{title: foundAddress(cfg), engine: cfg.Engine, run: func() { a.openFoundConnection(p, f) }}
	if remote(cfg) {
		detail = append([]string{"remote"}, detail...)
		row.engine, row.icon = "", widgets.IconAlert
	}
	row.detail = strings.Join(detail, " · ")
	return row
}

// foundAddress is where a found server is: host:port/database.
func foundAddress(cfg *db.Config) string {
	at := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.EffectivePort()))
	if cfg.Database != "" {
		at += "/" + cfg.Database
	}
	return at
}

// sourcesShort is the first place a server was found and how many more:
// ".env: DATABASE_URL +2".
func sourcesShort(sources []localdb.Source) string {
	if len(sources) == 0 {
		return ""
	}
	s := sources[0].String()
	if n := len(sources) - 1; n > 0 {
		s += " +" + strconv.Itoa(n)
	}
	return s
}

// localMessage is the picker's line under its rows: why there are none,
// those hidden as saved, and what was seen but cannot be offered.
func localMessage(where string, found, saved int, notes []string) string {
	var parts []string
	if found == 0 && saved == 0 {
		parts = append(parts, "Nothing found "+where+": no compose service or database URL, and no Docker or Podman container.")
	}
	switch {
	case saved == 1:
		parts = append(parts, "1 is saved already.")
	case saved > 1:
		parts = append(parts, strconv.Itoa(saved)+" are saved already.")
	}
	parts = append(parts, notes...)
	return strings.Join(parts, " · ")
}

// listedProject is p as the sidebar lists it now, nil when it was removed
// or cannot be read: a toast's action may come after a reload, whose
// project object is another, and saving into the old one would write its
// file without the connections it had.
func (a *App) listedProject(p *project.Project) *project.Project {
	if p == nil {
		return nil
	}
	if live := a.projectByDir(p.Dir); live != nil && live.Err == "" {
		return live
	}
	return nil
}

// openFoundConnection opens the connection sheet filled in with a found
// server, in p: nothing is saved until the sheet's Save, which keeps the
// password in the keychain as for a typed one.
func (a *App) openFoundConnection(p *project.Project, f localdb.Found) {
	p = a.listedProject(p)
	a.openConnForm(nil)
	form := a.dialogSlots.connForm.Peek()
	if form == nil {
		return
	}
	if p != nil {
		form.project, form.projectSel, form.saveIn = p, a.projectLabel(p), ""
	}
	form.fill(&f.Config)
	var in []string
	for _, s := range f.Sources {
		in = append(in, s.String())
	}
	form.foundIn = strings.Join(in, ", ")
	form.focusSearch, form.focus = false, firstField(f.Config.Engine)
	form.sync()
	form.bumpFocus()
}

// offerLocalDatabases tells, once a folder is listed, of the servers on
// this computer its compose and .env files name and it has no connection
// to. It reads only the files: a container any project may use is not
// this folder's news.
func (a *App) offerLocalDatabases(p *project.Project) {
	if a.shuttingDown.Load() {
		return
	}
	dir := p.Dir
	a.Background(func() func() {
		res, ok := a.scanLocalDatabases(dir)
		if !ok {
			return nil
		}
		return func() {
			found, _ := a.unsavedFound(p, res.Found)
			var local []localdb.Found
			for _, f := range found {
				if !remote(&f.Config) {
					local = append(local, f)
				}
			}
			switch len(local) {
			case 0:
			case 1:
				f := local[0]
				a.Toast(fmt.Sprintf("Found %s on %s in %s.", f.Config.Engine.Label(), foundAddress(&f.Config), a.projectLabel(p)), "Add…",
					func() { a.openFoundConnection(p, f) })
			default:
				a.Toast(fmt.Sprintf("Found %d local databases in %s.", len(local), a.projectLabel(p)), "Show…", func() { a.openLocalDatabases(p) })
			}
		}
	})
}

func (a *App) scanLocalDatabases(dir string) (localdb.Result, bool) {
	a.projectFiles.scanMu.RLock()
	defer a.projectFiles.scanMu.RUnlock()
	if a.shuttingDown.Load() {
		return localdb.Result{}, false
	}
	return localdb.Files(dir), true
}
