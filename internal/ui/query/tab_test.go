package query

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/safety"
	"dgopher/internal/sqltext"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/servers"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
	code "github.com/egoist/mygo/ui/editor"
)

func TestAutocomplete(t *testing.T) {
	testutil.Integration(t)
	testutil.SeedPostgres(t)
	_, tt, _, q := openEditor(t, testutil.PGConfig(), 1200, 760, "")

	tt.Frame()
	tt.Type("SELECT * FROM shop.cu")
	tt.Frame()
	testutil.WaitFor(t, tt, "table suggestions", func() bool { return offers(q, "customers") })
	testutil.Snapshot(t, tt, "autocomplete-table")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	// The table takes an alias, which its columns complete after.
	if !strings.HasSuffix(q.Editor.Text(), "shop.customers c") || q.Editor.State.CompletionsOpen() {
		t.Fatalf("after accepting: %q open %v", q.Editor.Text(), q.Editor.State.CompletionsOpen())
	}
	tt.Type(" WHERE c.em")
	testutil.WaitFor(t, tt, "column suggestions", func() bool { return offers(q, "email") })
	testutil.Snapshot(t, tt, "autocomplete-column")
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if !strings.HasSuffix(q.Editor.Text(), "c.email") {
		t.Fatalf("after accepting a column: %q", q.Editor.Text())
	}
}

