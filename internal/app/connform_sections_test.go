package app

import (
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// The Options section's boxes and units stand in two columns: every box
// ends where the others do, clear of its unit, which starts where the
// others do.
func TestConnFormOptionColumnsLineUp(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	a.openConnForm(nil)
	tt := testutil.NewTester(t, a.viewMain, 1000, 1400)
	tt.Frame()
	clickOptions(t, tt)
	testutil.Snapshot(t, tt, "connection-form-numbers")
	var boxes []ui.Rect
	for _, name := range []string{"Roll back when idle for, minutes", "Disconnect when idle for, minutes", "Keep-alive, seconds", "Statement timeout, seconds"} {
		box, ok := tt.AccessNamed(name)
		if !ok {
			t.Fatalf("no box %q: %q", name, tt.Texts())
		}
		boxes = append(boxes, box.Bounds)
	}
	for _, b := range boxes[1:] {
		if abs(b.X+b.W-(boxes[0].X+boxes[0].W)) > 0.5 || abs(b.W-boxes[0].W) > 0.5 {
			t.Fatalf("the boxes do not line up: %v", boxes)
		}
	}
	unit, _ := tt.Find("min")
	sec, _ := tt.Find("sec")
	if unit.X != sec.X || unit.X < boxes[0].X+boxes[0].W {
		t.Fatalf("units at %v and %v, boxes end at %.0f", unit, sec, boxes[0].X+boxes[0].W)
	}
}

// The form is one scroll of sections, what most connections need first: a
// file has no Network section, and a network choice turned on opens its
// fields in place, where they show.
func TestConnFormSections(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	a.openConnForm(nil)
	tt := testutil.NewTester(t, a.viewMain, 1000, 900)
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-form-general")
	f := a.dialogSlots.connForm.Peek()
	for _, l := range []string{"Server", "Sign in", "Safety", "Shown as", "Network", "Options", "Host"} {
		if !tt.HasText(l) {
			t.Fatalf("server form has no %q: %q", l, tt.Texts())
		}
	}
	if _, ok := tt.Find("SSH host"); ok {
		t.Fatal("the SSH fields show with the tunnel off")
	}
	f.cfg.SSH.Enabled, f.sshKey = true, true
	f.sync()
	tt.Frame()
	if _, ok := tt.Find("SSH host"); !ok || !tt.HasText("Choose a Private Key") {
		t.Fatalf("the SSH tunnel opened no fields: %q", tt.Texts())
	}
	f.syncEngineChoice(db.DuckDB)
	tt.Frame()
	if tt.HasText("Network") || tt.HasText("Sign in") || !tt.HasText("File") || !tt.HasText("Database file") {
		t.Fatalf("file form: %q", tt.Texts())
	}
}

// A field's description shows below its input, not over it, as a row
// that grew in the field's column drew it.
func TestFieldDescriptionBelowInput(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1200, 900)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm.Peek()
	f.cfg.SSH.Enabled, f.sshSource, f.sshPassword = true, sshSources[1], true
	f.focus = fieldSSHSecret
	f.sync()
	f.bumpFocus()
	tt.Frame()
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-form-network")
	input, ok := tt.Find("SSH command")
	if !ok {
		t.Fatalf("no SSH command field: %q", tt.Texts())
	}
	note, ok := tt.Find("Not stored. Prints the key's passphrase when a key is set, else the SSH password.")
	if !ok {
		t.Fatal("no description")
	}
	if note.Y < input.Y+input.H {
		t.Fatalf("the description at %v overlaps the input %v", note, input)
	}
}

