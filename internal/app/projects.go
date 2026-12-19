package app

import (
	"fmt"
	"log"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"
)

// projectFiles are what the app keeps of the projects' files.
type projectFiles struct {
	// queryWatches follow the projects' query folders; a project without
	// one has its folder walked every few seconds instead.
	queryWatches map[*project.Project]query.FileWatch
	// queryWatchAt is when to try watching a project's folder again after
	// it could not be: a folder too big to watch is not walked at each poll.
	queryWatchAt map[*project.Project]time.Time
	// fileLists are the projects' dashboards and models, by folder: a
	// menu asks for them each frame it shows.
	fileLists map[string]readFiles
	// bookmarkLists are the projects' bookmarks, by project folder.
	bookmarkLists map[string]bookmarkList
	// bookmarkMissing caches os.Stat existence checks for bookmarked
	// files, keyed by resolved path, with a short TTL.
	bookmarkMissing map[string]bookmarkFileStat
	// now overrides time.Now for file-cache TTL tests; nil uses time.Now.
	now func() time.Time
	// scanMu keeps background ScanQueries reads (RLock) from holding open
	// handles inside project folders while rename/delete (Lock) runs, which
	// fails with a sharing violation on Windows.
	scanMu sync.RWMutex
}

// loadProjects lists the projects of the last run, those that fail too.
func (a *App) loadProjects() {
	for _, dir := range a.settings.Projects {
		p, pc, err := project.Load(dir, false)
		if err != nil {
			log.Println("project:", err)
			p.Err = err.Error()
		}
		a.adoptProject(p, pc, len(a.projects))
	}
}

// addProject lists a project folder in the sidebar, creating its
// dgopher.json when it has none; a folder listed already is selected.
func (a *App) addProject(dir string) (*project.Project, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if p := a.projectByDir(dir); p != nil {
		a.selectProject(p)
		return p, nil
	}
	p, pc, err := project.Load(dir, true)
	if err != nil {
		return nil, err
	}
	a.adoptProject(p, pc, len(a.projects))
	a.settings.Projects = append(a.settings.Projects, dir)
	a.SaveSettings()
	a.restoreWorkspace(p)
	a.selectProject(p)
	a.offerLocalDatabases(p)
	return p, nil
}

func (a *App) projectByDir(dir string) *project.Project {
	for _, p := range a.projects {
		if p.Dir == dir {
			return p
		}
	}
	return nil
}

// ProjectConfigs are the configurations of the project's connections, as
// its file keeps them.
func (a *App) ProjectConfigs(p *project.Project) []db.Config {
	var out []db.Config
	for _, cn := range a.projectConns(p) {
		out = append(out, cn.Config)
	}
	return out
}

// ProjectConns are the connections of a project.
func (a *App) ProjectConns(p *project.Project) []*connection.Conn { return a.projectConns(p) }

func (a *App) projectConns(p *project.Project) []*connection.Conn {
	var out []*connection.Conn
	for _, cn := range a.conns {
		if cn.Project == p {
			out = append(out, cn)
		}
	}
	return out
}

// adoptProject puts a read project in the app at index i.
func (a *App) adoptProject(p *project.Project, pc project.Config, i int) {
	a.projects = slices.Insert(a.projects, i, p)
	if p.Err != "" {
		a.bumpProjects()
		return
	}
	a.audit.mu.Lock()
	a.audit.projects[p.Prefix] = p
	a.audit.mu.Unlock()
	if p.Audit != nil && a.settings.AuditRetentionDays > 0 {
		p.Audit.SetRetentionDays(a.settings.AuditRetentionDays)
	}
	for _, cfg := range pc.Connections {
		if cfg.ID == "" {
			cfg.ID = project.Slug(cfg.Name)
		}
		// Whatever a file says, it holds no secrets, and an environment
		// it misspells is production.
		cfg = withoutSecrets(cfg)
		cfg.Env = db.NormalizeEnvironment(cfg.Env)
		cfg.ID = p.Prefix + cfg.ID
		if cfg.Engine.IsFile() {
			cfg.Database = p.ResolvePath(cfg.Database)
		}
		cn := &connection.Conn{Config: cfg, Project: p}
		cn.Reset()
		a.ensureConnSig(cn)
		a.conns = append(a.conns, cn)
	}
	a.bumpConns()
	a.bumpProjects()
	a.ScanQueries(p, true)
}

// removeProject takes a project off the sidebar, once the user agrees to
// close its tabs. Its folder is not touched.
func (a *App) removeProject(p *project.Project) {
	a.requestEnd(endRemove, "Remove "+p.Name+" from the sidebar?", "Remove", a.projectTabs(p), a.projectConns(p), func() { a.dropProject(p) })
}

