package app

import (
	"bytes"
	"compress/gzip"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/query"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestDropFiles(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1200, 760)
	dir := t.TempDir()
	file := dir + "/dropped.sqlite"
	os.WriteFile(file, nil, 0o600)
	tt.Frame()
	// At the center, under the hint the drag shows.
	if !tt.DropFiles(ui.Point{X: 600, Y: 380}, file) {
		t.Fatal("the window did not take the dropped file")
	}
	testutil.WaitFor(t, tt, "connection", func() bool { return len(a.conns) == 1 && a.conns[0].Status == connection.StatusConnected })
	a.openDropped([]string{file}) // once only
	if len(a.conns) != 1 {
		t.Fatalf("the file was added twice: %d", len(a.conns))
	}
	sqlFile := dir + "/report.sql"
	os.WriteFile(sqlFile, []byte("SELECT 42 AS answer;"), 0o600)
	a.nav.tree.selectIndex(-1)
	a.openDropped([]string{sqlFile})
	win := a.focusedWindow()
	testutil.WaitFor(t, tt, "editor", func() bool { return win.tabs().Len() == 1 })
	if q := win.tabs().At(0).(*query.Tab); q.Path != sqlFile || q.Editor.Text() != "SELECT 42 AS answer;" {
		t.Fatalf("editor %q %q", q.Path, q.Editor.Text())
	}
	csv := dir + "/people's data\nDROP TABLE x;.csv" // a quote and a newline in the name
	if runtime.GOOS == "windows" {                   // a Windows name cannot hold a newline
		csv = dir + "/people's data DROP TABLE x;.csv"
	}
	os.WriteFile(csv, []byte("name,age\nAda,36\nGrace,85\n"), 0o600)
	a.openDropped([]string{csv})
	testutil.WaitFor(t, tt, "the csv's 2 rows", func() bool {
		q, ok := a.ActiveTab().(*query.Tab)
		return ok && q.Conn.Config.Engine == db.DuckDB && resultRows(tt, q, 2)
	})
	testutil.Snapshot(t, tt, "drop-csv")

	// waitQuery waits for the editor of a dropped file, holding text, to show n rows.
	waitQuery := func(text string, n int) {
		t.Helper()
		testutil.WaitFor(t, tt, fmt.Sprintf("%d rows of %s", n, text), func() bool {
			q, ok := a.ActiveTab().(*query.Tab)
			return ok && strings.Contains(q.Editor.Text(), text) && resultRows(tt, q, n)
		})
	}

	// DuckDB reads JSON Lines of this name only through read_json.
	lines := dir + "/events.ldjson.gz"
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write([]byte("{\"kind\": \"login\"}\n{\"kind\": \"logout\"}\n"))
	w.Close()
	os.WriteFile(lines, gz.Bytes(), 0o600)
	a.openDropped([]string{lines})
	waitQuery("read_json(", 2)

	// DuckDB reads [, * and ? as a pattern: d[1].csv would read d1.csv.
	bracketed := dir + "/d[1].csv"
	os.WriteFile(bracketed, []byte("n\n1\n"), 0o600)
	os.WriteFile(dir+"/d1.csv", []byte("n\n1\n2\n3\n"), 0o600)
	a.openDropped([]string{bracketed})
	waitQuery("d[1].csv,", 1)
	if runtime.GOOS != "windows" { // a backslash in a name, which no escape in a pattern keeps
		slashed := dir + `/b\x[1].csv`
		os.WriteFile(slashed, []byte("n\n1\n"), 0o600)
		a.openDropped([]string{slashed})
		waitQuery(`b\x[1].csv,`, 1)
	}
}
