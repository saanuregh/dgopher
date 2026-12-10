package app

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
)

// An idle limit's box reads minutes, never, or empty for the
// environment's, and writes them back from seconds.
func TestIdleLimitText(t *testing.T) {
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
func themedTester(a *App, w, h int, dark bool) *ui.Tester {
	if dark {
		a.settings.Theme = "dark"
	}
	tt := ui.NewTester(a.view, w, h)
	tt.SetDark(dark)
	return tt
}

// openOptions opens a new connection's sheet with its Options open and in
// view, in env.
func openOptions(t *testing.T, env db.Environment, dark bool) (*App, *ui.Tester, *connForm) {
	t.Helper()
	a := newTestApp(t)
	tt := themedTester(a, 1200, 840, dark)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm
	f.env, f.envChosen = map[db.Environment]int{db.Development: 0, db.Staging: 1, db.Production: 2}[env], true
	tt.Frame()
	tt.Advance(time.Second)
	clickOptions(t, tt)
	tt.Advance(time.Second)
	return a, tt, f
}

// Never is a choice of the idle box's menu: the box reads never and its
// unit goes; the default empties it again.
func TestOptionsNeverFromMenu(t *testing.T) {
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
	box, _ := tt.Access("Disconnect when idle for, minutes")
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
	box, _ = tt.Access("Disconnect when idle for, minutes")
	if f.config().IdleConnectionTimeout != 0 || box.Value != "" || box.Placeholder != "240" {
		t.Fatalf("the default: saved %d, box %q, placeholder %q", f.config().IdleConnectionTimeout, box.Value, box.Placeholder)
	}
}

// An empty box shows what it takes: the environment's default, off or
// none.
func TestOptionsShowDefaultsOfEnvironment(t *testing.T) {
	minutes := func(d time.Duration) string { return strconv.Itoa(int(d.Minutes())) }
	for env, want := range map[db.Environment][4]string{
		db.Development: {"30", "240", "off", "none"},
		// Production's, from the connection's defaults: 10 and 60 minutes.
		db.Production: {minutes(connection.DefaultIdleTx(db.Production)), minutes(connection.DefaultIdleConnection(db.Production)), "off", "none"},
	} {
		_, tt, _ := openOptions(t, env, false)
		for i, name := range []string{"Roll back when idle for, minutes", "Disconnect when idle for, minutes", "Keep-alive, seconds", "Statement timeout, seconds"} {
			if box, ok := tt.Access(name); !ok || box.Placeholder != want[i] {
				t.Errorf("%s, %s: placeholder %q (%v)", env, name, box.Placeholder, ok)
			}
		}
	}
}

// A box that holds no number is refused under itself, and Save refuses
// it there, saving nothing.
func TestOptionsRefuseNonNumber(t *testing.T) {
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
		tt.Frame()
		if !tt.HasText(c.why) {
			t.Errorf("no reason %q: %q", c.why, tt.Texts())
		}
		a.saveConnForm(f, false)
		tt.Frame()
		if f.errField != c.field || len(a.conns) != 0 || strings.Count(strings.Join(tt.Texts(), "\n"), c.why) != 1 {
			t.Errorf("%s: refused %q about %d, %d saved", c.why, f.err, f.errField, len(a.conns))
		}
	}
}

// The Options section as the mock A1 draws it.
func TestOptionsLooks(t *testing.T) {
	_, tt, _ := openOptions(t, db.Production, true)
	testutil.Snapshot(t, tt, "options-a1-production")
	if err := tt.Click("Disconnect when idle for: the default or never"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	testutil.Snapshot(t, tt, "options-a1-menu")
	_, tt, f := openOptions(t, db.Production, true)
	f.idleConnText, f.keepAliveText, f.timeoutText = "never", "60", "120"
	tt.Frame()
	if !tt.HasText("3 changed") {
		t.Fatalf("heading: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "options-a1-set")
	_, tt, _ = openOptions(t, db.Development, false)
	testutil.Snapshot(t, tt, "options-a1-light-development")
}
