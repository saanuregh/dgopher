package app

import (
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/widgets"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// An idle limit's box reads minutes, never, or empty for the
// environment's, and writes them back from seconds.
func TestIdleLimitText(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		text    string
		seconds int
		bad     bool
	}{
		{"", 0, false}, {"0", 0, false}, {"15", 900, false}, {"never", -1, false}, {"NEVER", -1, false},
		{" 15 ", 900, false}, {"abc", 0, true}, {"-3", 0, true}, {"2000", 0, true}, {"1.5", 90, false},
	} {
		got, err := idleLimitSeconds(c.text)
		if got != c.seconds || (err != nil) != c.bad {
			t.Errorf("%q: %d, %v", c.text, got, err)
		}
	}
	for seconds, want := range map[int]string{0: "", 900: "15", -1: "never", 5400: "90", 90: "1.5"} {
		if got := idleLimitText(seconds); got != want {
			t.Errorf("%d seconds: %q, want %q", seconds, got, want)
		}
	}
}

// themedTester is a tester of a's window, w by h, in the dark theme when
// dark is set.
func themedTester(t *testing.T, a *App, w, h int, dark bool) *ui.Tester {
	t.Helper()
	if dark {
		a.settings.Theme = "dark"
	}
	tt := testutil.NewTester(t, a.viewMain, float32(w), float32(h))
	tt.SetDark(dark)
	return tt
}

// openOptions opens a new connection's sheet with its Options open and in
// view, in env.
func openOptions(t *testing.T, env db.Environment, dark bool) (*App, *ui.Tester, *connForm) {
	t.Helper()
	a := newTestApp(t)
	tt := themedTester(t, a, 1200, 840, dark)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm.Peek()
	f.env, f.envChosen = map[db.Environment]int{db.Development: 0, db.Staging: 1, db.Production: 2}[env], true
	f.sync()
	tt.Frame()
	tt.Advance(time.Second)
	clickOptions(t, tt)
	tt.Advance(time.Second)
	return a, tt, f
}

