package app

import (
	"strings"
	"testing"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/testutil"
	"dgopher/internal/trust"

	"github.com/egoist/mygo/ui"
)

// openSheet opens the connection sheet, of cn or of a new connection, in
// a window w by h, once it has come in.
func openSheet(t *testing.T, a *App, w, h int, cn *connection.Conn) (*ui.Tester, *connForm) {
	t.Helper()
	tt := testutil.NewTester(t, a.viewMain, float32(w), float32(h))
	a.openConnForm(cn)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	return tt, a.dialogSlots.connForm.Peek()
}

// clickOptions opens the Options section from its heading, once the form
// is scrolled down to it.
func clickOptions(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if r, ok := tt.Find("Shown as"); ok {
		tt.Scroll(ui.Point{X: r.X, Y: r.Y}, 0, 2000)
		tt.Frame()
	}
	if err := tt.Click("Options"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	tt.Frame()
}

// engineRows are the engines and presets the list shows.
func engineRows(tt *ui.Tester) []string {
	var rows []string
	for _, c := range engineChoices(true) {
		if r, ok := tt.AccessByRole(ui.RoleListItem, c.choice()); ok && r.Bounds.H > 0 {
			rows = append(rows, c.choice())
		}
	}
	return rows
}

// The search box, focused as the sheet opens, filters the engines by
// label, mark and URL scheme in any case, choosing the first match: the
// form follows at once. Up and Down choose among the rows; Escape clears
// the box before it closes the sheet.
func TestEngineListFilters(t *testing.T) {
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	if !tt.Focused("Search, or paste a URL") {
		t.Fatal("the search box has no focus as the sheet opens")
	}
	tt.Type("mon")
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-sheet-search")
	if rows := engineRows(tt); strings.Join(rows, ",") != "MongoDB" || f.engine != "MongoDB" || !tt.HasText("1 of 20 · Esc clears") {
		t.Fatalf("mon: rows %q, engine %q: %q", rows, f.engine, tt.Texts())
	}
	if !tt.HasText("New MongoDB Connection") || !tt.HasText("Replica set") {
		t.Fatal("the form did not follow the engine")
	}
	for query, want := range map[string]string{"MY": "MySQL", "mssql": "SQL Server", "rd": "Redis", "SUPA": "Supabase (PostgreSQL)"} {
		f.query = ""
		f.sync()
		tt.Frame()
		tt.Type(query)
		tt.Frame()
		if rows := engineRows(tt); len(rows) == 0 || rows[0] != want || f.chosenChoice() != want {
			t.Errorf("%s: rows %q, chosen %q", query, rows, f.chosenChoice())
		}
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if f.query != "" || a.dialogSlots.connForm.Peek() == nil || len(engineRows(tt)) != 20 {
		t.Fatalf("Escape: query %q, open %v, %d rows", f.query, a.dialogSlots.connForm.Peek() != nil, len(engineRows(tt)))
	}
	f.chooseEngine("PostgreSQL")
	tt.Frame()
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if f.engine != engineChoices(false)[1].engine.Label() {
		t.Fatalf("Down chose %q", f.engine)
	}
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	if f.engine != "PostgreSQL" {
		t.Fatalf("Up chose %q", f.engine)
	}
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if !tt.Focused("Host") {
		t.Fatal("Tab did not go to Host")
	}
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	if !tt.Focused("Search, or paste a URL") {
		t.Fatal("the search key did not focus the box")
	}
	if k := keymap.PendingIn(a.focusedWindow().ctx); k != "" {
		t.Fatalf("the search key also waits for a second key: %q", k)
	}
}

// A search that matches nothing says so, and that the box takes a URL or
// a path too; the form keeps its engine.
func TestEngineListNoMatch(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	tt.Type("sybase")
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-sheet-no-match")
	if !tt.HasText("No engine matches “sybase”.") || !tt.HasText("A URL or a file path works here too.") || !tt.HasText("0 of 20 · Esc clears") {
		t.Fatalf("no match: %q", tt.Texts())
	}
	if f.engine != "PostgreSQL" || len(engineRows(tt)) != 0 {
		t.Fatalf("engine %q, rows %q", f.engine, engineRows(tt))
	}
}

// A URL or a database file's path pasted in the search box fills the
// form, and goes from the box, with its password: the form forgets it.
// One pasted in Host does the same.
func TestEngineListTakesURL(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	tt.Type("mysql://app:s3cret@db.internal:3307/shop")
	tt.Frame()
	if f.engine != "MySQL" || f.cfg.Host != "db.internal" || f.port != "3307" || f.cfg.User != "app" || f.cfg.Database != "shop" || f.cfg.Password != "s3cret" {
		t.Fatalf("filled %+v", f.cfg)
	}
	if f.query != "" || f.urlErr != "" || testutil.HasTextContaining(tt, "s3cret") {
		t.Fatalf("the URL stayed: %q, %q", f.query, tt.Texts())
	}
	tt.Type("/data/shop.sqlite")
	tt.Frame()
	if f.engine != "SQLite" || f.cfg.Database != "/data/shop.sqlite" || f.query != "" {
		t.Fatalf("from a path: engine %q, file %q, box %q", f.engine, f.cfg.Database, f.query)
	}
	f.syncEngineChoice(db.Postgres)
	f.cfg.Host = ""
	f.focus = fieldHost
	f.sync()
	f.bumpFocus()
	tt.Frame()
	tt.Type("postgres://pg@pg.internal:5433/app")
	tt.Frame()
	if f.engine != "PostgreSQL" || f.cfg.Host != "pg.internal" || f.port != "5433" || f.cfg.Database != "app" {
		t.Fatalf("pasted in Host: engine %q, %+v", f.engine, f.cfg)
	}
}

// A URL that cannot be read stays in the box, with why under it, and the
// form as it was.
func TestEngineListKeepsBadURL(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	bad := "postgres://app@db/billing?sslmode=maybe"
	tt.Type(bad)
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-sheet-bad-url")
	if f.query != bad || f.urlErr == "" || !tt.HasText(f.urlErr) || f.cfg.Host != "localhost" {
		t.Fatalf("box %q, error %q, host %q: %q", f.query, f.urlErr, f.cfg.Host, tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if f.query != "" || a.dialogSlots.connForm.Peek() == nil {
		t.Fatal("Escape did not clear the box first")
	}
}

// Under 1000 px of window the route panel goes and Test Connection takes
// the keys' place in the footer; under 760 px the engine list goes too,
// and Change engine brings it back.
func TestSheetNarrowWindow(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 900, 700, nil)
	f.cfg.Name = "Billing"
	f.sync()
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-sheet-narrow")
	test, ok := tt.Find("Test Connection")
	cancel, _ := tt.Find("Cancel")
	if tt.HasText("In the navigator") || !ok || test.X > cancel.X || abs(test.Y+test.H/2-cancel.Y-cancel.H/2) > 1 || tt.HasText("save and connect") {
		t.Fatalf("900 px: test at %v, cancel at %v: %q", test, cancel, tt.Texts())
	}
	if !tt.HasText("Search, or paste a URL") || tt.HasText("Change engine") {
		t.Fatal("900 px has no engine list")
	}
	tt.Resize(700, 700)
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-sheet-narrowest")
	if tt.HasText("Search, or paste a URL") || !tt.HasText("Change engine") {
		t.Fatalf("700 px: %q", tt.Texts())
	}
	if err := tt.Click("Change engine"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Search, or paste a URL") {
		t.Fatal("Change engine did not bring the list")
	}
}

// Editing shows no engine list until Change engine, which brings it with
// the connection's engine chosen and no hosted presets.
func TestEditHidesEngineList(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "ledger", Name: "Ledger", Engine: db.MySQL, Host: "ledger.example.com", User: "app", Env: db.Staging})
	tt, f := openSheet(t, a, 1200, 840, cn)
	if tt.HasText("Search, or paste a URL") || !tt.HasText("Ledger") || !tt.HasText("· edit") {
		t.Fatalf("edit: %q", tt.Texts())
	}
	if !tt.Focused("Host") {
		t.Error("the edit does not start in Host")
	}
	if err := tt.Click("Change engine"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-sheet-change-engine")
	row, ok := tt.AccessByRole(ui.RoleListItem, "MySQL")
	if !ok || !row.Selected || tt.HasText("Neon") || tt.HasText("Change engine") {
		t.Fatalf("the list: MySQL %v selected %v: %q", ok, row.Selected, tt.Texts())
	}
	if err := tt.Click("MariaDB"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if f.engine != "MariaDB" || f.cfg.Host != "ledger.example.com" || f.cfg.User != "app" || !tt.HasText("Search, or paste a URL") {
		t.Fatalf("after choosing: %q %+v", f.engine, f.cfg)
	}
}

// The password's source is a menu at the end of its label's line: the
// one chosen ticked, the field and the line under it following it.
func TestPasswordSourceMenu(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	if pw, _ := tt.AccessByRole(ui.RoleTextField, "Password"); tt.HasText("Kept in the system keychain") || !tt.HasText("Keychain") || pw.Description == "" {
		t.Fatalf("keychain: %+v: %q", pw, tt.Texts())
	}
	if err := tt.Click("Password from"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-sheet-password-menu")
	if item, ok := tt.AccessByRole(ui.RoleMenuItemCheckBox, "System keychain"); !ok || !item.Checked {
		t.Fatalf("the menu: %v %+v: %q", ok, item, tt.Texts())
	}
	for _, l := range passwordSources[:trust.SourceIdentity] {
		if !tt.HasText(l) {
			t.Errorf("the menu has no %q", l)
		}
	}
	if err := tt.Click("Environment variable"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if f.source != "Environment variable" || !tt.HasText("Variable") || !tt.HasText("Not stored. Read each time you connect.") {
		t.Fatalf("variable: %q", tt.Texts())
	}
	note, _ := tt.AccessNamed("Not stored. Read each time you connect.")
	if !strings.Contains(note.Description, "Read from the variable above each time you connect") {
		t.Errorf("the line's tooltip: %q", note.Description)
	}
	for src, line := range map[trust.PasswordSource]string{
		trust.SourceCommand: "Not stored. Runs without a shell; approved once per computer.",
		trust.SourceAsk:     "Kept in memory until you disconnect.",
	} {
		f.source = passwordSources[src]
		f.sync()
		tt.Frame()
		if !tt.HasText(line) || !tt.HasText(passwordSourceNames[src]) {
			t.Errorf("%s: %q", passwordSources[src], tt.Texts())
		}
	}
	f.syncEngineChoice(db.MySQL)
	f.source, f.tls = passwordSources[trust.SourceIdentity], tlsLabels[db.TLSVerifyFull]
	f.sync()
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-sheet-cloud-identity")
	if !tt.HasText("A cloud login's token; verified TLS only.") || !tt.HasText("AWS region") || !tt.HasText("AWS profile") || !tt.HasText("Identity") {
		t.Fatalf("identity: %q", tt.Texts())
	}
}

// The Options heading opens and closes the section: closed, it says what
// the section holds, or how many settings are changed.
func TestOptionsHeadingOpens(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	if !tt.HasText("Auto-connect, commit, idle limits, keep-alive, timeout") || tt.HasText("Keep-alive") {
		t.Fatalf("closed: %q", tt.Texts())
	}
	clickOptions(t, tt)
	if !f.optionsOpen || !tt.HasText("Keep-alive") || !tt.HasText("Statement timeout") {
		t.Fatalf("open: %q", tt.Texts())
	}
	f.keepAliveText, f.cfg.AutoConnect = "60", true
	f.sync()
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-sheet-options-open")
	if !tt.HasText("2 changed") {
		t.Fatalf("changed: %q", tt.Texts())
	}
	if tip, _ := tt.AccessNamed("Keep-alive"); !strings.Contains(tip.Description, "firewalls and proxies") {
		t.Errorf("the keep-alive's tooltip: %q", tip.Description)
	}
	if err := tt.Click("Options"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if f.optionsOpen || tt.HasText("Keep-alive") || !tt.HasText("2 changed") {
		t.Fatalf("closed again: %q", tt.Texts())
	}
}

func abs(v float32) float32 { return max(v, -v) }

// Import from DBeaver leaves the sheet as Escape does, asking first once
// something was typed, then opens the import.
func TestImportFromSheetAsksFirst(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Host = "db.example.com"
	f.sync()
	tt.Frame()
	if err := tt.Click("Import from DBeaver…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Discard your changes?") || a.dialogSlots.dbeaverImport.Peek() != nil {
		t.Fatalf("no question first: %q", tt.Texts())
	}
	if err := tt.Click("Keep Editing"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.dialogSlots.connForm.Peek() == nil || a.dialogSlots.dbeaverImport.Peek() != nil {
		t.Fatal("Keep Editing left the sheet")
	}
	if err := tt.Click("Import from DBeaver…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Discard"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.dialogSlots.connForm.Peek() != nil || a.dialogSlots.dbeaverImport.Peek() == nil || a.dialogSlots.dbeaverImport.Peek().project != a.projects[0] {
		t.Fatalf("after Discard: sheet %v, import %v", a.dialogSlots.connForm.Peek() != nil, a.dialogSlots.dbeaverImport.Peek() != nil)
	}
}

// Under a TLS that does not verify, the client certificate's field waits
// behind a button after TLS's note, and shows once asked for or set;
// verifying, it shows beside the CA certificate.
func TestClientCertificateOffer(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	icon := func() ui.AccessInfo {
		b, ok := tt.AccessByRole(ui.RoleButton, "Add a client certificate")
		if !ok {
			t.Fatalf("no certificate icon: %q", tt.Texts())
		}
		return b
	}
	for _, mode := range []db.TLSMode{db.TLSPrefer, db.TLSRequire} {
		f.tls, f.showClientCert = tlsLabels[mode], false
		f.sync()
		tt.Frame()
		if _, ok := tt.Find("Choose the Client Certificate"); ok || !strings.Contains(icon().Description, "Client certificate…") {
			t.Fatalf("%s: %q", mode, tt.Texts())
		}
	}
	b := icon().Bounds
	tt.ClickAt(ui.Point{X: b.X + b.W/2, Y: b.Y + b.H/2})
	tt.Frame()
	if !tt.Focused("Choose the Client Certificate") || tt.HasText("Client key") {
		t.Fatalf("asked for: %q", tt.Texts())
	}
	f.cfg.CertFile, f.showClientCert = "/c.pem", false
	f.sync()
	tt.Frame()
	if !tt.HasText("Client key") {
		t.Fatal("a certificate set shows no key")
	}
	f.cfg.CertFile, f.tls = "", tlsLabels[db.TLSVerifyFull]
	f.sync()
	tt.Frame()
	ca, okCA := tt.Find("CA certificate")
	cert, okCert := tt.Find("Client certificate")
	if !okCA || !okCert || ca.Y != cert.Y {
		t.Fatalf("verifying: CA %v, certificate %v", ca, cert)
	}
	f.tls = tlsLabels[db.TLSDisable]
	f.sync()
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, "Add a client certificate"); ok {
		t.Fatal("a certificate offered with TLS off")
	}
}

// A hop's title is never cut: a TLS mark that does not fit beside it
// moves to the detail's line.
func TestHopTitleNotCut(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.chooseEngine("MongoDB")
	f.cfg.Host, f.cfg.Mongo.ReplicaSet, f.tls = "mongo-1.internal.example.com", "rs0", tlsLabels[db.TLSVerifyFull]
	f.sync()
	tt.Frame()
	title, ok := tt.Find("Replica set rs0 and sign in")
	mark, _ := tt.Find("TLS will verify")
	if !ok || mark.Y <= title.Y {
		t.Fatalf("title %v, mark %v: %q", title, mark, tt.Texts())
	}
	f.cfg.Mongo.ReplicaSet, f.tls = "", tlsLabels[db.TLSRequire]
	f.sync()
	tt.Frame()
	title, _ = tt.Find("Server and sign in")
	mark, _ = tt.Find("TLS required")
	if mark.Y != title.Y && abs(mark.Y-title.Y) > 3 {
		t.Fatalf("a mark that fits moved: title %v, mark %v", title, mark)
	}
}