func TestChart(t *testing.T) {
	testutil.Integration(t)
	testutil.SeedPostgres(t)
	a := newFakeQueryHost(t)
	cn := a.AddConn(testutil.PGConfig())
	tt := testutil.NewTester(t, a.view, 1360, 820)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	// The kinds a chart picks are TestChartDetect's; these are its looks.
	for _, c := range []struct{ name, sql string }{
		{"chart-bar", "SELECT country, count(*) AS customers, sum(o.total) / 100 AS revenue_hundreds FROM shop.customers c JOIN shop.orders o ON o.customer_id = c.id GROUP BY 1 ORDER BY 1"},
		{"chart-line", "SELECT date_trunc('day', placed_at) AS day, count(*) AS orders, avg(total) AS avg_total FROM shop.orders GROUP BY 1 ORDER BY 1"},
		{"chart-pie", "SELECT status, sum(total) AS revenue FROM shop.orders GROUP BY 1"},
	} {
		q := newEditor(t, a, tt, cn, c.sql)
		testutil.SetCaret(tt, q.Editor, 3)
		q.Run(RunStatement)
		testutil.WaitFor(t, tt, "result", func() bool { return !q.Running && len(q.results) == 1 })
		r := q.results[0]
		if r.err != "" {
			t.Fatal(r.err)
		}
		q.editorPercent.Set(20)
		tt.Frame()
		if err := tt.Click("Chart"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if !tt.HasText("Series") {
			t.Fatalf("%s: no chart", c.name)
		}
		if c.name == "chart-pie" {
			if err := tt.Click("Pie"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			testutil.Snapshot(t, tt, c.name)
			continue
		}
		tt.MoveTo(ui.Point{X: 900, Y: 560})
		tt.Frame()
		testutil.Snapshot(t, tt, c.name)
	}
}

// A transaction outlives the results of its session: running a statement
// while an earlier result still has rows to read must not lose it.
func TestTransactionSurvivesNewRun(t *testing.T) {
	testutil.Integration(t)
	testutil.SeedPostgres(t)
	for _, cfg := range []db.Config{
		testutil.PGConfig(),
		{ID: "my", Name: "my", Engine: db.MySQL, Host: servers.Host, Port: servers.MySQL.Port, User: servers.MySQL.User, Password: servers.MySQL.Password, Database: servers.MySQL.Database, Env: db.Production},
	} {
		t.Run(string(cfg.Engine), func(t *testing.T) {
			cfg.Env = db.Production // manual commit
			ctx := context.Background()
			d, err := db.Open(ctx, cfg, nil)
			if err != nil {
				t.Fatal(err)
			}
			table := db.QualifiedName(d.Dialect, "shop", "tx_probe")
			for _, q := range []string{"DROP TABLE IF EXISTS " + table, "CREATE TABLE " + table + " (id INT PRIMARY KEY, v INT)"} {
				if _, err := d.SQL.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			for i := range 3000 {
				d.SQL.Exec(fmt.Sprintf("INSERT INTO %s VALUES (%d, 0)", table, i))
			}
			d.Close()
			_, tt, cn, q := openEditor(t, cfg, 1200, 760, "")
			run := func(sql string) {
				q.execute(safety.Analyze(&cn.Config, []string{sql}), !strings.HasPrefix(sql, "SELECT"), nil, nil)
				testutil.WaitFor(t, tt, sql, func() bool { return !q.Running })
			}
			run("UPDATE " + table + " SET v = 1 WHERE id = 7")
			if q.Tx != db.TxOpen {
				t.Fatalf("tx %v after the update", q.Tx)
			}
			run("SELECT * FROM " + table) // more rows than a page: the cursor stays open
			if r := q.results[0]; r.view.Done() {
				t.Fatal("the result was read whole; the test needs an open cursor")
			}
			run("SELECT v FROM " + table + " WHERE id = 7")
			if q.Tx != db.TxOpen || db.Display(q.results[0].view.Rows()[0][0]) != "1" {
				t.Fatalf("after a new run: tx %v, v %v, messages %+v", q.Tx, q.results[0].view.Rows(), q.messages)
			}
			q.endTx(false, true)
			testutil.WaitFor(t, tt, "rollback", func() bool { return !q.Running && q.Tx == db.TxNone })
		})
	}
}

// Find, through the editor's bar, ignores case by default; Enter goes to
// the next match.
func TestFindInEditor(t *testing.T) {
	t.Parallel()
	a := newFakeQueryHost(t)
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.view, 1000, 700)
	q := New(a, cn, "", "q", "SELECT éa FROM t;\nselect b FROM u;\n-- Select me")
	q.Editor.Select(0, 0)
	a.AddTab(q)
	testutil.WaitFor(t, tt, "the editor's focus", func() bool { return q.Editor.HasFocus() })
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	tt.Type("select")
	tt.Frame()
	tt.Frame()
	if n, current := q.Editor.State.FindMatches(); n != 3 || current != 0 {
		t.Fatalf("%d matches, at %d", n, current)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	tt.Frame()
	// The second match starts past é, two bytes.
	if _, current := q.Editor.State.FindMatches(); current != 1 {
		t.Fatalf("current %d", current)
	}
	if start, end := q.Editor.Selection(); start != 19 || end != 25 {
		t.Fatalf("selection %d-%d", start, end)
	}
	testutil.Snapshot(t, tt, "find")
}

// A match far below comes into view as find goes to it.
func TestFindRevealsFarMatch(t *testing.T) {
	t.Parallel()
	a := newFakeQueryHost(t)
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.view, 1000, 700)
	text := strings.Repeat("SELECT 1;\n", 300) + "SELECT needle;"
	q := New(a, cn, "", "q", text)
	q.Editor.Select(0, 0)
	a.AddTab(q)
	testutil.WaitFor(t, tt, "the editor's focus", func() bool { return q.Editor.HasFocus() })
	if first, _ := q.Editor.State.VisibleLines(); first != 0 {
		t.Fatalf("starts at line %d", first)
	}
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	tt.Type("needle")
	tt.Frame()
	tt.Frame()
	if first, last := q.Editor.State.VisibleLines(); first > 300 || last < 300 {
		t.Fatalf("lines %d-%d in view, the match on 300", first, last)
	}
	if start, _ := q.Editor.Selection(); start != strings.Index(text, "needle") {
		t.Fatalf("selection at %d", start)
	}
}

func TestReplaceInEditor(t *testing.T) {
	t.Parallel()
	a := newFakeQueryHost(t)
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.view, 1000, 700)
	q := New(a, cn, "", "q", "select a FROM t;\nselect b FROM u;\nselect c")
	q.Editor.Select(0, 0)
	var bar *code.FindBar
	q.Editor.State.RenderFindBar = func(el ui.Element, f *code.FindBar) {
		bar = f
		code.DefaultFindBar(el, f)
	}
	a.AddTab(q)
	testutil.WaitFor(t, tt, "the editor's focus", func() bool { return q.Editor.HasFocus() })
	tt.Key(ui.Cmd|ui.Alt, ui.KeyF)
	tt.Frame()
	tt.Type("select")
	tt.Frame()
	if n, _ := q.Editor.State.FindMatches(); bar == nil || !bar.Replacing().Peek() || n != 3 {
		t.Fatalf("replacing %v, matches %d", bar != nil && bar.Replacing().Peek(), n)
	}
	bar.Replacement().Set("SELECT DISTINCT")
	tt.Frame()
	// The next match is the second statement's, after the replacement.
	bar.Replace()
	tt.Frame()
	tt.Frame()
	if start, _ := q.Editor.Selection(); q.Editor.Text() != "SELECT DISTINCT a FROM t;\nselect b FROM u;\nselect c" || start != 26 {
		t.Fatalf("after Replace: %q, selection at %d", q.Editor.Text(), start)
	}
	testutil.Snapshot(t, tt, "replace")
	before := q.Editor.Text()
	if err := tt.Click("Replace All"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	// Finding ignores case, so the statement replaced already matches too.
	if q.Editor.Text() != "SELECT DISTINCT DISTINCT a FROM t;\nSELECT DISTINCT b FROM u;\nSELECT DISTINCT c" {
		t.Fatalf("after Replace All: %q", q.Editor.Text())
	}
	// Undo takes it back, as one step.
	q.Editor.State.Run(code.Undo)
	tt.Frame()
	if q.Editor.Text() != before {
		t.Fatalf("undo left %q", q.Editor.Text())
	}
}

func TestExplain(t *testing.T) {
	testutil.Integration(t)
	file := t.TempDir() + "/e.sqlite"
	os.WriteFile(file, nil, 0o600)
	for _, cfg := range []db.Config{
		testutil.PGConfig(),
		{ID: "my", Name: "my", Engine: db.MySQL, Host: servers.Host, Port: servers.MySQL.Port, User: servers.MySQL.User, Password: servers.MySQL.Password, Database: servers.MySQL.Database},
		{ID: "ch", Name: "ch", Engine: db.ClickHouse, Host: servers.Host, Port: servers.ClickHouse.Port, User: servers.ClickHouse.User, Password: servers.ClickHouse.Password},
		{ID: "sq", Name: "sq", Engine: db.SQLite, Database: file},
	} {
		t.Run(string(cfg.Engine), func(t *testing.T) {
			_, tt, _, q := openEditor(t, cfg, 1000, 700, "SELECT 1 + 1 AS two;")
			testutil.SetCaret(tt, q.Editor, 3)
			q.Run(RunExplain)
			testutil.WaitFor(t, tt, "plan", func() bool { return !q.Running && len(q.results) == 1 })
			if r := q.results[0]; r.err != "" || len(r.view.Rows()) == 0 {
				t.Fatalf("explain: %q %v", r.err, r.view.Rows())
			}
		})
	}
}

// A file runs only on the connection its header names: on another, the
// editor refuses to run, says why, and offers to switch.
func TestFileRunsOnlyOnItsConnection(t *testing.T) {
	t.Parallel()
	a := newFakeQueryHost(t)
	cn := a.AddConn(db.Config{ID: "alpha", Name: "Alpha", Engine: db.SQLite, Database: ":memory:"})
	a.AddConn(db.Config{ID: "beta", Name: "Beta", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.view, 1000, 700)
	q := newEditor(t, a, tt, cn, "-- connection: beta\n\nSELECT 1 AS one;")
	tt.Frame()
	testutil.Snapshot(t, tt, "header-another-connection")
	testutil.SetCaret(tt, q.Editor, 25)
	q.Run(RunStatement)
	tt.Frame()
	if len(q.results) != 0 || len(a.Errors) != 1 || !strings.Contains(a.Errors[0], "names the connection beta") {
		t.Fatalf("ran on another connection: results %d, errors %q", len(q.results), a.Errors)
	}
	q.exportFromQuery()
	if len(a.Errors) != 2 {
		t.Fatalf("exported from another connection: %q", a.Errors)
	}
	if err := tt.Click("Switch to beta"); err != nil {
		t.Fatal(err)
	}
	if len(a.switched) != 1 || a.switched[0] != "beta" {
		t.Fatalf("switched %v", a.switched)
	}

	q.Editor.SetText("-- connection: gamma\n\nSELECT 1 AS one;")
	tt.Frame()
	if !tt.HasText("which is not a SQL connection of") || tt.HasText("Switch to gamma") {
		t.Fatalf("a missing connection: %q", tt.Texts())
	}

	q.Editor.SetText("-- connection: alpha\n\nSELECT 1 AS one;")
	tt.Frame()
	if tt.HasText("This file names") {
		t.Fatal("the bar shows for the editor's own connection")
	}
	testutil.SetCaret(tt, q.Editor, 25)
	q.Run(RunStatement)
	testutil.WaitFor(t, tt, "the run", func() bool { return !q.Running && len(q.results) == 1 })
}

// Typing a header line completes the connections of the project.
func TestCompleteHeaderConnection(t *testing.T) {
	t.Parallel()
	a := newFakeQueryHost(t)
	cn := a.AddConn(db.Config{ID: "alpha", Name: "Alpha", Engine: db.SQLite, Database: ":memory:"})
	a.AddConn(db.Config{ID: "billing-prod", Name: "Billing", Engine: db.SQLite, Database: ":memory:", Env: db.Production})
	a.AddConn(db.Config{ID: "cache", Name: "Cache", Engine: db.Redis, Host: "localhost"})
	tt := testutil.NewTester(t, a.view, 1000, 700)
	q := newEditor(t, a, tt, cn, "-- connection: \n\nSELECT 1;")
	testutil.SetCaret(tt, q.Editor, 15)
	tt.Type("b")
	tt.Frame()
	if !offers(q, "billing-prod") || slices.ContainsFunc(q.ac.items, func(s suggestion) bool { return s.label == "cache" }) {
		t.Fatalf("suggestions %+v", q.ac.items)
	}
	tt.Type("il")
	tt.Frame()
	if !q.Editor.State.CompletionsOpen() || !q.Editor.HasFocus() {
		t.Fatalf("typing the name: completions %v, focus %v", q.Editor.State.CompletionsOpen(), q.Editor.HasFocus())
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !strings.HasPrefix(q.Editor.Text(), "-- connection: billing-prod\n") {
		t.Fatalf("after accepting: %q", q.Editor.Text())
	}
}

// The end of a run asks for a notification: what ran and where, and the
// first error of a failed script, never its SQL.
func TestRunNotifies(t *testing.T) {
	t.Parallel()
	a, tt, _, q := openEditor(t, db.Config{ID: "lite", Name: "Lite", Engine: db.SQLite, Database: ":memory:"}, 1000, 700, "SELECT 'secret' AS s;\nSELECT * FROM missing;")
	q.Run(RunScript)
	testutil.WaitFor(t, tt, "the script", func() bool { return !q.Running && len(a.Notified) == 1 })
	n := a.Notified[0]
	if n.Title != "Script failed" || !strings.HasPrefix(n.Body, "query on Lite") || !strings.Contains(n.Body, "no such table") || strings.Contains(n.Body, "secret") || n.Tab != q {
		t.Fatalf("notified %+v", n)
	}
}

// A command's key changed in the settings opens it in place of its own.
func TestChangedKey(t *testing.T) {
	defer keymap.Use(nil)
	keymap.SetBindings(keymap.Find, []keymap.Binding{{Keys: keymap.Of(ui.Alt, ui.KeyF)}})
	a := newFakeQueryHost(t)
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.view, 1000, 700)
	q := New(a, cn, "", "q", "SELECT 1")
	a.AddTab(q)
	testutil.WaitFor(t, tt, "the editor's focus", func() bool { return q.Editor.HasFocus() })
	finding := func() bool { return slices.Contains(tt.Texts(), "Match case") }
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	if finding() {
		t.Fatal("the key taken away still finds")
	}
	tt.Key(ui.Alt, ui.KeyF)
	tt.Frame()
	if !finding() {
		t.Fatal("the key given does not find")
	}
}

// With Vim's keys, the editor moves and changes in normal mode, types in
// insert mode, and undoes and redoes; the app's commands keep their keys.
func TestVimInEditor(t *testing.T) {
	t.Parallel()
	a := newFakeQueryHost(t)
	a.Settings().Vim = true
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.view, 1000, 700)
	q := New(a, cn, "", "q", "select a, b from t")
	q.Editor.Select(0, 0)
	a.AddTab(q)
	testutil.WaitFor(t, tt, "the editor's focus", func() bool { return q.Editor.HasFocus() && q.Editor.Vim != nil })
	press := func(s string) {
		t.Helper()
		tt.Type(s)
		tt.Frame()
		tt.Frame()
	}
	press("w")
	if q.Editor.Caret() != 7 {
		t.Fatalf("w: caret at %d", q.Editor.Caret())
	}
	press("cwx")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Frame()
	if q.Editor.Text() != "select x, b from t" || q.Editor.Vim.Mode != editor.VimNormal {
		t.Fatalf("cw: %q, mode %v", q.Editor.Text(), q.Editor.Vim.Mode)
	}
	press("u")
	if q.Editor.Text() != "select a, b from t" {
		t.Fatalf("u: %q", q.Editor.Text())
	}
	tt.Key(ui.Ctrl, ui.KeyR)
	tt.Frame()
	tt.Frame()
	if q.Editor.Text() != "select x, b from t" {
		t.Fatalf("Ctrl+R: %q", q.Editor.Text())
	}
	testutil.Snapshot(t, tt, "vim-normal")
	press("$")
	if !testutil.HasTextContaining(tt, "-- NORMAL --") {
		t.Fatalf("no mode shown: %q", tt.Texts())
	}
	tt.Key(ui.Cmd, ui.KeyEnter)
	testutil.WaitFor(t, tt, "the run", func() bool { return len(q.messages) > 0 && !q.Running })
	if !strings.Contains(q.messages[len(q.messages)-1].text, "no such table") {
		t.Fatalf("ran as %+v", q.messages)
	}
	tt.Frame()
	if said := tt.Announcements(); !slices.ContainsFunc(said, func(s string) bool { return strings.Contains(s, "no such table") }) {
		t.Fatalf("the run's end not announced: %q", said)
	}
	a.Settings().Vim = false
	q.SyncSettings()
	tt.Frame()
	if q.Editor.Vim != nil {
		t.Fatal("Vim kept after the setting went off")
	}
}

// Several carets: added on the lines below, they type and delete alike;
// every occurrence of a word selected is typed over at once; arrows move
// them all, and Esc leaves the editor's own.
func TestCursors(t *testing.T) {
	t.Parallel()
	a := newFakeQueryHost(t)
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.view, 1000, 700)
	q := New(a, cn, "", "q", "select a;\nselect b;\nselect c;")
	q.Editor.Select(0, 0)
	a.AddTab(q)
	testutil.WaitFor(t, tt, "the editor's focus", func() bool { return q.Editor.HasFocus() })
	step := func() {
		tt.Frame()
		tt.Frame()
	}
	tt.Key(ui.Cmd|ui.Alt, ui.KeyDown)
	step()
	tt.Key(ui.Cmd|ui.Alt, ui.KeyDown)
	step()
	tt.Type("x")
	step()
	if q.Editor.Text() != "xselect a;\nxselect b;\nxselect c;" {
		t.Fatalf("typed at the carets: %q", q.Editor.Text())
	}
	tt.Key(0, ui.KeyBackspace)
	step()
	if q.Editor.Text() != "select a;\nselect b;\nselect c;" {
		t.Fatalf("deleted at the carets: %q", q.Editor.Text())
	}
	tt.Key(0, ui.KeyEscape)
	step()
	if len(q.Editor.State.Selections()) > 1 {
		t.Fatal("Esc kept the carets")
	}

	tt.Key(ui.Cmd|ui.Shift, ui.KeyL)
	step()
	tt.Type("SELECT")
	step()
	if q.Editor.Text() != "SELECT a;\nSELECT b;\nSELECT c;" {
		t.Fatalf("typed over the word: %q", q.Editor.Text())
	}
	tt.Key(0, ui.KeyRight)
	step()
	tt.Type("_")
	step()
	if q.Editor.Text() != "SELECT _a;\nSELECT _b;\nSELECT _c;" {
		t.Fatalf("moved and typed: %q", q.Editor.Text())
	}
	testutil.Snapshot(t, tt, "cursors")
	tt.Key(0, ui.KeyEscape)
	step()
	tt.Type("!")
	step()
	if strings.Count(q.Editor.Text(), "!") != 1 {
		t.Fatalf("after Esc, typed at %q", q.Editor.Text())
	}
}

// A block folds to its first line and a mark, the text whole beneath;
// typing before it moves it, a selection set inside it opens it, and a
// text the app changes opens every fold.
func TestFolding(t *testing.T) {
	t.Parallel()
	a := newFakeQueryHost(t)
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.view, 1000, 700)
	text := "select a,\n  b\nfrom t;\n\nselect 2;"
	q := New(a, cn, "", "q", text)
	q.Editor.Select(0, 0)
	a.AddTab(q)
	testutil.WaitFor(t, tt, "the editor's focus", func() bool { return q.Editor.HasFocus() })
	step := func() {
		tt.Frame()
		tt.Frame()
	}
	tt.Key(ui.Cmd|ui.Alt, ui.KeyBracketLeft)
	step()
	folded := func() []int { return q.Editor.State.Folded() }
	if !slices.Equal(folded(), []int{0}) || q.Editor.Text() != text {
		t.Fatalf("folded %v, text %q", folded(), q.Editor.Text())
	}
	testutil.Snapshot(t, tt, "folded")
	tt.Type("x")
	step()
	if q.Editor.Text() != "x"+text || len(folded()) == 0 {
		t.Fatalf("typed before the fold: %q, folded %v", q.Editor.Text(), len(folded()) > 0)
	}
	q.Editor.Select(14, 14)
	step()
	if len(folded()) > 0 || q.Editor.Caret() != 14 {
		t.Fatalf("a selection inside left it folded: %v, caret %d", len(folded()) > 0, q.Editor.Caret())
	}
	// The caret after the block stays there as it folds and opens.
	end := len(q.Editor.Text())
	q.Editor.Select(end, end)
	step()
	q.Editor.State.Run(code.FoldAll)
	step()
	q.Editor.State.Run(code.UnfoldAll)
	step()
	tt.Type("Z")
	step()
	if !strings.HasSuffix(q.Editor.Text(), "select 2;Z") {
		t.Fatalf("typed after folding and opening: %q", q.Editor.Text())
	}
	q.Editor.State.Run(code.FoldAll)
	step()
	q.Editor.SetText("select 1;")
	step()
	if len(folded()) > 0 {
		t.Fatal("the app's text kept the folds")
	}
}

