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

// The empty start page lays out its three action cards in a balanced 3-column
// grid and mentions SQL Server, Oracle, and MongoDB in its tagline.
func TestStartPageThreeColumnGrid(t *testing.T) {
	t.Parallel()
	a := newBareApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1200, 760)
	tt.Frame()
	for _, eng := range []string{"SQL Server", "Oracle", "MongoDB"} {
		if !testutil.HasTextContaining(tt, eng) {
			t.Errorf("start page tagline missing %q: %q", eng, tt.Texts())
		}
	}
	grid := named(t, tt, "Quick actions")
	c1 := named(t, tt, "New connection")
	c2 := named(t, tt, "Try the sample")
	c3 := named(t, tt, "Add a project folder")
	if c1.Y != c2.Y || c2.Y != c3.Y {
		t.Fatalf("cards not on one row: %+v %+v %+v", c1, c2, c3)
	}
	if diff := c1.W - c2.W; diff < -2 || diff > 2 {
		t.Errorf("card widths differ: c1=%v c2=%v", c1.W, c2.W)
	}
	if diff := c2.W - c3.W; diff < -2 || diff > 2 {
		t.Errorf("card widths differ: c2=%v c3=%v", c2.W, c3.W)
	}
	// In a 3-column grid (unlike the old 4-column grid), card 3 reaches the
	// right edge of start-cards rather than leaving a 25% empty slot.
	rightGap := (grid.X + grid.W) - (c3.X + c3.W)
	if rightGap > 4 || rightGap < -4 {
		t.Errorf("3rd card does not fill 3-column grid: grid=%+v c3=%+v rightGap=%v", grid, c3, rightGap)
	}
}
