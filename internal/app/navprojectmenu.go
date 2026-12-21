package app

import (
	"dgopher/internal/keymap"
	"dgopher/internal/project"
	"dgopher/internal/ui/host"

	"github.com/egoist/mygo/ui"
)

// projectMenu is the context menu of a project's own nodes.
func (a *App) projectMenu(m *ui.Menu, n navNode) {
	p := a.projectByDir(n.projectDir)
	if p == nil {
		return
	}
	switch n.kind {
	case nodeConnFolder:
		if p.Err == "" {
			a.connFolderMenu(m, p, n)
		}
		return
	case nodeFileFolder:
		if p.Err == "" {
			a.fileFolderMenu(m, p, n)
		}
		return
	case nodeBookmark:
		if p.Err == "" {
			a.bookmarkMenu(m, p, n)
		}
		return
	case nodeCredential, nodeBucketFolder, nodeBucketFile:
		if p.Err == "" {
			a.storageMenu(m, p, n)
		}
		return
	}
	if p.Err == "" {
		// The sidebar lists what is there: the menu makes more.
		for _, kind := range []nodeKind{nodeConnections, nodeStorage, nodeDashboards, nodeModels, nodeQueries} {
			if label, run := a.sectionNew(p, kind); label != "" {
				run := run
				m.Item(label).OnClick(run)
			}
		}
		if n.kind == nodeProject || n.kind == nodeConnections {
			m.Item("New Folder…").OnClick(func() {
				a.askNewFolder(p, "", nil)
			})
		}
		a.fileFolderItems(m, p, n)
		m.Item("Import from DBeaver…").OnClick(func() {
			a.openDBeaverImport(p)
		})
		if rename, del := a.fileActions(p, n); rename != nil {
			keymap.Item(m.Item("Rename…"), keymap.NavigatorRename).OnClick(rename)
			if n.kind == nodeQueryFile {
				m.Item("Duplicate").OnClick(func() {
					a.duplicateQueryFile(p, n.name)
				})
			}
			a.bookmarkItem(m, n)
			keymap.Item(m.Item("Delete…"), keymap.NavigatorDrop).OnClick(del)
		}
		m.Separator()
		m.Item("Query History").OnClick(func() {
			a.openHistoryOf(p)
		})
		m.Item("Audit Log").OnClick(func() {
			a.openAuditOf(p)
		})
	}
	m.Item("Show in Files").OnClick(func() {
		host.OpenPath(a, "Could not open the project folder", p.Dir)
	})
	if n.kind == nodeProject {
		m.Separator()
		m.Item("Reload").OnClick(func() {
			a.reloadProject(p)
		})
		m.Item("Remove from Sidebar…").OnClick(func() {
			a.removeProject(p)
		})
	}
}

// addMenu lists what the sidebar's + makes.
func (a *App) addMenu(m *ui.Menu) {
	if len(a.usableProjects()) > 0 {
		m.Item("New Connection…").OnClick(func() {
			a.openConnForm(nil)
		})
	}
	if p := a.currentProject(); p != nil && p.Err == "" {
		m.Item("New Storage Credential…").OnClick(func() {
			a.openStorageSheet(p, "")
		})
		// What a project holds, in the project in use: a folder of
		// connections at its top level, and a dashboard or a data model, whose
		// headings show only once there is one.
		m.Item("New Folder…").OnClick(func() {
			a.askNewFolder(p, "", nil)
		})
		for _, kind := range []nodeKind{nodeDashboards, nodeModels} {
			if label, run := a.sectionNew(p, kind); label != "" {
				run := run
				m.Item(label).OnClick(run)
			}
		}
	}
	if len(a.usableProjects()) > 0 {
		m.Item("Import from DBeaver…").OnClick(func() {
			a.openDBeaverImport(nil)
		})
	}
	m.Item("New Project…").OnClick(func() {
		a.openNewProject(nil)
	})
	m.Item("Add Existing Folder…").OnClick(func() {
		a.addExistingProject()
	})
}

// selectProject opens a project in the sidebar and chooses it.
func (a *App) selectProject(p *project.Project) {
	for _, files := range []bool{false, true} {
		n := navNode{kind: nodeProject, projectDir: p.Dir, files: files}
		a.nav.expand(n)
		a.nav.paneOf(n).selectNode(n)
	}
}