// On staging, an UPDATE changing more rows than the limit holds them in a
// transaction and asks: Cancel rolls it back, Commit keeps it.
func TestLargeChangeAsks(t *testing.T) {
	t.Parallel()
	a := newFakeQueryHost(t)
	a.Settings().ChangeLimit = 2
	file := filepath.Join(t.TempDir(), "big.sqlite")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file, Env: db.Staging})
	tt := testutil.NewTester(t, a.view, 1000, 700)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	for _, s := range []string{`CREATE TABLE t (id INTEGER PRIMARY KEY, a INTEGER)`, `INSERT INTO t VALUES (1, 0), (2, 0), (3, 0)`} {
		if _, err := cn.DB().SQL.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	sum := func() int {
		var n int
		cn.DB().SQL.QueryRow(`SELECT sum(a) FROM t`).Scan(&n)
		return n
	}
	q := New(a, cn, "", "q", "UPDATE t SET a = 1 WHERE id > 0")
	a.AddTab(q)
	tt.Frame()
	for _, commit := range []bool{false, true} {
		a.Confirm = nil
		q.Run(RunStatement)
		testutil.WaitFor(t, tt, "the question", func() bool { return a.Confirm != nil })
		if !strings.Contains(strings.Join(a.Confirm.Reasons, " "), "3 rows") {
			t.Fatalf("asked %+v", a.Confirm)
		}
		if commit {
			a.Confirm.OnConfirm()
		} else {
			a.Confirm.OnCancel()
		}
		a.Confirm.Open.Set(false)
		testutil.WaitFor(t, tt, "the run", func() bool { return !q.Running })
		if want := map[bool]int{false: 0, true: 3}[commit]; sum() != want {
			t.Fatalf("committed %v: sum %d", commit, sum())
		}
	}

	// Within the limit, it commits without asking.
	a.Confirm = nil
	q.Editor.SetText("UPDATE t SET a = 2 WHERE id = 1")
	q.Run(RunStatement)
	testutil.WaitFor(t, tt, "the run", func() bool { return !q.Running })
	if a.Confirm != nil || sum() != 4 {
		t.Fatalf("a small change asked %v, or did not commit: sum %d", a.Confirm != nil, sum())
	}

	// An upsert changes rows already there, and asks; an INSERT only adds.
	a.Confirm = nil
	q.Editor.SetText("INSERT INTO t VALUES (1, 5), (2, 5), (3, 5) ON CONFLICT (id) DO UPDATE SET a = excluded.a")
	q.Run(RunStatement)
	testutil.WaitFor(t, tt, "the question", func() bool { return a.Confirm != nil })
	a.Confirm.OnCancel()
	a.Confirm.Open.Set(false)
	testutil.WaitFor(t, tt, "the run", func() bool { return !q.Running })
	if sum() != 4 {
		t.Fatalf("the declined upsert committed: sum %d", sum())
	}
	a.Confirm = nil
	q.Editor.SetText("INSERT INTO t VALUES (4, 0), (5, 0), (6, 0)")
	q.Run(RunStatement)
	testutil.WaitFor(t, tt, "the run", func() bool { return !q.Running })
	if a.Confirm != nil {
		t.Fatal("an INSERT asked")
	}

	// One connection every session shares is not guarded: the guard's
	// transaction would be every tab's.
	mem := a.AddConn(db.Config{ID: "mem", Name: "mem", Engine: db.SQLite, Database: ":memory:", Env: db.Staging})
	a.Connect(mem, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return mem.Status == connection.StatusConnected })
	if _, err := mem.DB().SQL.Exec(`CREATE TABLE t (a INTEGER); INSERT INTO t VALUES (0), (0), (0)`); err != nil {
		t.Fatal(err)
	}
	m := New(a, mem, "", "m", "UPDATE t SET a = 1 WHERE a = 0")
	a.AddTab(m)
	m.Run(RunStatement)
	testutil.WaitFor(t, tt, "the run", func() bool { return !m.Running })
	if a.Confirm != nil {
		t.Fatal("a shared connection's change asked")
	}
}

