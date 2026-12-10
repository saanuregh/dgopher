package modelview

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"dgopher/internal/datamodel"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/dataview/dataviewtest"

	"github.com/egoist/mygo/ui"
)

// When the project's models cannot be listed, the compare picker says so
// instead of showing that there are none.
func TestComparePickerShowsListError(t *testing.T) {
	h := dataviewtest.NewFakeHost(t)
	tt := ui.NewTester(h.View, 1280, 800)
	m := &datamodel.Model{Name: "Shop", Engine: db.SQLite}
	path := datamodel.File(h.Project, "", m.Name)
	if _, err := m.Save(path, nil); err != nil {
		t.Fatal(err)
	}
	tab, err := Open(h, h.Project, path)
	if err != nil {
		t.Fatal(err)
	}
	h.AddTab(tab)
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a folder its user cannot read")
	}
	locked := filepath.Join(h.Project.Dir, datamodel.Folder, "locked")
	if err := os.Mkdir(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o700) })
	f := newCompareForm(tab)
	f.with = withModel
	tab.comparing = f
	testutil.WaitFor(t, tt, "the listing error", func() bool { return testutil.HasTextContaining(tt, "Could not list models") })
}