// A section's row makes another of its kind, without its menu and without
// opening or closing the section.
func TestSectionNewButtons(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	filesOfEveryKind(t, a)
	addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	tt.Frame()
	if r, ok := tt.Find("Queries"); ok {
		tt.MoveTo(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
	}
	tt.Frame()
	testutil.Snapshot(t, tt, "section-new")
	dashboards := navNode{kind: nodeDashboards, projectDir: a.projects[0].Dir}
	if err := tt.Click("New Dashboard…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if r := a.dialogSlots.renaming.Peek(); r == nil || r.title != "New Dashboard" || a.nav.tree.open.Has(dashboards) {
		t.Fatalf("asked %+v, section open %v", r, a.nav.tree.open.Has(dashboards))
	}
	tt.Key(0, ui.KeyEscape)
	if err := tt.Click("New Data Model…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if nm := a.dialogSlots.newModel.Peek(); nm == nil || nm.project != a.projects[0] {
		t.Fatal("no data model asked for")
	}
	if !tt.HasText("New SQL Editor") || !tt.HasText("New Connection…") {
		t.Fatalf("not a button for each section: %q", tt.Texts())
	}
}

// Safety is three rows, as Network's: the environment, then Read-only
// and No rows to the AI chat as switches. What each does is in its
// tooltip, not on the page.
func TestSafetyRows(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	for _, gone := range []string{"Destructive statements", "refuse every write", "Choose one. It sets"} {
		if testutil.HasTextContaining(tt, gone) {
			t.Errorf("still says %q", gone)
		}
	}
	for env, help := range map[string]string{"Development": envHelp(db.Development), "Production": envHelp(db.Production)} {
		r, ok := tt.AccessByRole(ui.RoleRadio, env)
		if !ok || !strings.Contains(r.Description, help) {
			t.Errorf("%s: %+v", env, r)
		}
	}
	for _, name := range []string{"Read-only", "No rows to the AI chat"} {
		sw, ok := tt.AccessByRole(ui.RoleSwitch, name)
		if !ok {
			t.Fatalf("no switch %q: %q", name, tt.Texts())
		}
		tt.ClickAt(ui.Point{X: sw.Bounds.X + sw.Bounds.W/2, Y: sw.Bounds.Y + sw.Bounds.H/2})
		tt.Frame()
	}
	if cfg := f.config(); !cfg.ReadOnly || !cfg.NoRowsToChat {
		t.Fatalf("saved read-only %v, no rows %v", cfg.ReadOnly, cfg.NoRowsToChat)
	}
	env, _ := tt.Find("Environment")
	ro, _ := tt.Find("Read-only")
	tls, _ := tt.Find("TLS")
	ssh, _ := tt.Find("SSH tunnel")
	if abs((ro.Y-env.Y)-(ssh.Y-tls.Y)) > 1 {
		t.Errorf("rows %v apart, the network's %v", ro.Y-env.Y, ssh.Y-tls.Y)
	}
}

// A first connection somewhere else asks for its environment in the row:
// "choose one" beside the choice, none chosen; Save still refuses there.
func TestSafetyUnchosenAsksInRow(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Host = "db.example.com"
	f.sync()
	tt.Frame()
	ask, ok := tt.Find("choose one")
	choice, _ := tt.AccessByRole(ui.RoleRadioGroup, "Environment")
	if !ok || abs(ask.Y+ask.H/2-(choice.Bounds.Y+choice.Bounds.H/2)) > 2 || ask.X+ask.W > choice.Bounds.X {
		t.Fatalf("choose one at %v, the choice at %v", ask, choice.Bounds)
	}
	f.chooseEngine("MongoDB")
	f.cfg.Host, f.mongo.hosts = "mongo-1.example.com", "mongo-2.example.com"
	f.sync()
	tt.Frame()
	if track, _ := tt.AccessByRole(ui.RoleRadioGroup, "Environment"); !strings.Contains(track.Description, "statements run on these servers.") {
		t.Errorf("a replica set's: %q", track.Description)
	}
	f.saveConnForm(a, false)
	tt.Frame()
	if f.errField != fieldEnvironment || !f.errShown || !tt.Focused("Development") && !tt.Focused("Environment") {
		t.Fatalf("refused %q about %d shown %v", f.err, f.errField, f.errShown)
	}
}