// An explained change reports its plan, not a count: EXPLAIN ANALYZE and
// MariaDB's ANALYZE of a statement are not guarded.
func TestExplainedChangeNotGuarded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "g.sqlite")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(ctx, db.Config{Name: "g", Engine: db.SQLite, Database: file}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	sess, err := d.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	cfg := db.Config{Name: "maria", Engine: db.MariaDB, Env: db.Staging}
	for sql, want := range map[string]bool{
		"UPDATE t SET a = 1 WHERE id > 0":                          true,
		"ANALYZE UPDATE t SET a = 1 WHERE id > 0":                  false,
		"/* why */ analyze FORMAT=JSON DELETE FROM t WHERE id > 0": false,
		"EXPLAIN ANALYZE UPDATE t SET a = 1 WHERE id > 0":          false,
	} {
		s := safety.Analyze(&cfg, []string{sql})[0]
		if got := guarded(cfg, 2, s, sess, sqltext.MySQL); got != want {
			t.Errorf("%s: guarded %v, want %v", sql, got, want)
		}
	}
}

// On MySQL, a change to a table that keeps no transactions, as MyISAM's,
// is not held: it could not roll back; an InnoDB table's is.
func TestIntegrationLargeChangeMySQL(t *testing.T) {
	testutil.Integration(t)
	a := newFakeQueryHost(t)
	a.Settings().ChangeLimit = 2
	cn := a.AddConn(db.Config{ID: "my", Name: "my", Engine: db.MySQL, Host: servers.Host, Port: servers.MySQL.Port, User: servers.MySQL.User, Password: servers.MySQL.Password,
		Database: servers.MySQL.Database, Env: db.Staging})
	tt := testutil.NewTester(t, a.view, 1000, 700)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	for _, engine := range []string{"MyISAM", "InnoDB"} {
		for _, s := range []string{`DROP TABLE IF EXISTS it_guard`, `CREATE TABLE it_guard (id INT PRIMARY KEY, a INT) ENGINE=` + engine,
			`INSERT INTO it_guard VALUES (1, 0), (2, 0), (3, 0)`} {
			if _, err := cn.DB().SQL.Exec(s); err != nil {
				t.Fatal(s, err)
			}
		}
		a.Confirm = nil
		q := New(a, cn, "", "q", "UPDATE it_guard SET a = 1 WHERE id > 0")
		a.AddTab(q)
		q.Run(RunStatement)
		testutil.WaitFor(t, tt, "the run or its question", func() bool { return a.Confirm != nil || len(q.messages) > 0 && !q.Running })
		if (a.Confirm != nil) != (engine == "InnoDB") {
			t.Fatalf("%s: asked %v", engine, a.Confirm != nil)
		}
		if a.Confirm != nil {
			a.Confirm.OnCancel()
			a.Confirm.Open.Set(false)
			testutil.WaitFor(t, tt, "the run", func() bool { return !q.Running })
		}
		var sum int
		cn.DB().SQL.QueryRow(`SELECT sum(a) FROM it_guard`).Scan(&sum)
		if want := map[string]int{"MyISAM": 3, "InnoDB": 0}[engine]; sum != want {
			t.Fatalf("%s: sum %d", engine, sum)
		}
	}
	cn.DB().SQL.Exec(`DROP TABLE IF EXISTS it_guard`)
}