// Never is a choice of the idle box's menu: the box reads never and its
// unit goes; the default empties it again.
func TestOptionsNeverFromMenu(t *testing.T) {
	t.Parallel()
	_, tt, f := openOptions(t, db.Development, false)
	if err := tt.Click("Disconnect when idle for: the default or never"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Default: 240 min") {
		t.Fatalf("no menu: %q", tt.Texts())
	}
	units := strings.Count(strings.Join(tt.Texts(), "\n"), "\nmin\n")
	if err := tt.Click("Never"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	box, _ := tt.AccessNamed("Disconnect when idle for, minutes")
	if f.config().IdleConnectionTimeout != -1 || box.Value != "never" || strings.Count(strings.Join(tt.Texts(), "\n"), "\nmin\n") != units-1 {
		t.Fatalf("Never: saved %d, box %q: %q", f.config().IdleConnectionTimeout, box.Value, tt.Texts())
	}
	if err := tt.Click("Disconnect when idle for: the default or never"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Default: 240 min"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	box, _ = tt.AccessNamed("Disconnect when idle for, minutes")
	if f.config().IdleConnectionTimeout != 0 || box.Value != "" || box.Placeholder != "240" {
		t.Fatalf("the default: saved %d, box %q, placeholder %q", f.config().IdleConnectionTimeout, box.Value, box.Placeholder)
	}
}

// An empty box shows what it takes: the environment's default, off or
// none.
func TestOptionsShowDefaultsOfEnvironment(t *testing.T) {
	t.Parallel()
	minutes := func(d time.Duration) string { return strconv.Itoa(int(d.Minutes())) }
	for env, want := range map[db.Environment][4]string{
		db.Development: {"30", "240", "off", "none"},
		// Production's, from the connection's defaults: 10 and 60 minutes.
		db.Production: {minutes(connection.DefaultIdleTx(db.Production)), minutes(connection.DefaultIdleConnection(db.Production)), "off", "none"},
	} {
		_, tt, _ := openOptions(t, env, false)
		for i, name := range []string{"Roll back when idle for, minutes", "Disconnect when idle for, minutes", "Keep-alive, seconds", "Statement timeout, seconds"} {
			if box, ok := tt.AccessNamed(name); !ok || box.Placeholder != want[i] {
				t.Errorf("%s, %s: placeholder %q (%v)", env, name, box.Placeholder, ok)
			}
		}
	}
}

// A box that holds no number is refused under itself, and Save refuses
// it there, saving nothing.
func TestOptionsRefuseNonNumber(t *testing.T) {
	t.Parallel()
	a, tt, f := openOptions(t, db.Development, false)
	f.cfg.Name = "c"
	for _, c := range []struct {
		set   func()
		field formField
		why   string
	}{
		{func() { f.keepAliveText = "abc" }, fieldKeepAlive, "The keep-alive must be a number of seconds from 0 to 86400"},
		{func() { f.timeoutText = "-1" }, fieldTimeout, "The statement timeout must be a number of seconds from 0 to 86400"},
		{func() { f.idleText = "2000" }, fieldIdleTx, "The idle transaction limit must be a number of minutes from 0 to 1440, or never"},
		{func() { f.idleConnText = "soon" }, fieldIdleConn, "The idle connection limit must be a number of minutes from 0 to 1440, or never"},
	} {
		f.keepAliveText, f.timeoutText, f.idleText, f.idleConnText = "", "", "", ""
		c.set()
		f.sync()
		tt.Frame()
		if !tt.HasText(c.why) {
			t.Errorf("no reason %q: %q", c.why, tt.Texts())
		}
		f.saveConnForm(a, false)
		tt.Frame()
		if f.errField != c.field || len(a.conns) != 0 || strings.Count(strings.Join(tt.Texts(), "\n"), c.why) != 1 {
			t.Errorf("%s: refused %q about %d, %d saved", c.why, f.err, f.errField, len(a.conns))
		}
	}
}

// The Options section as the mock A1 draws it.
func TestOptionsLooks(t *testing.T) {
	t.Parallel()
	_, tt, _ := openOptions(t, db.Production, true)
	testutil.Snapshot(t, tt, "options-a1-production")
	if err := tt.Click("Disconnect when idle for: the default or never"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	testutil.Snapshot(t, tt, "options-a1-menu")
	_, tt, f := openOptions(t, db.Production, true)
	f.idleConnText, f.keepAliveText, f.timeoutText = "never", "60", "120"
	f.sync()
	tt.Frame()
	if !tt.HasText("3 changed") {
		t.Fatalf("heading: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "options-a1-set")
	_, tt, _ = openOptions(t, db.Development, false)
	testutil.Snapshot(t, tt, "options-a1-light-development")
}

// Auto-connect is off for a new connection, and the form keeps it once
// ticked.
func TestConnFormAutoConnect(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	file := writeSQL(t, "x.sqlite", "")
	a.openConnForm(nil)
	tt := testutil.NewTester(t, a.viewMain, 1000, 1400)
	tt.Frame()
	f := a.dialogSlots.connForm.Peek()
	if f.cfg.AutoConnect {
		t.Fatal("a new connection auto-connects")
	}
	f.cfg.Name, f.cfg.Engine, f.cfg.Database = "lite", db.SQLite, file
	f.sync()
	tt.Frame()
	clickOptions(t, tt)
	if err := tt.Click("Connect as DGopher starts"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	f.saveConnForm(a, false)
	tt.Frame()
	if len(a.conns) != 1 || !a.conns[0].Config.AutoConnect {
		t.Fatalf("saved %+v", a.conns)
	}
}

// Each commit mode loads into the form and saves back as itself; an
// unknown one loads as the default.
func TestCommitModeRoundTrip(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	for _, c := range []struct{ in, out db.CommitMode }{
		{db.CommitDefault, db.CommitDefault},
		{db.CommitAuto, db.CommitAuto},
		{db.CommitManual, db.CommitManual},
		{"sometimes", db.CommitDefault},
	} {
		cn := &connection.Conn{Config: db.Config{ID: "c", Name: "c", Engine: db.SQLite, Database: ":memory:", Env: db.Development, Commit: c.in}, Project: a.projects[0]}
		a.openConnForm(cn)
		if got := a.dialogSlots.connForm.Peek().config().Commit; got != c.out {
			t.Errorf("commit %q saved as %q, want %q", c.in, got, c.out)
		}
	}
}

// A color is chosen from the swatches, and the environment's swatch
// takes it back.
func TestConnFormColor(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	a.openConnForm(nil)
	tt := testutil.NewTester(t, a.viewMain, 1000, 900)
	tt.Frame()
	if err := tt.Click("Violet"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := a.dialogSlots.connForm.Peek().config().Color; got != "#7c3aed" {
		t.Fatalf("color %q", got)
	}
	if err := tt.Click("The environment's (Development)"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := a.dialogSlots.connForm.Peek().config().Color; got != "" {
		t.Fatalf("color %q after choosing the environment's", got)
	}
}

// A color mistyped in a shared project file is drawn as the environment's
// rather than stopping the app.
func TestMalformedColor(t *testing.T) {
	t.Parallel()
	cfg := db.Config{Env: db.Production, Color: "red"}
	if got, want := widgets.EnvColor(&cfg), widgets.EnvironmentColor(db.Production); got != want {
		t.Fatalf("color %v, want the environment's %v", got, want)
	}
	a := newTestApp(t)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm.Peek()
	f.cfg.Name, f.cfg.Color = "pg", "red"
	f.saveConnForm(a, false)
	if !strings.Contains(f.err, "#rrggbb") || len(a.conns) != 0 {
		t.Fatalf("saved a malformed color: %q, %d connections", f.err, len(a.conns))
	}
}

// The form keeps what the chosen topology uses, and the sentinels'
// password goes to the keychain, never to dgopher.json.
func TestConnFormSentinel(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	a.openConnForm(nil)
	tt := testutil.NewTester(t, a.viewMain, 1000, 1000)
	f := a.dialogSlots.connForm.Peek()
	f.syncEngineChoice(db.Redis)
	f.redisMode = slices.Index(redisModes, db.RedisSentinel)
	f.sync()
	tt.Frame()
	if !tt.HasText("A sentinel") || !tt.HasText("Master name") || !tt.HasText("Sentinel password") {
		t.Fatalf("sentinel form: %q", tt.Texts())
	}
	f.cfg.Name, f.cfg.Host, f.cfg.Redis.Nodes, f.cfg.Redis.Master = "cache", "10.0.0.1", " 10.0.0.2:26379 ", "mymaster"
	f.envChosen = true
	f.cfg.Redis.SentinelPassword = "sentinel-secret"
	if got := f.config(); got.Port != 0 || got.Redis.Nodes != "10.0.0.2:26379" {
		t.Fatalf("config %+v", got)
	}
	f.saveConnForm(a, false)
	if len(a.conns) != 1 || a.conns[0].Config.Redis.SentinelPassword != "" {
		t.Fatalf("saved %+v", a.conns)
	}
	data, _ := os.ReadFile(filepath.Join(a.projects[0].Dir, project.File))
	if strings.Contains(string(data), "sentinel-secret") || !strings.Contains(string(data), `"master": "mymaster"`) {
		t.Fatalf("dgopher.json: %s", data)
	}
	cfg := a.conns[0].Config
	a.loadSecrets(&cfg)
	if cfg.Redis.SentinelPassword != "sentinel-secret" {
		t.Fatal("the sentinels' password is not in the keychain")
	}

	// Back to one server: what only a topology used goes.
	a.openConnForm(a.conns[0])
	f = a.dialogSlots.connForm.Peek()
	f.redisMode = 0
	if got := f.config(); got.Redis != (db.RedisConfig{}) {
		t.Fatalf("one server keeps %+v", got.Redis)
	}
}

// A connection to another machine is not saved as development unless the
// user chose it: the default asks nothing before a write. An edit that
// points it elsewhere asks again; a local one never asks.
func TestConnectionEnvironmentChosen(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm.Peek()
	f.cfg.Name, f.cfg.Host = "orders", "orders.example.com"
	f.saveConnForm(a, false)
	if len(a.conns) != 0 || !f.envAsked || !strings.Contains(f.err, "orders.example.com") {
		t.Fatalf("saved without an environment: conns %d, err %q", len(a.conns), f.err)
	}
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	tt.Frame()
	if err := tt.Click("Development"); err != nil { // the one shown, picked
		t.Fatal(err)
	}
	tt.Frame()
	f.saveConnForm(a, false)
	if len(a.conns) != 1 {
		t.Fatalf("not saved once chosen: %q", f.err)
	}

	// Editing what does not move it asks nothing; moving it asks again.
	a.openConnForm(a.conns[0])
	f = a.dialogSlots.connForm.Peek()
	f.cfg.Name = "orders 2"
	f.saveConnForm(a, false)
	if f.err != "" || a.conns[0].Config.Name != "orders 2" {
		t.Fatalf("a rename asked: %q", f.err)
	}
	a.openConnForm(a.conns[0])
	f = a.dialogSlots.connForm.Peek()
	f.cfg.Host = "orders-prod.example.com"
	f.saveConnForm(a, false)
	if a.conns[0].Config.Host != "orders.example.com" || !f.envAsked {
		t.Fatalf("moved without asking: %q", a.conns[0].Config.Host)
	}

	a.openConnForm(nil)
	f = a.dialogSlots.connForm.Peek()
	f.cfg.Name, f.cfg.Host = "local", "127.0.0.1"
	f.saveConnForm(a, false)
	if f.err != "" || len(a.conns) != 2 {
		t.Fatalf("a local connection asked: %q", f.err)
	}
}

// Cancel with shows for the PostgreSQL family only; choosing
// pg_cancel_backend counts as a change and is what the connection keeps.
func TestOptionsCancelWith(t *testing.T) {
	t.Parallel()
	_, tt, f := openOptions(t, db.Development, false)
	if !tt.HasText("Cancel with") {
		t.Fatalf("no Cancel with row for PostgreSQL: %q", tt.Texts())
	}
	if err := tt.Click("pg_cancel_backend"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if f.cfg.CancelWith != db.CancelByStatement || f.optionsChanged() != 1 {
		t.Fatalf("CancelWith %q, %d changed", f.cfg.CancelWith, f.optionsChanged())
	}
	testutil.Snapshot(t, tt, "options-cancel-with")
	if cfg := f.config(); cfg.CancelWith != db.CancelByStatement {
		t.Fatalf("the connection keeps %q", cfg.CancelWith)
	}
	f.engine = db.MySQL.Label()
	f.sync()
	tt.Frame()
	if tt.HasText("Cancel with") {
		t.Fatal("Cancel with shown for MySQL")
	}
	if cfg := f.config(); cfg.CancelWith != db.CancelByRequest {
		t.Fatalf("MySQL keeps %q", cfg.CancelWith)
	}
}
