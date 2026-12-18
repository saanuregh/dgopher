package dataview

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// openNumbers opens a table of n numbered rows, read pageSize at a time.
func openNumbers(t *testing.T, n, pageSize int) (*FakeHost, *ui.Tester, *TableTab, string) {
	t.Helper()
	return openSQLite(t, pageSize, db.Object{Schema: "main", Name: "n", Kind: db.KindTable, Rows: -1}, func(d *db.DB) {
		d.SQL.Exec("CREATE TABLE n (id INTEGER PRIMARY KEY, label TEXT)")
		for i := 1; i <= n; i++ {
			d.SQL.Exec("INSERT INTO n VALUES (?, ?)", i, fmt.Sprintf("row %d", i))
		}
	})
}

// openSQLite opens obj of a new SQLite file that setup fills, read
// pageSize rows at a time, the default for 0.
func openSQLite(t *testing.T, pageSize int, obj db.Object, setup func(*db.DB)) (*FakeHost, *ui.Tester, *TableTab, string) {
	t.Helper()
	a := NewFakeHost(t)
	if pageSize > 0 {
		a.Settings().PageSize = pageSize
	}
	file := filepath.Join(t.TempDir(), "n.sqlite")
	os.WriteFile(file, nil, 0o600)
	d, err := db.Open(context.Background(), db.Config{Name: "s", Engine: db.SQLite, Database: file}, nil)
	if err != nil {
		t.Fatal(err)
	}
	setup(d)
	d.Close()
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	tt := testutil.NewTester(t, func() {
		widgets.ApplyTheme("")
		a.View()
	}, 1200, 700)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	a.OpenTable(cn, "", obj, PageData)
	tb := a.Tabs[0].(*TableTab)
	testutil.WaitFor(t, tt, "rows", func() bool { return tb.view.src.Rows != nil && tb.columns != nil && !tb.view.loading })
	return a, tt, tb, file
}