// Under MySQL's autocommit off, a large change is not held in a
// transaction of the app's, whose COMMIT would commit it unasked: the
// transaction the statement begins holds it until the user ends it.
func TestIntegrationLargeChangeAutocommitOff(t *testing.T) {
	testutil.Integration(t)
	a := newFakeQueryHost(t)
	a.Settings().ChangeLimit = 2
	cn := a.AddConn(db.Config{ID: "my", Name: "my", Engine: db.MySQL, Host: servers.Host, Port: servers.MySQL.Port, User: servers.MySQL.User, Password: servers.MySQL.Password,
		Database: servers.MySQL.Database, Env: db.Staging})
	tt := testutil.NewTester(t, a.view, 1000, 700)
	q := newEditor(t, a, tt, cn, "SET autocommit = 0")
	t.Cleanup(func() {
		q.Session().Close()
		cn.DB().SQL.Exec(`DROP TABLE IF EXISTS it_guard_off`)
	})
	for _, s := range []string{`DROP TABLE IF EXISTS it_guard_off`, `CREATE TABLE it_guard_off (id INT PRIMARY KEY, a INT) ENGINE=InnoDB`,
		`INSERT INTO it_guard_off VALUES (1, 0), (2, 0), (3, 0)`} {
		if _, err := cn.DB().SQL.Exec(s); err != nil {
			t.Fatal(s, err)
		}
	}
	sum := func() int {
		var n int
		cn.DB().SQL.QueryRow(`SELECT sum(a) FROM it_guard_off`).Scan(&n)
		return n
	}
	runWith(t, tt, q, "SET", RunStatement)
	q.Editor.SetText("UPDATE it_guard_off SET a = 1 WHERE id > 0")
	q.Run(RunStatement)
	testutil.WaitFor(t, tt, "the run or its question", func() bool { return a.Confirm != nil || !q.Running })
	if a.Confirm != nil {
		t.Fatalf("the change was held in a transaction of the app's: %+v", a.Confirm)
	}
	if q.Tx != db.TxOpen || sum() != 0 {
		t.Fatalf("tx %v, committed sum %d", q.Tx, sum())
	}
	q.endTx(false, true)
	testutil.WaitFor(t, tt, "the rollback", func() bool { return !q.Running })
	if sum() != 0 {
		t.Fatalf("committed sum %d after Roll Back", sum())
	}
}