// dropProject forgets a project: its connections, tabs (its dashboards
// and data models too) and audit log. When any connection or tab has
// background teardown running, the project stays routed in the audit map
// until that teardown completes, without blocking the UI thread.
func (a *App) dropProject(p *project.Project) int {
	if p.Err == "" {
		a.saveWorkspaceOf(p)
	}
	var connWaits []<-chan struct{}
	for i := len(a.conns) - 1; i >= 0; i-- {
		if a.conns[i].Project == p {
			cn := a.conns[i]
			if done := a.closeConnection(cn); done != nil {
				connWaits = append(connWaits, done)
			}
			a.forgetConnSig(cn)
			a.conns = slices.Delete(a.conns, i, i+1)
		}
	}
	var tabWaits []<-chan struct{}
	for _, t := range a.projectTabs(p) {
		if done := a.closeAndRemoveTab(t); done != nil {
			tabWaits = append(tabWaits, done)
		}
	}
	if w := a.projectFiles.queryWatches[p]; w != nil {
		w.Close()
		delete(a.projectFiles.queryWatches, p)
	}
	delete(a.projectFiles.queryWatchAt, p)
	i := slices.Index(a.projects, p)
	if i >= 0 {
		a.projects = slices.Delete(a.projects, i, i+1)
	}
	a.bumpConns()
	a.bumpProjects()
	a.settings.Projects = slices.DeleteFunc(a.settings.Projects, func(d string) bool { return d == p.Dir })
	a.SaveSettings()
	finish := func() {
		a.audit.mu.Lock()
		if a.audit.projects[p.Prefix] == p {
			delete(a.audit.projects, p.Prefix)
		}
		a.audit.mu.Unlock()
		_ = p.Close()
	}
	if len(connWaits) == 0 && len(tabWaits) == 0 {
		finish()
		return i
	}
	a.draining.Add(1)
	go func() {
		defer a.draining.Done()
		defer host.RecoverBackground(a.Post, a.ShowReport, nil)
		defer finish()
		for _, done := range connWaits {
			<-done
		}
		waitTabClose(tabWaits)
	}()
	return i
}

// reloadProject reads a project's folder again, as after a git pull,
// once its tabs may close: they open again on the project read anew.
func (a *App) reloadProject(p *project.Project) {
	a.requestEnd(endReload, "Reload "+p.Name+"?", "Reload", a.projectTabs(p), a.projectConns(p), func() {
		i := a.dropProject(p)
		q, pc, err := project.Load(p.Dir, false)
		if err != nil {
			q.Err = err.Error()
		}
		a.adoptProject(q, pc, max(i, 0))
		a.settings.Projects = slices.Insert(a.settings.Projects, min(max(i, 0), len(a.settings.Projects)), p.Dir)
		a.SaveSettings()
		if err == nil {
			a.restoreWorkspace(q)
		}
	})
}

// currentProject is the project of the connection in front or chosen in
// the sidebar, else of the project chosen in the sidebar, else the only
// one; nil when there is none to choose.
func (a *App) currentProject() *project.Project {
	if cn := a.activeConn(); cn != nil {
		return cn.Project
	}
	// The row chosen in the pane that had the keys last, then the other's.
	panes := a.nav.panes()
	if a.nav.inFiles {
		panes[0], panes[1] = panes[1], panes[0]
	}
	for _, pane := range panes {
		if n, ok := pane.chosen(); ok {
			if p := a.projectByDir(n.projectDir); p != nil {
				return p
			}
		}
	}
	if len(a.projects) == 1 {
		return a.projects[0]
	}
	return nil
}

// withProject runs then with the current project. Without one, it asks
// for a new project when there is none, or for a choice in the sidebar.
func (a *App) withProject(then func(*project.Project)) {
	if p := a.currentProject(); p != nil && p.Err == "" {
		then(p)
		return
	}
	if len(a.projects) == 0 {
		a.openNewProject(then)
		return
	}
	a.ShowError("Which project?", "Choose a project in the sidebar first: every connection belongs to one.")
}

// saveProject writes a project's connections and snippets back to its
// file, in an order that changes only when they do.
func (a *App) saveProject(p *project.Project) {
	if err := p.Save(a.ProjectConfigs(p)); err != nil {
		a.ShowReport(widgets.ErrorReportOf("Could not save "+project.File+" of "+p.Name, err))
	}
}

// uniqueConnID returns an ID for a new connection of a project.
func (a *App) uniqueConnID(p *project.Project, name string) string {
	return p.Prefix + a.idFromName(p, name, nil)
}

// idFromName is the ID a name gives a connection of a project, as the
// project's file keeps it: numbered when another connection than self
// has it.
func (a *App) idFromName(p *project.Project, name string, self *connection.Conn) string {
	base := project.Slug(name)
	id := base
	for n := 2; ; n++ {
		if other := a.connByID(p.Prefix + id); other == nil || other == self {
			return id
		}
		id = fmt.Sprintf("%s-%d", base, n)
	}
}

// addConn adds a connection the user made to a project. The user chose
// where it goes, so it is trusted: only connections that arrive in the
// file from someone else are asked about. It returns nil, having said
// why, when the project's file may not be written.
func (a *App) addConn(p *project.Project, cfg db.Config) *connection.Conn {
	if err := p.Writable(); err != nil {
		a.ShowReport(widgets.ErrorReportOf("Could not save "+project.File+" of "+p.Name, err))
		return nil
	}
	cfg.ID = a.uniqueConnID(p, cfg.Name)
	cn := &connection.Conn{Config: cfg, Project: p}
	cn.Reset()
	a.ensureConnSig(cn)
	a.conns = append(a.conns, cn)
	a.bumpConns()
	a.trust(cn)
	a.saveProject(p)
	return cn
}
