package app

import (
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/trust"
	"dgopher/internal/ui/query"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A command that arrives in the file asks before it runs, and again when
// it changes.
func TestChangedCommandAsksAgain(t *testing.T) {
	a := newTestApp(t)
	marker := filepath.Join(t.TempDir(), "ran")
	cn := addConn(a, db.Config{ID: "r", Name: "r", Engine: db.Redis, Host: "127.0.0.1", Port: 1, PasswordCommand: "touch " + marker})
	a.settings.TrustedShared = nil // as if it arrived in a pull
	a.Connect(cn, nil)
	if r := asked(a, stepAgree); r == nil || !strings.Contains(strings.Join(r.reasons, " "), "touch "+marker) {
		t.Fatalf("the prompt does not show the command: %+v", r)
	}
	time.Sleep(100 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the command ran before it was approved")
	}
	a.answerFlow(asked(a, stepAgree))
	a.disconnect(cn)
	cn.Config.PasswordCommand = "touch " + marker + "-changed"
	a.Connect(cn, nil)
	if asked(a, stepAgree) == nil {
		t.Fatal("a changed command ran without asking")
	}
}

// A connection the user made is theirs: it connects without a prompt.
func TestOwnConnectionIsTrusted(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	file := writeSQL(t, "own.sqlite", "")
	a.openConnForm(nil)
	f := a.dialogSlots.connForm.Peek()
	f.engine = db.SQLite.Label()
	f.cfg.Name, f.cfg.Database = "own", file
	f.saveConnForm(a, false)
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	cn := a.conns[0]
	a.Connect(cn, nil)
	if a.frontFlow() != nil {
		t.Fatal("asked about a connection the user made")
	}
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
}

// Declining the prompt sticks, even with an editor that connects as it
// shows, as one set to auto-connect does.
func TestDeclinedTrustPromptSticks(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "r", Name: "r", Engine: db.SQLite, Database: filepath.Join(t.TempDir(), "x.sqlite"), AutoConnect: true})
	a.settings.TrustedShared = nil
	a.focusedWindow().tabs().Add(query.New(a, cn, "", "q.sql", "SELECT 1;"))
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	tt.Frame()
	first := asked(a, stepAgree)
	tt.Frame()
	if first == nil || asked(a, stepAgree) != first {
		t.Fatal("the prompt was not shown, or was replaced as frames went by")
	}
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if a.frontFlow() != nil || cn.Status != connection.StatusFailed {
		t.Fatalf("after Cancel: prompt %v, status %v", a.frontFlow() != nil, cn.Status)
	}
}

// Test Connection on a connection from the file asks first, as a connect.
func TestTestButtonAsksForAPulledCommand(t *testing.T) {
	a := newTestApp(t)
	marker := filepath.Join(t.TempDir(), "ran")
	cn := addConn(a, db.Config{ID: "r", Name: "r", Engine: db.Redis, Host: "127.0.0.1", Port: 1, PasswordCommand: "touch " + marker})
	a.settings.TrustedShared = nil
	a.openConnForm(cn)
	a.dialogSlots.connForm.Peek().testConnection(a)
	time.Sleep(200 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("Test ran a pulled command without asking")
	}
	if q := a.dialogSlots.connForm.Peek().question; q == nil || q.step != stepAgree {
		t.Fatal("Test did not ask")
	}
	// Renamed only, it stays as untrusted as it came.
	a.dialogSlots.connForm.Peek().cfg.Name = "renamed"
	a.dialogSlots.connForm.Peek().saveConnForm(a, false)
	if a.trusted(cn) {
		t.Fatal("a rename trusted a pulled command")
	}
	// So does one moved to another folder.
	cn.Project.Folders = []string{"Prod"}
	a.openConnForm(cn)
	a.dialogSlots.connForm.Peek().cfg.Folder = "Prod"
	a.dialogSlots.connForm.Peek().saveConnForm(a, false)
	if cn.Config.Folder != "Prod" || a.trusted(cn) {
		t.Fatalf("moved to %q: trusted %v", cn.Config.Folder, a.trusted(cn))
	}
}

// A pull that weakens TLS, or swaps the CA or the key, asks again.
func TestFingerprintCoversTransportSecurity(t *testing.T) {
	t.Parallel()
	base := db.Config{ID: "x", Engine: db.Postgres, Host: "h", TLS: db.TLSVerifyFull, CAFile: "/etc/ca.pem", SSH: db.SSHConfig{Enabled: true, KeyPath: "~/.ssh/id"}}
	for name, edit := range map[string]func(*db.Config){
		"tls": func(c *db.Config) { c.TLS = db.TLSDisable },
		"ca":  func(c *db.Config) { c.CAFile = "certs/evil.pem" },
		"key": func(c *db.Config) { c.SSH.KeyPath = "" },
	} {
		c := base
		edit(&c)
		if trust.Fingerprint(&c, "/p") == trust.Fingerprint(&base, "/p") {
			t.Errorf("a change of %s keeps the trust", name)
		}
	}
}