// The commit key commits the open transaction, and the roll back key
// rolls it back.
func TestTransactionKeys(t *testing.T) {
	t.Parallel()
	a := newFakeQueryHost(t)
	path := filepath.Join(t.TempDir(), "tx.db")
	if err := os.WriteFile(path, nil, 0o600); err != nil { // an empty SQLite database
		t.Fatal(err)
	}
	cfg := db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: path, Env: db.Production}
	cn := a.AddConn(cfg)
	tt := testutil.NewTester(t, a.view, 1000, 700)
	q := newEditor(t, a, tt, cn, "")
	run := func(sql string) {
		q.execute(safety.Analyze(&cn.Config, []string{sql}), true, nil, nil)
		testutil.WaitFor(t, tt, sql, func() bool { return !q.Running })
	}
	run("CREATE TABLE t (id INTEGER PRIMARY KEY)")
	run("INSERT INTO t VALUES (1)")
	if q.Tx != db.TxOpen {
		t.Fatalf("tx %v after the insert", q.Tx)
	}
	tt.Key(ui.Cmd|ui.Alt|ui.Shift, ui.KeyEnter)
	testutil.WaitFor(t, tt, "the commit", func() bool { return !q.Running && q.Tx == db.TxNone })
	if !slices.ContainsFunc(q.messages, func(m message) bool { return strings.Contains(m.text, "ommit") }) {
		t.Fatalf("messages %+v", q.messages)
	}
	run("INSERT INTO t VALUES (2)")
	if q.Tx != db.TxOpen {
		t.Fatalf("tx %v after the second insert", q.Tx)
	}
	tt.Key(ui.Cmd|ui.Alt|ui.Shift, ui.KeyR)
	testutil.WaitFor(t, tt, "the roll back", func() bool { return !q.Running && q.Tx == db.TxNone })
	if !slices.ContainsFunc(q.messages, func(m message) bool { return strings.Contains(m.text, "olled back") }) {
		t.Fatalf("messages %+v", q.messages)
	}
}