func labelOf(t *testing.T, file string, id int) string {
	t.Helper()
	d, err := db.Open(context.Background(), db.Config{Name: "s", Engine: db.SQLite, Database: file}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var s string
	d.SQL.QueryRow("SELECT label FROM n WHERE id = ?", id).Scan(&s)
	return s
}

// Reading the rows again with changes pending asks first: Cancel keeps
// them, Discard drops them and reads, Apply reviews them, then reads.
func TestPendingChangesAskApplyDiscardCancel(t *testing.T) {
	a, tt, tb, file := openNumbers(t, 3, 100)
	v := tb.view
	v.grid.setValue(&v.src, 0, 1, db.Typed("edited"))

	tb.RequestReload()
	if a.Pending == nil || a.Pending.N != 1 {
		t.Fatalf("no question about the pending change: %+v", a.Pending)
	}
	a.Pending.Cancel()
	a.Pending = nil
	tt.Frame()
	if v.grid.edits.count() != 1 || v.loading {
		t.Fatal("Cancel dropped the change or read the rows")
	}

	tb.RequestReload()
	a.Pending.Discard()
	a.Pending = nil
	testutil.WaitFor(t, tt, "the rows read again", func() bool { return !v.loading })
	if v.grid.edits.count() != 0 || labelOf(t, file, 1) != "row 1" {
		t.Fatal("Discard kept the change or wrote it")
	}

	v.grid.setValue(&v.src, 0, 1, db.Typed("applied"))
	tb.RequestReload()
	a.Pending.Apply()
	a.Pending = nil
	testutil.WaitFor(t, tt, "the review", func() bool { return a.Confirm != nil })
	a.Confirm.OnConfirm()
	a.Confirm = nil
	testutil.WaitFor(t, tt, "the rows read again", func() bool { return !v.applying && !v.loading && v.grid.edits.count() == 0 })
	if labelOf(t, file, 1) != "applied" || v.src.Rows[0][1] != "applied" {
		t.Fatalf("Apply: %q in the database, %v shown", labelOf(t, file, 1), v.src.Rows[0][1])
	}
}

// openCustomers opens the seeded customers, 2500 rows read a page of
// 100 at a time.
func openCustomers(t *testing.T) (*FakeHost, *ui.Tester, *TableTab) {
	t.Helper()
	testutil.Integration(t)
	testutil.SeedPostgres(t)
	a := NewFakeHost(t)
	a.Settings().PageSize = 100
	cn := a.AddConn(testutil.PGConfig())
	tt := testutil.NewTester(t, a.View, 1360, 860)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	a.OpenTable(cn, "", db.Object{Schema: "shop", Name: "customers", Kind: db.KindTable, Rows: -1}, PageData)
	tb := a.Tabs[0].(*TableTab)
	testutil.WaitFor(t, tt, "rows", func() bool { return tb.view.src.Rows != nil && tb.columns != nil && !tb.view.loading })
	return a, tt, tb
}

// A header sorts the rows in memory once every row is read, and on the
// server while more remain; with changes pending, the server sort asks
// first, and Cancel puts the old order back.
func TestSmartSort(t *testing.T) {
	_, tt, tb, _ := openNumbers(t, 3, 100)
	v := tb.view
	cursor := v.cursor
	if err := tt.Click("label"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if v.cursor != cursor || v.loading || len(sortKeys(v.grid.sortSig.Peek(), 2)) != 1 {
		t.Fatal("sorting rows all read went to the server, or did not sort")
	}

	a, tt, tb := openCustomers(t)
	v = tb.view
	if v.done {
		t.Fatal("every customer was read at once")
	}
	cursor = v.cursor
	if err := tt.Click("name"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the rows read in order", func() bool { return v.cursor != cursor && !v.loading })
	if ran := lastStatement(a); !strings.Contains(ran, `ORDER BY "name"`) {
		t.Fatalf("the server was not asked for the order: %q", ran)
	}

	v.grid.setValue(&v.src, 0, 1, db.Typed("edited"))
	before := slices.Clone(v.grid.sortSig.Peek())
	cursor = v.cursor
	// As a header click leaves it: a second click right after the first
	// would be a double click to the tester, whose clock does not move.
	v.grid.sortSig.Set([]ui.SortOrder{{Column: colID(2)}})
	testutil.WaitFor(t, tt, "the question about the pending change", func() bool { return a.Pending != nil })
	a.Pending.Cancel()
	tt.Frame()
	if !slices.Equal(v.grid.sortSig.Peek(), before) || v.cursor != cursor || v.grid.edits.count() != 1 {
		t.Fatal("Cancel did not keep the order and the change")
	}
}

// The table's rows filter on what was read, chart as a result's do, and
// Fetch All reads the rest.
func TestTableToolbarAndStatus(t *testing.T) {
	_, tt, _, _ := openNumbers(t, 5, 100)
	if err := tt.Click("Filter rows"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Type("row 4")
	tt.Frame()
	if !tt.HasText("1 matching · 5 rows") {
		t.Fatalf("no filtered count: %q", tt.Texts())
	}
	if err := tt.Click("Chart"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Series") {
		t.Fatalf("no chart: %q", tt.Texts())
	}

	_, tt, tb := openCustomers(t)
	v := tb.view
	if err := tt.Click("Fetch All"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "every row", func() bool { return v.done && len(v.src.Rows) == 2500 })
}

// lastStatement is the last statement the host recorded as run.
func lastStatement(a *FakeHost) string {
	ran := ""
	for _, e := range a.Events {
		if e.Kind == audit.KindStatement {
			ran = e.Statement
		}
	}
	return ran
}

// What asked about pending changes goes on after Discard, and after
// Apply once they are written.
func TestCheckPendingRunsThen(t *testing.T) {
	t.Parallel()
	a, tt, tb, file := openNumbers(t, 3, 100)
	v := tb.view
	ran := 0
	then := func() { ran++ }
	v.grid.setValue(&v.src, 0, 1, db.Typed("dropped"))
	v.CheckPending(then, nil)
	a.Pending.Discard()
	a.Pending = nil
	if ran != 1 || v.grid.edits.count() != 0 {
		t.Fatalf("Discard: then ran %d times, %d changes left", ran, v.grid.edits.count())
	}
	v.grid.setValue(&v.src, 0, 1, db.Typed("written"))
	v.CheckPending(then, nil)
	a.Pending.Apply()
	a.Pending = nil
	testutil.WaitFor(t, tt, "the review", func() bool { return a.Confirm != nil })
	a.Confirm.OnConfirm()
	a.Confirm = nil
	testutil.WaitFor(t, tt, "the apply", func() bool { return !v.applying && ran == 2 })
	if labelOf(t, file, 1) != "written" {
		t.Fatalf("Apply: %q in the database", labelOf(t, file, 1))
	}
}

// While changes are being written, a sort does not ask about them: it
// goes back, and what runs after the apply stays.
func TestSortWhileApplying(t *testing.T) {
	t.Parallel()
	a, tt, tb, _ := openNumbers(t, 3, 100)
	v := tb.view
	v.truncated = true // the server sorts
	v.grid.setValue(&v.src, 0, 1, db.Typed("edited"))
	v.applying = true
	v.bump()
	after := false
	v.afterApply = func() { after = true }
	before := slices.Clone(v.grid.sortSig.Peek())
	v.grid.sortSig.Set([]ui.SortOrder{{Column: colID(1)}})
	tt.Frame()
	if a.Pending != nil || !slices.Equal(v.grid.sortSig.Peek(), before) || v.grid.edits.count() != 1 {
		t.Fatalf("a sort while applying: asked %v, sort %+v, %d changes", a.Pending != nil, v.grid.sortSig.Peek(), v.grid.edits.count())
	}
	v.afterApply()
	if !after {
		t.Fatal("what runs after the apply was replaced")
	}
	v.applying = false
	v.bump()
}

// Rows that stopped before the last, at the limit or closed by another
// statement, sort on the server: the rows in memory are not all of them.
func TestSmartSortCutShort(t *testing.T) {
	t.Parallel()
	a, tt, tb, _ := openNumbers(t, 3, 100)
	v := tb.view
	v.truncated = true
	v.bump()
	cursor := v.cursor
	if err := tt.Click("label"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the rows read in order", func() bool { return v.cursor != cursor && !v.loading })
	if ran := lastStatement(a); !strings.Contains(ran, `ORDER BY "label"`) {
		t.Fatalf("ran %q", ran)
	}
}

// Cancel on the question about pending changes keeps the filter as it
// was, typed or from the Filter menu.
func TestFilterCancelKeepsFilter(t *testing.T) {
	t.Parallel()
	a, tt, tb, _ := openNumbers(t, 3, 100)
	v := tb.view
	v.grid.setValue(&v.src, 0, 1, db.Typed("edited"))
	if err := tt.Click("Filter"); err != nil {
		t.Fatal(err)
	}
	tt.Type("id > 1")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if a.Pending == nil {
		t.Fatal("no question")
	}
	a.Pending.Cancel()
	a.Pending = nil
	tt.Frame()
	if v.where != "" || v.typedWhere != "" || v.whereIn.Peek() != "" || v.count != -1 {
		t.Fatalf("after Cancel: where %q, typed %q, box %q, count %d", v.where, v.typedWhere, v.whereIn.Peek(), v.count)
	}
	v.addFilter(rowCond{col: 0, op: "=", vals: []any{int64(2)}})
	a.Pending.Cancel()
	a.Pending = nil
	if v.where != "" || len(v.menuFilters) != 0 {
		t.Fatalf("after Cancel of a menu filter: where %q, %d menu filters", v.where, len(v.menuFilters))
	}
	if v.grid.edits.count() != 1 {
		t.Fatal("the change went")
	}
}

// A read that does not start leaves no Fetch All waiting for the next one.
func TestFetchAllForgottenWhenReadRefused(t *testing.T) {
	t.Parallel()
	a, _, tb, _ := openNumbers(t, 3, 100)
	v := tb.view
	v.grid.setValue(&v.src, 0, 1, db.Typed("edited"))
	v.where = "1=1; DELETE FROM n"
	v.FetchAll()
	a.Pending.Discard()
	if v.allAfterRead || !strings.HasPrefix(v.err, "Filter:") {
		t.Fatalf("all after read %v, err %q", v.allAfterRead, v.err)
	}
}

// A filter cannot turn a read-only connection's read-only mode off.
func TestFilterCannotLeaveReadOnly(t *testing.T) {
	testutil.Integration(t)
	testutil.SeedPostgres(t)
	a := NewFakeHost(t)
	cfg := testutil.PGConfig()
	cfg.ReadOnly = true
	cn := a.AddConn(cfg)
	tt := testutil.NewTester(t, a.View, 1360, 860)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	a.OpenTable(cn, "", db.Object{Schema: "shop", Name: "customers", Kind: db.KindTable, Rows: -1}, PageData)
	tb := a.Tabs[0].(*TableTab)
	testutil.WaitFor(t, tt, "rows", func() bool { return tb.view.src.Rows != nil && tb.columns != nil && !tb.view.loading })
	events := len(a.Events)
	tb.view.where = "set_config('default_transaction_read_only', 'off', false) = 'off'"
	tb.view.reload()
	if !strings.HasPrefix(tb.view.err, "Filter:") || tb.view.loading || len(a.Events) != events {
		t.Fatalf("err %q, loading %v, events %+v", tb.view.err, tb.view.loading, a.Events[events:])
	}
}

// A filter is read under every quoting rule its engine can switch to, MySQL's
// executable comments unwrapped as each reads them: one that only reads with
// backslash escapes still holds code without them.
func TestCheckFilterEveryQuoting(t *testing.T) {
	t.Parallel()
	v := &Viewer{source: ViewerSource{Conn: &connection.Conn{Config: db.Config{Name: "my", Engine: db.MySQL}}}}
	for _, w := range []string{
		`id = 'a\' OR GET_LOCK('k', 0) -- '`,
		`id = 'a\' /*! OR GET_LOCK('k', 0) */ -- '`,
	} {
		if err := v.checkFilter(w); err == nil {
			t.Errorf("%s: allowed", w)
		}
	}
	if err := v.checkFilter(`name = 'O\'Brien'`); err != nil {
		t.Errorf("an escaped quote: %v", err)
	}
}

// While rows are read, a page fetched or a reload, the grid takes no edit:
// a page landing would number a row added meanwhile as a read one, and a
// reload drops edits.
func TestNoEditWhileReading(t *testing.T) {
	t.Parallel()
	_, tt, tb, _ := openNumbers(t, 300, 100)
	v := tb.view
	tt.Frame()
	if _, ok := tt.Find("Add Row"); !ok || v.grid.readOnly != "" {
		t.Fatalf("before reading: Add Row shown %v, read-only %q", ok, v.grid.readOnly)
	}
	before, _ := tt.Find("Export…")
	v.loading = true
	v.bump()
	tt.Frame()
	// Disabled, it keeps its place: the toolbar does not move.
	if at, _ := tt.Find("Export…"); at != before || v.grid.readOnly != "Reading the rows…" {
		t.Fatalf("while reading: Export… at %v, was %v; read-only %q", at, before, v.grid.readOnly)
	}
	v.loading = false
	v.bump()
	tt.Frame()
	if _, ok := tt.Find("Add Row"); !ok || v.grid.readOnly != "" {
		t.Fatalf("after reading: Add Row shown %v, read-only %q", ok, v.grid.readOnly)
	}
}

// A masked column's values stay masked in what applying edits shows and
// keeps: the review, the audit log and an error; the rows get the values.
func TestMaskedValuesNotShownOrAudited(t *testing.T) {
	t.Parallel()
	a, tt, tb, file := openNumbers(t, 3, 100)
	v := tb.view
	v.chooseMask("label", true)
	tt.Frame()
	if !v.grid.isMasked(1) {
		t.Fatal("label is not masked")
	}
	hidden := func(what, s string) {
		t.Helper()
		if strings.Contains(s, "hunter2") {
			t.Errorf("%s shows a masked value: %s", what, s)
		}
	}
	apply := func() {
		t.Helper()
		v.Review(nil)
		if a.Confirm == nil {
			t.Fatal("no review")
		}
		hidden("the review", a.Confirm.Preview)
		a.Confirm.OnConfirm()
		testutil.WaitFor(t, tt, "applied", func() bool { return !v.applying && !v.loading })
	}

	// A row gone since it was read: the update changes none, and fails.
	v.grid.setValue(&v.src, 1, 1, "hunter2-a")
	gone, err := db.Open(context.Background(), db.Config{Name: "s", Engine: db.SQLite, Database: file}, nil)
	if err != nil {
		t.Fatal(err)
	}
	gone.SQL.Exec("DELETE FROM n WHERE id = 2")
	gone.Close()
	apply()
	if len(a.Errors) == 0 {
		t.Fatal("updating a row gone did not fail")
	}
	hidden("the error", strings.Join(a.Errors, "\n"))

	v.grid.edits.clear()
	v.grid.setValue(&v.src, 0, 1, "hunter2-b")
	v.grid.addRow(&v.src)
	v.grid.setValue(&v.src, len(v.src.Rows), 1, "hunter2-c")
	apply()
	for _, e := range a.Events {
		hidden("the audit log", e.Statement+" "+e.Error)
	}
	if got := labelOf(t, file, 1); got != "hunter2-b" {
		t.Errorf("row 1 holds %q", got)
	}
}

// Viewer self-subscribes to live Settings/Conn changes via TrackSettings/TrackConn,
// TableTab shows compact EnvBadge only for Staging/Production, and status bar /
// filter builder / record view preserve controls across selection & refresh.
func TestViewerReactiveSettings(t *testing.T) {
	t.Parallel()
	a := NewFakeHost(t)
	file := filepath.Join(t.TempDir(), "s.sqlite")
	os.WriteFile(file, nil, 0o600)
	d, err := db.Open(context.Background(), db.Config{Name: "s", Engine: db.SQLite, Database: file}, nil)
	if err != nil {
		t.Fatal(err)
	}
	d.SQL.Exec("CREATE TABLE users (id INTEGER PRIMARY KEY, password TEXT, note TEXT)")
	d.SQL.Exec("INSERT INTO users VALUES (1, 'secret123', NULL), (2, 'secret456', 'hello')")
	d.Close()

	cn := a.AddConn(db.Config{ID: "prod", Name: "prod", Engine: db.SQLite, Database: file, Env: db.Production})
	tt := testutil.NewTester(t, func() {
		widgets.ApplyTheme("")
		a.View()
	}, 1200, 700)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	a.OpenTable(cn, "", db.Object{Schema: "main", Name: "users", Kind: db.KindTable, Rows: -1}, PageData)
	tb := a.Tabs[0].(*TableTab)
	v := tb.view
	testutil.WaitFor(t, tt, "rows", func() bool { return v.src.Rows != nil && tb.columns != nil && !v.loading })
	tt.Frame()

	// Production TableTab shows compact PROD EnvBadge; switching to Development hides it.
	if !tt.HasText("PROD") {
		t.Fatalf("Production TableTab missing PROD EnvBadge; texts: %q", tt.Texts())
	}
	cn.Config.Env = db.Development
	cn.OnChange()
	tt.Frame()
	if tt.HasText("PROD") || tt.HasText("DEV") {
		t.Fatalf("Development TableTab should not show EnvBadge; texts: %q", tt.Texts())
	}

	// Initially password is masked and NULL displays as "NULL".
	if tt.HasText("secret123") || !tt.HasText(MaskedText) || !tt.HasText("NULL") {
		t.Fatalf("initial masking/format wrong; texts: %q", tt.Texts())
	}

	// Changing ShowSensitive, ViewFormat, and GridFont via SaveSettings updates
	// Viewer reactively without any manual SyncSettings() call.
	a.Settings().ShowSensitive = true
	a.Settings().ViewFormat.NullText = "<nil>"
	a.Settings().GridFont = 18
	a.SaveSettings()
	tt.Frame()
	tt.Frame()
	if !tt.HasText("secret123") || !tt.HasText("<nil>") {
		t.Fatalf("Viewer did not react to live SaveSettings; texts: %q", tt.Texts())
	}

	// Clicking another cell with pending edits does not remount status bar Apply/Discard.
	v.grid.setValue(&v.src, 0, 2, db.Typed("edited"))
	tt.Frame()
	if !tt.HasText("Review and Apply") {
		t.Fatalf("Review and Apply missing")
	}
	remakesBefore := len(tt.Remakes())
	if err := tt.Click("secret456"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, r := range tt.Remakes()[remakesBefore:] {
		if r.Remade() {
			t.Errorf("clicking cell with pending edits caused remake: %s (%s)", r.At, r.Cause)
		}
	}

	// Open filter builder stays mounted across query version bumps.
	v.builder.Set(v.newFilterBuilder())
	tt.Frame()
	if !tt.HasText("Condition") {
		t.Fatal("filter builder did not mount")
	}
	remakesBefore = len(tt.Remakes())
	v.bump()
	tt.Frame()
	for _, r := range tt.Remakes()[remakesBefore:] {
		if r.Remade() {
			t.Errorf("query bump remounted filter builder: %s (%s)", r.At, r.Cause)
		}
	}
	v.builder.Set(nil)
	v.discard()
	tt.Frame()

	// Record view preserves Next row button focus when advancing rows.
	v.grid.mode.Set(viewRecord)
	tt.Frame()
	if err := tt.Click("Next row"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if v.grid.SelRow() != 1 || !tt.HasText("Row 2 of 2") {
		t.Fatalf("Next row did not advance: selRow=%d texts=%q", v.grid.SelRow(), tt.Texts())
	}
	if !tt.Focused("Next row") {
		t.Fatalf("Next row lost focus on row change")
	}

	// Unmounting Viewer (switching to Structure), then toggling ShowSensitive=false
	// and ReadOnly=true while hidden, must reconcile immediately upon remounting Data.
	v.grid.mode.Set(viewGrid)
	tb.Page.Set(PageStructure)
	tt.Frame()
	a.Settings().ShowSensitive = false
	a.SaveSettings()
	cn.Config.ReadOnly = true
	cn.OnChange()
	tt.Frame()
	tb.Page.Set(PageData)
	tt.Frame()
	tt.Frame()
	if tt.HasText("secret123") || !tt.HasText(MaskedText) {
		t.Fatalf("remounted Viewer exposed sensitive column after ShowSensitive=false while hidden; texts: %q", tt.Texts())
	}
	if v.grid.readOnly == "" {
		t.Fatal("remounted Viewer kept editable grid after connection became ReadOnly while hidden")
	}
}
