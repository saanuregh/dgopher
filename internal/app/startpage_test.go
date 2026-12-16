package app

import (
	"dgopher/internal/project"
	"dgopher/internal/testutil"
	"os"
	"path/filepath"
	"testing"
)

func TestWelcome(t *testing.T) {
	t.Parallel()
	a := newBareApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1200, 760)
	if !tt.HasText("DGopher") || !tt.HasText("Dig into your databases.") || !testutil.HasTextContaining(tt, "No projects yet.") {
		t.Fatalf("texts %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "welcome")
	// The first connection needs no project first: the sheet keeps it in
	// one it makes on Save.
	if err := tt.Click("New connection"); err != nil {
		t.Fatal(err)
	}
	if f := a.dialogSlots.connForm.Peek(); f == nil || a.dialogSlots.newProject.Peek() != nil || f.saveIn == "" {
		t.Fatal("a project was asked for before the connection")
	}
	a.dialogSlots.connForm.Peek().open.Set(false)
	tt.Frame()
	// New Project, from the sidebar's menu, makes one as before.
	a.openNewProject(nil)
	a.dialogSlots.newProject.Peek().name.Set("billing")
	a.dialogSlots.newProject.Peek().parent.Set(t.TempDir())
	tt.Frame()
	testutil.Snapshot(t, tt, "new-project")
	if err := tt.Click("Create Project"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	a.openConnForm(nil)
	if f := a.dialogSlots.connForm.Peek(); len(a.projects) != 1 || f == nil || f.project != a.projects[0] || f.saveIn != "" {
		t.Fatalf("after creating the project: %d projects, form %+v", len(a.projects), f)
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