// The palette moves between the result tabs, and closes the one shown.
func TestResultCommands(t *testing.T) {
	t.Parallel()
	_, tt, _, q := openEditor(t, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"}, 1000, 700, "SELECT 1;\nSELECT 2;")
	q.Run(RunScript)
	testutil.WaitFor(t, tt, "two results", func() bool { return !q.Running && len(q.results) == 2 })
	run := func(title string) {
		t.Helper()
		i := slices.IndexFunc(q.Commands(), func(c widgets.Command) bool { return c.Title == title })
		if i < 0 {
			t.Fatalf("no %s", title)
		}
		q.Commands()[i].Run()
		tt.Frame()
	}
	from := q.resultIdx
	run("Next Result")
	if q.resultIdx == from {
		t.Fatalf("Next Result stayed on %d", from)
	}
	run("Next Result")
	if q.resultIdx != from {
		t.Fatalf("Next Result did not come round to %d: %d", from, q.resultIdx)
	}
	run("Close Result")
	testutil.WaitFor(t, tt, "one result", func() bool { return len(q.results) == 1 })
}

// The palette moves the editor to another schema, as its switcher does.
func TestSwitchSchemaCommand(t *testing.T) {
	t.Parallel()
	a, tt, cn, q := openEditor(t, db.Config{ID: "duck", Name: "duck", Engine: db.DuckDB, Database: ":memory:"}, 1000, 700, "")
	testutil.WaitFor(t, tt, "the first schemas", func() bool { _, ok := cn.Schemas[""]; return ok })
	if _, err := cn.DB().SQL.Exec(`CREATE SCHEMA s2`); err != nil {
		t.Fatal(err)
	}
	connection.LoadSchemas(a, cn, "", nil)
	testutil.WaitFor(t, tt, "the schemas", func() bool { return slices.Contains(cn.Schemas[""], "s2") })
	i := slices.IndexFunc(q.Commands(), func(c widgets.Command) bool { return c.Title == "Use Schema s2" })
	if i < 0 {
		t.Fatal("no Use Schema s2")
	}
	q.Commands()[i].Run()
	testutil.WaitFor(t, tt, "the switch", func() bool { return !q.Running && q.schema == "s2" })
}

// The current statement's ▶ in the gutter runs it, the editor keeping
// the keys.
func TestGutterRunButton(t *testing.T) {
	t.Parallel()
	_, tt, _, q := openEditor(t, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"}, 1000, 700, "SELECT 1;\n\nSELECT 2 AS two;")
	tt.Frame()
	// Every statement has one, the caret anywhere; the second runs its own.
	tip := keymap.Hint("Run the statement", keymap.Run)
	if n := slices.Index(tt.Texts(), tip); n < 0 || slices.Index(tt.Texts()[n+1:], tip) < 0 {
		t.Fatalf("not a run button for each statement: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "run-buttons")
	first, _ := tt.Find(tip)
	tt.ClickAt(ui.Point{X: first.X + first.W/2, Y: first.Y + first.H/2 + 2*first.H}) // line 3's
	testutil.WaitFor(t, tt, "the run", func() bool { return !q.Running && len(q.results) == 1 })
	if cols := q.results[0].view.Columns(); len(cols) != 1 || cols[0].Name != "two" {
		t.Fatalf("ran another statement: %v", cols)
	}
	tt.Frame()
	if !q.Editor.HasFocus() {
		t.Fatal("the editor lost the keys")
	}
}

// A new editor takes the percentage the last one dragged to, which the host
// keeps.
func TestEditorTakesLayoutPercent(t *testing.T) {
	t.Parallel()
	a := newFakeQueryHost(t)
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	a.Layout().EditorPercent.Set(60)
	if q := New(a, cn, "", "q", ""); q.editorPercent.Peek() != 60 {
		t.Fatalf("percent %v", q.editorPercent.Peek())
	}
}

// offers reports whether the editor shows completions, one labelled
// label among those it was given.
func offers(q *Tab, label string) bool {
	return q.Editor.State.CompletionsOpen() && slices.ContainsFunc(q.ac.items, func(s suggestion) bool { return s.label == label })
}

// A run the user stops is told as stopped, not as failed.
func TestNotifyRunStopped(t *testing.T) {
	t.Parallel()
	a, tt, _, q := openEditor(t, db.Config{ID: "lite", Name: "Lite", Engine: db.SQLite, Database: ":memory:"}, 1000, 700,
		"WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT count(*) FROM n;")
	q.Run(RunStatement)
	testutil.WaitFor(t, tt, "the run", func() bool { return q.Running && q.cancel != nil })
	q.stop()
	testutil.WaitFor(t, tt, "the stop", func() bool { return !q.Running && len(a.Notified) == 1 })
	if n := a.Notified[0]; n.Title != "Query stopped" || !strings.HasPrefix(n.Body, "query on Lite") || n.Tab != q {
		t.Fatalf("notified %+v", n)
	}
}

// A session that cannot open ends the run with a notice of its failure.
func TestNotifyRunSessionFailed(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "lite.db")
	os.WriteFile(path, nil, 0o600)
	a, tt, cn, q := openEditor(t, db.Config{ID: "lite", Name: "Lite", Engine: db.SQLite, Database: path}, 1000, 700, "SELECT 1;")
	if q.Session() != nil {
		t.Fatal("a session before the first run")
	}
	cn.DB().SQL.Close() // no connection of its own opens for the run
	q.Run(RunStatement)
	testutil.WaitFor(t, tt, "the run", func() bool { return !q.Running && len(a.Notified) == 1 })
	if n := a.Notified[0]; n.Title != "Query failed" || !strings.HasPrefix(n.Body, "query on Lite") || !strings.Contains(n.Body, "\n") || n.Tab != q {
		t.Fatalf("notified %+v", n)
	}
}

// Commit from the editor is told as it ends.
func TestNotifyCommit(t *testing.T) {
	t.Parallel()
	a, tt, _, q := openEditor(t, db.Config{ID: "lite", Name: "Lite", Engine: db.SQLite, Database: ":memory:"}, 1000, 700, "BEGIN;\nCREATE TABLE t (a);")
	q.Run(RunScript)
	testutil.WaitFor(t, tt, "the script", func() bool { return !q.Running && len(a.Notified) == 1 })
	if q.Tx != db.TxOpen {
		t.Fatalf("tx %v", q.Tx)
	}
	q.endTx(true, true)
	testutil.WaitFor(t, tt, "the commit", func() bool { return !q.Running && len(a.Notified) == 2 })
	if n := a.Notified[1]; n.Title != "Committed" || !strings.HasPrefix(n.Body, "query on Lite") || n.Started.IsZero() || n.Tab != q {
		t.Fatalf("notified %+v", n)
	}
}

// Typing in the SQL editor updates the buffer without remaking any reactive
// subtree of the query tab.
func TestEditorTypingRemakesBudget(t *testing.T) {
	t.Parallel()
	_, tt, _, q := openEditor(t, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"}, 1000, 700, "SELECT 1")
	testutil.SetCaret(tt, q.Editor, len(q.Editor.Text()))
	tt.Frame()
	tt.Frame()
	before := len(tt.Remakes())
	for _, ch := range []string{" ", "+", " ", "2", " ", "+", " ", "3"} {
		tt.Type(ch)
		tt.Frame()
	}
	if got := q.Editor.Text(); got != "SELECT 1 + 2 + 3" {
		t.Fatalf("text %q", got)
	}
	if after := tt.Remakes()[before:]; len(after) != 0 {
		t.Fatalf("typing remade %d subtrees: %+v", len(after), after)
	}
}
