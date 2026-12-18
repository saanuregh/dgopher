package app

import (
	"image"
	"image/color"
	"slices"
	"strings"
	"testing"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func showsText(tt *ui.Tester, want string) bool {
	return slices.ContainsFunc(tt.Texts(), func(s string) bool { return strings.Contains(s, want) })
}

// Dialogs that write or restore name the connection and environment they
// act on, in the band the confirm dialog has.
func TestWritingDialogsShowEnvBand(t *testing.T) {
	t.Parallel()
	const band = "lite · Production"
	a, tt, cn, _ := liteApp(t, db.Production)
	if _, err := cn.DB().SQL.Exec(`CREATE TABLE items (id integer primary key, name text)`); err != nil {
		t.Fatal(err)
	}
	closeAll := func() {
		a.dialogSlots.sqlFile.Clear()
		a.dialogSlots.backup.Clear()
		a.dialogSlots.importing.Clear()
		a.dialogSlots.copying.Clear()
		a.dialogSlots.filling.Clear()
		a.confirm.Clear()
	}

	a.startSQLFileRun(cn, "", writeSQL(t, "w.sql", "INSERT INTO items VALUES (1, 'a');\n"), "")
	testutil.WaitFor(t, tt, "the Run SQL File band", func() bool { return showsText(tt, band) })
	testutil.Snapshot(t, tt, "run-sql-file-env-band")
	closeAll()

	a.openBackup(cn, "", true)
	testutil.WaitFor(t, tt, "the Restore band", func() bool { return showsText(tt, band) })
	closeAll()

	a.openImportOf(cn, "", "main", nil, writeSQL(t, "rows.csv", "id,name\n1,a\n"))
	testutil.WaitFor(t, tt, "the Import band", func() bool { return showsText(tt, band) })
	closeAll()

	a.openFill(cn, "", db.Object{Schema: "main", Name: "items", Kind: db.KindTable})
	testutil.WaitFor(t, tt, "the Generate Test Data band", func() bool { return showsText(tt, band) })
	closeAll()

	dev := addConn(a, db.Config{ID: "dev", Name: "dev", Engine: db.SQLite, Database: writeSQL(t, "dev.sqlite", "")})
	connectNow(t, a, tt, dev)
	a.openCopy(dev, "", "main", nil)
	tt.Frame()
	tt.Frame()
	if showsText(tt, "· Production") || showsText(tt, "dev · ") {
		t.Fatalf("a band before a target is chosen: %q", tt.Texts())
	}
	a.dialogSlots.copying.Peek().target.label.Set(targetLabel(cn))
	testutil.WaitFor(t, tt, "the Copy Tables target band", func() bool { return showsText(tt, band) })
	testutil.Snapshot(t, tt, "copy-tables-env-band")
	closeAll()

	// Row Compare dialog shows reactive EnvBand once a target connection is chosen.
	a.openRowCompare(dev, "", db.Object{Schema: "main", Name: "items", Kind: db.KindTable})
	tt.Frame()
	tt.Frame()
	if showsText(tt, band) {
		t.Fatalf("row compare showed Production band before target was chosen: %q", tt.Texts())
	}
	a.dialogSlots.rowCompare.Peek().target.label.Set(targetLabel(cn))
	testutil.WaitFor(t, tt, "the Row Compare target band", func() bool { return showsText(tt, band) })
	a.dialogSlots.rowCompare.Clear()
	tt.Frame()

	// Idle transaction rollback dialog shows EnvBand for its connection.
	qProd := query.New(a, cn, "", "tx-tab", "BEGIN;")
	a.idleWarn.Set(&idleWarning{
		open:     ui.NewSignal(true),
		tab:      qProd,
		deadline: a.Now().Add(30 * time.Second),
	})
	testutil.WaitFor(t, tt, "the idle tx EnvBand", func() bool { return showsText(tt, band) })
	a.idleWarn.Clear()
	tt.Frame()

	// Pending Transactions commit confirmation shows EnvBand for its target connection.
	pt := newPendingTxTab(a)
	a.AddTab(pt)
	pt.ask.Set(&pendingCommitAsk{
		open: ui.NewSignal(true),
		rows: []*pendingRow{{h: qProd}},
	})
	testutil.WaitFor(t, tt, "the pending tx commit EnvBand", func() bool { return showsText(tt, band) })
	pt.ask.Set(nil)
	a.closeTabOf(pt)
	tt.Frame()

	// Users & Roles account form shows EnvBand for its connection.
	ut := newUsersTab(a, cn)
	a.AddTab(ut)
	ut.openForm(formNewUser)
	testutil.WaitFor(t, tt, "the users form EnvBand", func() bool { return showsText(tt, band) })
	ut.form.Set(nil)
	a.closeTabOf(ut)
	tt.Frame()
}

type placedTestTab struct {
	places []connection.Place
}

func (*placedTestTab) Title() string                { return "Multi" }
func (*placedTestTab) Connection() *connection.Conn { return nil }
func (*placedTestTab) CloseReason() string          { return "" }
func (*placedTestTab) Close()                       {}
func (*placedTestTab) View()                        { ui.Text("multi-placed") }
func (t *placedTestTab) Places() []connection.Place { return t.places }

// A Placed tab without a single Connection() shows the highest-risk EnvStripe
// across its places when any place is Staging or Production.
func TestWorkspaceTopEnvBarMultiPlacedHighestRisk(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	dev := addConn(a, db.Config{ID: "dev", Name: "dev", Engine: db.SQLite, Database: ":memory:", Env: db.Development})
	prod := addConn(a, db.Config{ID: "prod", Name: "prod", Engine: db.SQLite, Database: ":memory:", Env: db.Production})
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	a.AddTab(&placedTestTab{places: []connection.Place{{Conn: dev}, {Conn: prod}}})
	tt.Frame()
	img := tt.Image()
	maxX := min(1100, img.Bounds().Max.X-20)
	got := countBandPixels(img, widgets.EnvironmentColor(db.Production), 400, maxX, 34, 46)
	wantPixels := (maxX - 400) * 2
	if got < wantPixels {
		t.Fatalf("multi-placed dev+prod tab expected >=%d Production stripe pixels, got %d", wantPixels, got)
	}
}

func countBandPixels(img image.Image, want style.Color, minX, maxX, minY, maxY int) int {
	b := img.Bounds()
	minX = max(minX, b.Min.X)
	maxX = min(maxX, b.Max.X)
	minY = max(minY, b.Min.Y)
	maxY = min(maxY, b.Max.Y)
	abs := func(a, b int) int {
		if a < b {
			return b - a
		}
		return a - b
	}
	n := 0
	for y := minY; y < maxY; y++ {
		for x := minX; x < maxX; x++ {
			c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			if abs(int(c.R), int(want.R)) <= 8 && abs(int(c.G), int(want.G)) <= 8 && abs(int(c.B), int(want.B)) <= 8 {
				n++
			}
		}
	}
	return n
}

// The workspace top 3px environment bar stays visible across themes, tab opens
// and clicks, table pages, live environment edits, sidebar toggles, compact
// heights, and closing and reopening tabs; live edits also update the toolbar's
// RunsOn pill and transaction buttons.
func TestWorkspaceTopEnvBarVisible(t *testing.T) {
	t.Parallel()
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		t.Run(name, func(t *testing.T) {
			a := newTestApp(t)
			dev := addConn(a, db.Config{ID: "dev", Name: "dev", Engine: db.SQLite, Database: ":memory:", Env: db.Development})
			prod := addConn(a, db.Config{ID: "prod", Name: "prod", Engine: db.SQLite, Database: ":memory:", Env: db.Production})
			tt := testutil.NewTester(t, a.viewMain, 1200, 800)
			tt.SetDark(dark)
			tt.Frame()
			tt.Frame()
			connectNow(t, a, tt, dev)
			connectNow(t, a, tt, prod)
			if _, err := prod.DB().SQL.Exec(`CREATE TABLE items (id integer primary key, name text)`); err != nil {
				t.Fatal(err)
			}

			checkBar := func(label string, want style.Color) {
				t.Helper()
				img := tt.Image()
				maxX := min(1100, img.Bounds().Max.X-20)
				got := countBandPixels(img, want, 400, maxX, 34, 46)
				wantPixels := (maxX - 400) * 2
				if got < wantPixels {
					testutil.Snapshot(t, tt, "envbar-fail-"+name+"-"+label)
					t.Errorf("%s/%s: expected >=%d band pixels of %v in y=34..46, got %d", name, label, wantPixels, want, got)
				}
			}

			// Opening the first tab from the Welcome screen must paint the band on the first frame.
			qProd := query.New(a, prod, "", "qprod", "SELECT 1;")
			a.AddTab(qProd)
			tt.Frame()
			checkBar("welcome-to-prod-1frame", widgets.EnvironmentColor(db.Production))

			qDev := query.New(a, dev, "", "qdev", "SELECT 2;")
			a.AddTab(qDev)
			tt.Frame()
			checkBar("add-dev-1frame", widgets.EnvironmentColor(db.Development))

			if err := tt.Click("qprod"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			checkBar("click-prod-1frame", widgets.EnvironmentColor(db.Production))

			if err := tt.Click("qdev"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			checkBar("click-dev-1frame", widgets.EnvironmentColor(db.Development))

			dev.Config.Env = db.Production
			dev.Changed()
			tt.Frame()
			checkBar("stay-on-dev-edited-to-prod", widgets.EnvironmentColor(db.Production))
			if _, ok := tt.Find("Runs on dev, Production"); !ok {
				t.Errorf("%s: RunsOn toolbar pill did not update after live env edit", name)
			}
			if _, ok := tt.Find("Commit"); !ok {
				t.Errorf("%s: manual-commit toolbar buttons did not appear after live edit to Production", name)
			}

			a.OpenTable(prod, "", db.Object{Schema: "main", Name: "items", Kind: db.KindTable}, 0)
			waitIdle(t, a, tt)
			tt.Frame()
			checkBar("table-data", widgets.EnvironmentColor(db.Production))

			if err := tt.Click("Structure"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			checkBar("table-structure", widgets.EnvironmentColor(db.Production))

			if err := tt.Click("DDL"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			checkBar("table-ddl", widgets.EnvironmentColor(db.Production))

			if err := tt.Click("Diagram"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			checkBar("table-diagram", widgets.EnvironmentColor(db.Production))

			tt.Resize(900, 300)
			tt.Frame()
			checkBar("compact-height", widgets.EnvironmentColor(db.Production))
			tt.Resize(1200, 800)
			tt.Frame()

			a.layout.SidebarHidden.Set(true)
			tt.Frame()
			checkBar("sidebar-hidden", widgets.EnvironmentColor(db.Production))
			a.layout.SidebarHidden.Set(false)
			tt.Frame()
			checkBar("sidebar-shown", widgets.EnvironmentColor(db.Production))

			for a.focusedWindow().tabCount() > 0 {
				a.closeActive()
				tt.Frame()
			}
			a.AddTab(query.New(a, prod, "", "qprod2", "SELECT 3;"))
			tt.Frame()
			checkBar("reopen-after-empty", widgets.EnvironmentColor(db.Production))
		})
	}
}

// The connection form's top environment bar reflects the chosen environment or
// custom color across host edits, engine switches, window sizes, and themes.
func TestConnFormTopEnvBarVisible(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)

	checkDialogBar := func(label string, want style.Color, wantPresent bool) {
		t.Helper()
		img := tt.Image()
		// A 1100x780 sheet centered in 1200x840 places its top border at y=30.
		got := countBandPixels(img, want, 100, 1100, 26, 40)
		if wantPresent && got < 1500 {
			testutil.Snapshot(t, tt, "connform-bar-fail-"+label)
			t.Errorf("%s: expected >=1500 dialog top bar pixels of %v in y=26..40, got %d", label, want, got)
		}
		if !wantPresent && got > 0 {
			t.Errorf("%s: expected 0 pixels of %v when unchosen, got %d", label, want, got)
		}
	}

	checkDialogBar("initial-localhost", widgets.EnvironmentColor(db.Development), true)

	f.cfg.Host = "db.example.com"
	f.sync()
	tt.Frame()
	checkDialogBar("remote-unchosen", widgets.EnvironmentColor(db.Development), false)

	if err := tt.Click("Production"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	checkDialogBar("remote-after-click-prod", widgets.EnvironmentColor(db.Production), true)

	cn := addConn(a, db.Config{ID: "p1", Name: "p1", Engine: db.Postgres, Host: "db.example.com", Env: db.Production})
	a.openConnForm(cn)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	checkDialogBar("edit-prod", widgets.EnvironmentColor(db.Production), true)

	tt.SetDark(true)
	tt.Resize(700, 700)
	a.openConnForm(nil)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	img := tt.Image()
	// In a 700x700 window the sheet shrinks to 660x660 with its top edge at y=20.
	if got := countBandPixels(img, widgets.EnvironmentColor(db.Development), 60, 640, 18, 28); got < 1000 {
		testutil.Snapshot(t, tt, "connform-bar-fail-narrow-dark")
		t.Errorf("narrow-dark: expected >=1000 green bar pixels in y=18..28, got %d", got)
	}

	tt.Resize(1200, 840)
	tt.Frame()
	f2 := a.dialogSlots.connForm.Peek()
	for _, eng := range []db.Engine{db.SQLite, db.DuckDB, db.ClickHouse, db.Redis, db.MongoDB, db.Postgres} {
		f2.chooseEngine(eng.Label())
		tt.Frame()
		checkDialogBar("engine-"+string(eng), widgets.EnvironmentColor(db.Development), true)
	}

	if err := tt.Click("Blue"); err != nil {
		t.Fatalf("click Blue color: %v", err)
	}
	tt.Frame()
	checkDialogBar("custom-blue", style.Hex("#2563eb"), true)

	if err := tt.Click("Auto"); err != nil {
		t.Fatalf("click Auto color: %v", err)
	}
	tt.Frame()
	checkDialogBar("back-to-auto", widgets.EnvironmentColor(db.Development), true)

	// Verify mounting with an initially transparent band still repaints once an environment is picked.
	a.dialogSlots.connForm.Clear()
	tt.Frame()
	a.openConnForm(nil)
	f3 := a.dialogSlots.connForm.Peek()
	f3.cfg.Host = "remote.example.com"
	f3.sync()
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	checkDialogBar("mounted-transparent", widgets.EnvironmentColor(db.Development), false)
	if err := tt.Click("Staging"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	checkDialogBar("mounted-transparent-then-staging", widgets.EnvironmentColor(db.Staging), true)

	a.dialogSlots.connForm.Clear()
	tt.Frame()
	a.openConnForm(nil)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	checkDialogBar("reopened-localhost", widgets.EnvironmentColor(db.Development), true)
	if err := tt.Click("Host"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("prod.example.com")
	tt.Frame()
	checkDialogBar("typed-remote-unchosen", widgets.EnvironmentColor(db.Development), false)
	if err := tt.Click("Production"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	checkDialogBar("typed-remote-then-prod", widgets.EnvironmentColor(db.Production), true)
	testutil.Snapshot(t, tt, "connform-env-prod-dark")

	if err := tt.Click("Staging"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	checkDialogBar("typed-remote-then-staging", widgets.EnvironmentColor(db.Staging), true)
	testutil.Snapshot(t, tt, "connform-env-staging-dark")

	if err := tt.Click("Development"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	checkDialogBar("typed-remote-then-dev", widgets.EnvironmentColor(db.Development), true)

	if err := tt.Click("Production"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	checkDialogBar("typed-remote-then-prod-again", widgets.EnvironmentColor(db.Production), true)

	tt.SetDark(false)
	tt.Frame()
	if err := tt.Click("Staging"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	checkDialogBar("typed-remote-staging-light", widgets.EnvironmentColor(db.Staging), true)
	testutil.Snapshot(t, tt, "connform-env-staging-light")
}
