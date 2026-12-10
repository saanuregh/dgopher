package app

import (
	"cmp"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/store"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/trust"

	"github.com/egoist/mygo/ui"
)

// sshKeychainApp keeps a connection signing in to its SSH server with a
// key file, its passphrase and a password, all in the keychain.
func sshKeychainApp(t *testing.T) (*App, *lockedSecrets, db.Config) {
	t.Helper()
	sec := &lockedSecrets{Secrets: storetest.MemorySecrets()}
	st, err := store.Open(t.TempDir(), sec)
	if err != nil {
		t.Fatal(err)
	}
	a := startApp(t, st)
	dir := filepath.Join(t.TempDir(), "proj")
	os.MkdirAll(dir, 0o755)
	if _, err := a.addProject(dir); err != nil {
		t.Fatal(err)
	}
	cfg := db.Config{ID: "c", Name: "c", Engine: db.Postgres, Host: "db", Port: 5432, Env: db.Development, TLS: db.TLSPrefer,
		SSH: db.SSHConfig{Enabled: true, Host: "bastion", Port: 22, User: "deploy", KeyPath: "~/.ssh/id", KeyPassphrase: "pp", Password: "sp"}}
	cn := addConn(a, cfg)
	a.saveSecrets(&cn.Config, true, nil)
	cn.Config = withoutSecrets(cn.Config)
	a.saveProject(cn.Project)
	return a, sec, cn.Config
}

// A way to sign in turned off on Save ends with its secret gone from the
// keychain, even one the keychain could not read as the sheet opened;
// the sheet opened again has it off.
func TestUntickedSSHWayDeletesUnreadSecret(t *testing.T) {
	a, sec, saved := sshKeychainApp(t)
	cn := a.conns[0]
	sec.lock(errors.New("the keychain is locked"))
	a.openConnForm(cn)
	sec.lock(nil)
	f := a.dialogSlots.connForm
	if !f.sshPassword || f.unread["ssh-password"] == nil {
		t.Fatalf("password chip %v, unread %v", f.sshPassword, f.unread)
	}
	f.sshPassword = false
	a.saveConnForm(f, false)
	if f.err != "" {
		t.Fatal(f.err)
	}
	if pw, _ := sec.stored(trust.KeychainKey(&saved, "ssh-password")); pw != "" {
		t.Fatalf("the unticked password is still kept: %q", pw)
	}
	a.openConnForm(cn)
	if a.dialogSlots.connForm.sshPassword {
		t.Fatal("opened again, the password is ticked")
	}
}

// Turning off Key file, which changes the SSH secrets' keychain keys,
// leaves nothing under the old keys: the passphrase goes, and the
// password moves to its new key.
func TestUntickedKeyFileDeletesOldSecrets(t *testing.T) {
	a, sec, saved := sshKeychainApp(t)
	cn := a.conns[0]
	a.openConnForm(cn)
	f := a.dialogSlots.connForm
	f.sshKey = false
	a.saveConnForm(f, false)
	if f.err != "" {
		t.Fatal(f.err)
	}
	for _, what := range []string{"ssh-passphrase", "ssh-password"} {
		if v, _ := sec.stored(trust.KeychainKey(&saved, what)); v != "" {
			t.Errorf("%s still under the old key: %q", what, v)
		}
	}
	if v, _ := sec.stored(trust.KeychainKey(&cn.Config, "ssh-password")); v != "sp" {
		t.Errorf("the password under its new key: %q", v)
	}
	if v, _ := sec.stored(trust.KeychainKey(&cn.Config, "ssh-passphrase")); v != "" {
		t.Errorf("a passphrase under the new key: %q", v)
	}
}

