package app

import (
	"log"
	"path/filepath"
	"slices"

	"dgopher/internal/cloudstorage"
	"dgopher/internal/project"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// MyGo's recent documents, which tests replace: they need a running app.
var (
	addRecentDocument    = mygo.App.AddRecentDocument
	recentDocuments      = mygo.App.RecentDocuments
	clearRecentDocuments = mygo.App.ClearRecentDocuments
)

// addRecent records a file the user opened with MyGo's recent documents.
func addRecent(path string) {
	if err := addRecentDocument(path); err != nil {
		log.Println("recent documents:", err)
	}
}

// recentURLsFile keeps, in a project's own folder, the URLs opened last,
// newest first: MyGo's recent documents keep local files only, as they
// drop a path that is not there.
const recentURLsFile = "recent-urls.json"

const recentURLsKept = 20

func loadRecentURLs(p *project.Project) []string {
	var kept []string
	if p == nil || p.Local == nil || p.Local.LoadJSON(recentURLsFile, &kept) != nil {
		return nil
	}
	return kept
}

// recordRecentURL moves url to the front of p's recent URLs, without its
// query string, where pre-signed URLs carry their signature.
func (a *App) recordRecentURL(p *project.Project, url string) {
	if p == nil || p.Local == nil {
		return
	}
	url = cloudstorage.WithoutQuery(url)
	kept := slices.DeleteFunc(loadRecentURLs(p), func(u string) bool { return u == url })
	kept = slices.Insert(kept, 0, url)
	if len(kept) > recentURLsKept {
		kept = kept[:recentURLsKept]
	}
	if err := p.Local.SaveJSON(recentURLsFile, kept); err != nil {
		a.noteReport(widgets.ErrorReportOf("Could not keep the recent URLs", err)) // a hint for Open URL: no dialog over the editor opened
	}
}

// recentMenu is the title bar's Open Recent: the system's menu bar has
// MyGo's own. The current project's URLs follow the files, and open as
// Open URL opens them.
func (a *App) recentMenu(m *ui.Menu) {
	paths := recentDocuments()
	for _, p := range paths {
		m.Item(filepath.Base(p)).OnClick(func() {
			a.openDropped([]string{p})
		})
	}
	p := a.currentProject()
	urls := loadRecentURLs(p)
	if len(paths) > 0 && len(urls) > 0 {
		m.Separator()
	}
	for _, u := range urls {
		m.Item(u).OnClick(func() {
			a.openURL(p, u)
		})
	}
	if len(paths)+len(urls) > 0 {
		m.Separator()
	}
	widgets.MenuItem(m.Item("Clear Recent"), widgets.When(len(paths)+len(urls) == 0, "No recent files or URLs")).OnClick(func() {
		if err := clearRecentDocuments(); err != nil {
			log.Println("recent documents:", err)
		}
		if p != nil && p.Local != nil && len(urls) > 0 {
			if err := p.Local.SaveJSON(recentURLsFile, []string{}); err != nil {
				log.Println("recent URLs:", err)
			}
		}
	})
}
