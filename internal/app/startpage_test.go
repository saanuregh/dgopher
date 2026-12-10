package app

import (
	"dgopher/internal/project"
	"dgopher/internal/testutil"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestWelcome(t *testing.T) {
	a := newBareApp(t)
	tt := ui.NewTester(a.view, 1200, 760)
	if !tt.HasText("DGopher") || !tt.HasText("Dig into your databases.") || !testutil.HasTextContaining(tt, "No projects yet.") {
		t.Fatalf("texts %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "welcome")
	// The first connection needs no project first: the sheet keeps it in
	// one it makes on Save.
	if err := tt.Click("New connection"); err != nil {
		t.Fatal(err)
	}
	if a.dialogSlots.connForm == nil || a.dialogSlots.newProject != nil || a.dialogSlots.connForm.saveIn == "" {
		t.Fatal("a project was asked for before the connection")
	}
	a.dialogSlots.connForm.open = false
	tt.Frame()
	// New Project, from the sidebar's menu, makes one as before.
	a.openNewProject(nil)
	a.dialogSlots.newProject.name = "billing"
	a.dialogSlots.newProject.parent = t.TempDir()
	tt.Frame()
	testutil.Snapshot(t, tt, "new-project")
	if err := tt.Click("Create Project"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	a.openConnForm(nil)
	if len(a.projects) != 1 || a.dialogSlots.connForm == nil || a.dialogSlots.connForm.project != a.projects[0] || a.dialogSlots.connForm.saveIn != "" {
		t.Fatalf("after creating the project: %d projects, form %+v", len(a.projects), a.dialogSlots.connForm)
	}
	dir := a.projects[0].Dir
	for _, f := range []string{project.File, "queries", project.LocalDir + "/.gitignore"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("the new project has no %s: %v", f, err)
		}
	}
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-form")
}