// With its secret from a command, a refused SSH sign-in points at the
// command, the field there is.
func TestSSHCommandRefusalPointsAtCommand(t *testing.T) {
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Name, f.envChosen = "c", true
	f.cfg.SSH = db.SSHConfig{Enabled: true, Host: "bastion", User: "deploy", PasswordCommand: "op read x"}
	f.sshSource = sshSources[1]
	f.initSSHChips()
	tt.Frame()
	failTest(f, errors.New("ssh: unable to authenticate"))
	tt.Frame()
	if err := tt.Click("Show Field"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if f.errField != fieldSSHSecret || !tt.Focused("SSH command") {
		t.Fatalf("pointed at %d: %q", f.errField, tt.Texts())
	}
}

// The SSH secrets' note names only the accounts Save will keep: not one
// under a way turned off.
func TestSSHNoteListsOnlySavedSecrets(t *testing.T) {
	a := newTestApp(t)
	_, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Name = "c"
	f.cfg.SSH = db.SSHConfig{Enabled: true, Host: "bastion", User: "deploy", KeyPath: "~/.ssh/id", KeyPassphrase: "pp", Password: "sp"}
	f.initSSHChips()
	f.sshPassword = false
	note := a.sshSecretNote(f)
	if strings.Contains(note, "ssh-password") || !strings.Contains(note, "ssh-passphrase") {
		t.Fatalf("note %q", note)
	}
}

// In the sheet's test agreement too, a hop listing its facts does not
// say its own line beside them.
func TestSheetAgreementHopHasNoDuplicateLine(t *testing.T) {
	a := newTestApp(t)
	cfg := billing
	cfg.SSH.Host, cfg.SSH.Port = "127.0.0.1", 1
	cn := addConn(a, cfg)
	cn.Config.SSH.Host = "bastion-2.example.com"
	tt, f := openSheet(t, a, 1200, 840, cn)
	if err := tt.Click("Test Connection"); err != nil {
		t.Fatal(err)
	}
	settleSurface(tt)
	q := f.question
	if q == nil || q.step != stepAgree {
		t.Fatalf("not asked: %q", tt.Texts())
	}
	route := shownRoute(f, ptr(f.config()))
	rows, _ := agreementRows(route, q)
	checked := 0
	for i, h := range route {
		if len(rows[i]) == 0 {
			continue
		}
		checked++
		for _, s := range tt.Texts() {
			if s == h.detail {
				t.Errorf("%s says %q beside its facts", h.title, h.detail)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no hop lists facts")
	}
}

// Without a keychain, each kept secret's field says so: the SSH
// passphrase and password, the proxy's and the sentinels'.
func TestNoKeychainLineUnderEachSecret(t *testing.T) {
	a := newTestAppOn(t, noKeychain{storetest.MemorySecrets()})
	tt, f := openSheet(t, a, 1200, 1400, nil)
	f.cfg.SSH = db.SSHConfig{Enabled: true, Host: "bastion", User: "deploy"}
	f.sshKey, f.sshPassword = true, true
	f.proxy, f.cfg.Proxy.Host = 1, "proxy"
	tt.Frame()
	if n := strings.Count(strings.Join(tt.Texts(), "\n"), "No system keychain here to keep it"); n != 3 {
		t.Errorf("%d lines for the SSH passphrase, password and the proxy: %q", n, tt.Texts())
	}
	a.chooseEngine(f, "Redis")
	f.redisMode = 2
	tt.Frame()
	if !tt.HasText("No system keychain here to keep it") || !tt.HasText("Sentinel password") {
		t.Errorf("sentinels: %q", tt.Texts())
	}
}

// A MongoDB connection's mechanism and read preference load and save as
// they are; a value the file holds that is none of the choices, even
// "Default", stays as written, for Save to refuse.
func TestMongoChoicesRoundTrip(t *testing.T) {
	for _, c := range []struct{ auth, read string }{{"SCRAM-SHA-256", "secondaryPreferred"}, {"Default", "Default"}, {"", ""}} {
		a := newTestApp(t)
		cn := addConn(a, db.Config{ID: "m", Name: "m", Engine: db.MongoDB, Host: "h", Env: db.Development,
			Mongo: db.MongoConfig{AuthMechanism: c.auth, ReadPreference: c.read}})
		a.openConnForm(cn)
		got := a.dialogSlots.connForm.config().Mongo
		if got.AuthMechanism != c.auth || got.ReadPreference != c.read {
			t.Errorf("%+v saved as %q, %q", c, got.AuthMechanism, got.ReadPreference)
		}
	}
	bad := db.Config{ID: "m", Name: "m", Engine: db.MongoDB, Host: "h", Mongo: db.MongoConfig{AuthMechanism: "Default"}}
	if bad.Validate() == nil {
		t.Fatal("Default is taken as a mechanism")
	}
}

// Safety is three rows, as Network's: the environment, then Read-only
// and No rows to the AI chat as switches. What each does is in its
// tooltip, not on the page.
func TestSafetyRows(t *testing.T) {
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
		tt.ClickAt(sw.Bounds.X+sw.Bounds.W/2, sw.Bounds.Y+sw.Bounds.H/2)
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
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Host = "db.example.com"
	tt.Frame()
	ask, ok := tt.Find("choose one")
	choice, _ := tt.AccessByRole(ui.RoleRadioGroup, "Environment")
	if !ok || abs(ask.Y+ask.H/2-(choice.Bounds.Y+choice.Bounds.H/2)) > 2 || ask.X+ask.W > choice.Bounds.X {
		t.Fatalf("choose one at %v, the choice at %v", ask, choice.Bounds)
	}
	a.chooseEngine(f, "MongoDB")
	f.cfg.Host, f.mongo.hosts = "mongo-1.example.com", "mongo-2.example.com"
	tt.Frame()
	if track, _ := tt.AccessByRole(ui.RoleRadioGroup, "Environment"); !strings.Contains(track.Description, "statements run on these servers.") {
		t.Errorf("a replica set's: %q", track.Description)
	}
	a.saveConnForm(f, false)
	tt.Frame()
	if f.errField != fieldEnvironment || !f.errShown || !tt.Focused("Development") && !tt.Focused("Environment") {
		t.Fatalf("refused %q about %d shown %v", f.err, f.errField, f.errShown)
	}
}

// The TLS row is one line in every mode at every width: the state, the
// certificate's icon and the choice side by side.
func TestTLSRowOneLine(t *testing.T) {
	for _, size := range [][2]int{{1200, 840}, {900, 700}, {700, 700}} {
		for _, mode := range []db.TLSMode{db.TLSPrefer, db.TLSRequire, db.TLSVerifyFull} {
			a := newTestApp(t)
			tt, f := openSheet(t, a, size[0], size[1], nil)
			f.tls, f.focus = tlsLabels[mode], fieldTLS
			tt.Frame()
			tt.Advance(time.Second)
			state, _ := tt.Find(tlsState(mode))
			icon, ok := tt.AccessByRole(ui.RoleButton, "Add a client certificate")
			choice, _ := tt.AccessByRole(ui.RoleRadioGroup, "TLS")
			mid := func(r ui.Rect) float32 { return r.Y + r.H/2 }
			if !ok || abs(mid(state)-mid(icon.Bounds)) > 2 || abs(mid(icon.Bounds)-mid(choice.Bounds)) > 2 ||
				state.X+state.W > icon.Bounds.X || icon.Bounds.X+icon.Bounds.W > choice.Bounds.X {
				t.Errorf("%v %s: state %v, icon %v (%v), choice %v", size, mode, state, icon.Bounds, ok, choice.Bounds)
			}
		}
	}
}

// The Safety rows and the TLS row in each state the feedback mocks draw.
func TestFeedbackLooks(t *testing.T) {
	for _, c := range []struct {
		name string
		w, h int
		dark bool
		set  func(f *connForm)
	}{
		{name: "fb-safety-dev", set: func(f *connForm) { f.envChosen, f.focus = true, fieldEnvironment }},
		{name: "fb-safety-production", set: func(f *connForm) { f.env, f.envChosen, f.focus = 2, true, fieldEnvironment }},
		{name: "fb-safety-unchosen", set: func(f *connForm) { f.cfg.Host, f.focus = "db.example.com", fieldEnvironment }},
		{name: "fb-safety-middle", w: 900, h: 700, set: func(f *connForm) { f.cfg.Host, f.focus = "db.example.com", fieldEnvironment }},
		{name: "fb-safety-narrow", w: 700, h: 700, set: func(f *connForm) { f.cfg.Host, f.focus = "db.example.com", fieldEnvironment }},
		{name: "fb-safety-dark", dark: true, set: func(f *connForm) { f.env, f.envChosen, f.cfg.ReadOnly, f.focus = 2, true, true, fieldEnvironment }},
		{name: "fb-tls-prefer", dark: true, set: func(f *connForm) { f.focus = fieldTLS }},
		{name: "fb-tls-verify-cert", dark: true, set: func(f *connForm) {
			f.tls, f.cfg.CertFile, f.cfg.KeyFile, f.focus = tlsLabels[db.TLSVerifyFull], "~/certs/app.pem", "~/certs/app.key", fieldTLS
		}},
		{name: "fb-tls-narrow", w: 700, h: 700, set: func(f *connForm) { f.focus = fieldTLS }},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := newTestApp(t)
			tt := themedTester(a, cmp.Or(c.w, 1200), cmp.Or(c.h, 840), c.dark)
			a.openConnForm(nil)
			c.set(a.dialogSlots.connForm)
			tt.Frame()
			tt.Advance(time.Second)
			tt.Move(4, 4) // no tooltip in the picture
			tt.Frame()
			testutil.Snapshot(t, tt, c.name)
		})
	}
}
