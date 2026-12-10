package widgets

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/egoist/mygo"
)

// fakeDialogs answers the system's dialogs with path and err, and runs
// the dialog's goroutine inline, for the test's length.
func fakeDialogs(t *testing.T, path string, err error) {
	openDialog = func(mygo.OpenDialogOptions) ([]string, error) {
		if path == "" {
			return nil, err
		}
		return []string{path}, err
	}
	saveDialog = func(mygo.SaveDialogOptions) (string, error) { return path, err }
	inBackground = func(fn func()) { fn() }
	t.Cleanup(func() {
		openDialog, saveDialog = mygo.Dialog.Open, mygo.Dialog.Save
		inBackground = func(fn func()) { go fn() }
	})
}

func TestFileDialog(t *testing.T) {
	cases := []struct {
		name      string
		path      string
		dialogErr error
		panics    bool
		wantPath  string
		wantErr   bool
		wantPanic bool
	}{
		{"chosen", "/a.txt", nil, false, "/a.txt", false, false},
		{"canceled", "", nil, false, "", false, false},
		{"dialog failed", "", errors.New("no portal"), false, "", true, false},
		{"then panics", "/b.txt", nil, true, "/b.txt", false, true},
	}
	for _, c := range cases {
		for _, kind := range []string{"open", "save", "choose", "choose save"} {
			t.Run(c.name+", "+kind, func(t *testing.T) {
				fakeDialogs(t, c.path, c.dialogErr)
				var gotPath string
				var gotErr error
				var gotPanic any
				posted := 0
				d := FileDialog{
					Post:     func(fn func()) { posted++; fn() },
					Panicked: func(p any) { gotPanic = p },
					Failed:   func(err error) { gotErr = err },
				}
				then := func(path string) {
					gotPath = path
					if c.panics {
						panic("boom")
					}
				}
				switch kind {
				case "open":
					d.Open(mygo.OpenDialogOptions{}, then)
				case "save":
					d.Save(mygo.SaveDialogOptions{}, then)
				case "choose":
					ChoosePath(d, mygo.OpenDialogOptions{}, then)
				case "choose save":
					ChooseSavePath(d, mygo.SaveDialogOptions{}, then)
				}
				if gotPath != c.wantPath || (gotErr != nil) != c.wantErr || (gotPanic != nil) != c.wantPanic {
					t.Fatalf("path %q, err %v, panic %v", gotPath, gotErr, gotPanic)
				}
				if c.wantErr && posted == 0 {
					t.Fatal("the dialog's error was not posted to the UI goroutine")
				}
			})
		}
	}
}

func TestFileDialogSaveFile(t *testing.T) {
	dir := t.TempDir()
	for _, mode := range []os.FileMode{0o600, 0o644} {
		path := filepath.Join(dir, mode.String())
		fakeDialogs(t, path, nil)
		var got string
		var gotErr error
		d := FileDialog{Post: func(fn func()) { fn() }, Panicked: func(any) {}, Failed: func(error) {}}
		d.SaveFile(mygo.SaveDialogOptions{}, mode, []byte("text"), func(p string, err error) { got, gotErr = p, err })
		if got != path || gotErr != nil {
			t.Fatalf("SaveFile done with %q, %v", got, gotErr)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != mode { // Windows has no Unix modes
			t.Errorf("mode %v, want %v", info.Mode().Perm(), mode)
		}
	}
}