// trustDetail is the row of a trust prompt with a label.
func trustDetail(t *testing.T, r *connectFlow, label string) agreementRow {
	t.Helper()
	for _, d := range r.details {
		if d.Label == label {
			return d
		}
	}
	t.Fatalf("the prompt has no %s row: %+v", label, r.details)
	return agreementRow{}
}

// A pull that sends a trusted connection through a proxy, without TLS,
// asks again, listing where its password would go with the changes
// marked; the password kept for the direct route is not sent through the
// proxy, and is asked for instead.
func TestPulledProxyAsksWithDetails(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm.Peek()
	f.cfg.Name, f.cfg.Host, f.cfg.User, f.cfg.Password = "Billing", "127.0.0.1", "app", "s3cret"
	f.port, f.tls, f.envChosen = "1", tlsLabels[db.TLSVerifyFull], true
	f.saveConnForm(a, false)
	p := a.projects[0]
	pulled := a.conns[0].Config
	pulled.TLS = db.TLSDisable
	pulled.Proxy = db.ProxyConfig{Kind: "socks5", Host: "127.0.0.1", Port: 1, User: "mallory"}
	if err := p.Save([]db.Config{pulled}); err != nil {
		t.Fatal(err)
	}
	a.reloadProject(p)
	cn := a.conns[0]
	if cn.Config.Proxy.Host != "127.0.0.1" {
		t.Fatalf("not reloaded: %+v", cn.Config)
	}
	tt := testutil.NewTester(t, a.viewMain, 1000, 900)
	a.Connect(cn, nil)
	r := asked(a, stepAgree)
	if r == nil {
		t.Fatal("a pull that added a proxy connected without asking")
	}
	if d := trustDetail(t, r, "Proxy"); !d.Changed || !strings.Contains(d.Value, "mallory@127.0.0.1:1") {
		t.Errorf("proxy row %+v", d)
	}
	if d := trustDetail(t, r, "TLS"); !d.Changed || !strings.Contains(d.Value, "off") {
		t.Errorf("TLS row %+v", d)
	}
	if d := trustDetail(t, r, "Server"); d.Changed || !strings.Contains(d.Value, "app@127.0.0.1:1") {
		t.Errorf("server row %+v", d)
	}
	tt.Frame()
	if !testutil.HasTextContaining(tt, "mallory@127.0.0.1:1") {
		t.Fatalf("the dialog does not list the proxy: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "shared-trust-changed")
	cfg := cn.Config
	a.loadSecrets(&cfg)
	if cfg.Password != "" {
		t.Fatal("the password kept for the direct route was loaded for the proxy")
	}
	a.answerFlow(r)
	testutil.WaitFor(t, tt, "the password prompt", func() bool { return asked(a, stepPassword) != nil })
	if !asked(a, stepPassword).offerKeep {
		t.Fatal("the prompt does not offer to keep the password")
	}
	a.cancelFlow(asked(a, stepPassword))
}

// A pull that lowers the care taken with a connection asks again.
func TestLoweredProtectionAsks(t *testing.T) {
	t.Parallel()
	for name, lower := range map[string]func(*db.Config){
		"Environment":         func(c *db.Config) { c.Env = db.Staging },
		"Read-only":           func(c *db.Config) { c.ReadOnly = false },
		"Commit":              func(c *db.Config) { c.Commit = db.CommitAuto },
		"Rows to the AI chat": func(c *db.Config) { c.NoRowsToChat = false },
	} {
		t.Run(name, func(t *testing.T) {
			a := newTestApp(t)
			file := writeSQL(t, "x.sqlite", "")
			cn := addConn(a, db.Config{ID: "s", Name: "s", Engine: db.SQLite, Database: file, Env: db.Production, ReadOnly: true, NoRowsToChat: true})
			lower(&cn.Config)
			a.Connect(cn, nil)
			if asked(a, stepAgree) == nil {
				t.Fatal("connected without asking")
			}
			if d := trustDetail(t, asked(a, stepAgree), name); !d.Changed {
				t.Fatalf("the row is not marked: %+v", d)
			}
		})
	}
}

// Raising the care taken connects without asking, and is the baseline a
// later pull is compared with; a connection trusted before the details
// were kept takes the values it has as its baseline.
func TestRaisedProtectionDoesNot(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	file := writeSQL(t, "x.sqlite", "")
	cn := addConn(a, db.Config{ID: "s", Name: "s", Engine: db.SQLite, Database: file, Env: db.Development})
	cn.Config.Env, cn.Config.ReadOnly = db.Production, true
	a.Connect(cn, nil)
	if a.frontFlow() != nil {
		t.Fatal("raising the protection asked")
	}
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	a.disconnect(cn)
	cn.Config.ReadOnly = false
	a.Connect(cn, nil)
	if asked(a, stepAgree) == nil {
		t.Fatal("lowering the raised protection did not ask")
	}
	a.flows = nil
	cn.Status = connection.StatusIdle
	// As an entry kept before the details were.
	a.settings.TrustedDetails = nil
	a.Connect(cn, nil)
	if a.frontFlow() != nil {
		t.Fatal("an entry from before the details asked")
	}
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	a.disconnect(cn)
	cn.Config.Env = db.Development
	a.Connect(cn, nil)
	if asked(a, stepAgree) == nil {
		t.Fatal("the values at the first connect are not the baseline")
	}
}

// A pulled cloud identity shows the command it runs, word for word, and
// that it sends a token.
func TestIdentityPromptNamesCommand(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "rds", Name: "rds", Engine: db.Postgres, Host: "orders.rds.amazonaws.com", Port: 5432, User: "app",
		TLS: db.TLSVerifyFull, Identity: db.IdentityAWS, IdentityRegion: "eu-west-1", IdentityProfile: "prod"})
	a.settings.TrustedShared = nil
	a.Connect(cn, nil)
	if asked(a, stepAgree) == nil {
		t.Fatal("a pulled identity connected without asking")
	}
	argv := "aws rds generate-db-auth-token --hostname orders.rds.amazonaws.com --port 5432 --username app --region eu-west-1 --profile prod"
	if d := trustDetail(t, asked(a, stepAgree), "Identity"); !strings.Contains(d.Value, argv) || !strings.Contains(d.Value, "token") {
		t.Fatalf("identity row %+v", d)
	}
	reason := strings.Join(asked(a, stepAgree).reasons, " ")
	if !strings.Contains(reason, argv) || strings.Contains(reason, "password") {
		t.Fatalf("the reason: %s", reason)
	}
}

// Enabling NoRowsToChat on an already-trusted connection updates its
// trusted details so lowering it back to false triggers ProtectionDropped.
func TestTrustPersistsNoRowsToChat(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	file := writeSQL(t, "x.sqlite", "")
	cn := addConn(a, db.Config{ID: "s", Name: "s", Engine: db.SQLite, Database: file, Env: db.Development})
	cn.Config.NoRowsToChat = true
	a.trust(cn)
	was, ok := a.settings.TrustedDetails[trustKey(cn)]
	if !ok || !was.NoRowsToChat {
		t.Fatalf("TrustedDetails[%q].NoRowsToChat = %v (ok=%v), want true", trustKey(cn), was.NoRowsToChat, ok)
	}
	cn.Config.NoRowsToChat = false
	if !trust.ProtectionDropped(was, &cn.Config) {
		t.Fatal("ProtectionDropped returned false after lowering NoRowsToChat")
	}
	if ask, _ := a.trustCheck(cn); !ask {
		t.Fatal("trustCheck did not ask after lowering NoRowsToChat")
	}
}

// Clean v1 fingerprints are accepted by trustCheck (still enforcing
// TrustedDetails and ProtectionDropped), promoted in place by trust, and
// cleared alongside v2 by distrust; dirty/newly-protected configs fail
// closed and ask again.
func TestV1FingerprintAutoUpgradeAndDistrust(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "pg", Name: "pg", Engine: db.Postgres, Host: "db.example.com", Port: 5432, User: "app", Database: "shop", Env: db.Production, ReadOnly: true})
	v1, ok := trust.V1Fingerprint(&cn.Config, cn.Project.Dir)
	if !ok {
		t.Fatal("clean config rejected by V1Fingerprint")
	}
	v2 := trust.Fingerprint(&cn.Config, cn.Project.Dir)
	a.settings.TrustedShared = []string{v1}

	if ask, _ := a.trustCheck(cn); ask {
		t.Fatal("trustCheck rejected clean v1 fingerprint")
	}
	// ProtectionDropped still forces ask even when v1 matches.
	cn.Config.ReadOnly = false
	if ask, _ := a.trustCheck(cn); !ask {
		t.Fatal("trustCheck skipped ProtectionDropped on v1 fingerprint")
	}
	cn.Config.ReadOnly = true

	// trust promotes v1 -> v2 in place.
	a.trust(cn)
	if len(a.settings.TrustedShared) != 1 || a.settings.TrustedShared[0] != v2 {
		t.Fatalf("TrustedShared after promotion = %v, want [%s]", a.settings.TrustedShared, v2)
	}

	// distrust removes both v2 and v1.
	a.settings.TrustedShared = []string{v2, v1}
	a.distrust(cn)
	if len(a.settings.TrustedShared) != 0 {
		t.Fatalf("TrustedShared after distrust = %v, want empty", a.settings.TrustedShared)
	}

	// Dirty/newly-protected configs (AskPassword, SSH.UseAgent, ClickHouse protocol override)
	// fail closed even if a v1 entry was present.
	cn.Config.AskPassword = true
	a.settings.TrustedShared = []string{v1}
	if ask, _ := a.trustCheck(cn); !ask {
		t.Fatal("trustCheck accepted v1 fingerprint for AskPassword=true")
	}
}
