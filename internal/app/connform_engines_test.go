package app

import (
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/testutil"
	"dgopher/internal/trust"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// ClickHouse's protocol is chosen in the form: a connection saved before
// the choice shows the protocol its port gave it, a switch drops a port
// left at the old protocol's default, and saving writes the choice.
func TestConnFormClickHouseProtocol(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	a.openConnForm(nil)
	tt := testutil.NewTester(a.view, 1000, 1000)
	f := a.dialogSlots.connForm
	tt.Frame()
	if tt.HasText("Protocol") {
		t.Fatal("PostgreSQL offers a protocol")
	}
	f.syncEngineChoice(db.ClickHouse)
	tt.Frame()
	if !tt.HasText("Protocol") || f.chProtocol != 0 {
		t.Fatalf("ClickHouse form: protocol %d, %q", f.chProtocol, tt.Texts())
	}
	f.port = "9000"
	f.switchClickHouseProtocol(1)
	if f.port != "" || f.chProtocol != 1 {
		t.Fatalf("to HTTP: port %q, protocol %d", f.port, f.chProtocol)
	}
	f.port = "9100"
	f.switchClickHouseProtocol(0)
	f.switchClickHouseProtocol(1)
	if f.port != "9100" {
		t.Fatalf("a port of the user's own went: %q", f.port)
	}
	f.cfg.Name, f.cfg.Host = "events", "ch.example.com"
	f.envChosen = true
	if got := f.config(); got.ClickHouseProtocol != db.ClickHouseHTTP || got.Port != 9100 {
		t.Fatalf("config %+v", got)
	}
	a.saveConnForm(f, false)
	data, _ := os.ReadFile(filepath.Join(a.projects[0].Dir, project.File))
	if !strings.Contains(string(data), `"clickhouseProtocol": "http"`) {
		t.Fatalf("dgopher.json: %s", data)
	}

	// Saved before the choice, on 8443: HTTP; another engine keeps none.
	cn := a.conns[0]
	cn.Config.ClickHouseProtocol, cn.Config.Port = db.ClickHouseByPort, 8443
	a.openConnForm(cn)
	if a.dialogSlots.connForm.chProtocol != 1 {
		t.Fatal("a legacy 8443 connection does not show HTTP")
	}
	a.dialogSlots.connForm.syncEngineChoice(db.Postgres)
	if got := a.dialogSlots.connForm.config(); got.ClickHouseProtocol != db.ClickHouseByPort || got.Port != 0 {
		t.Fatalf("PostgreSQL keeps protocol %q, port %d", got.ClickHouseProtocol, got.Port)
	}

	// A JDBC URL picks the protocol.
	a.openConnForm(nil)
	a.dialogSlots.connForm.query = "jdbc:clickhouse:https://ch.example.com/logs"
	a.fillFromURL(a.dialogSlots.connForm)
	if got := a.dialogSlots.connForm.config(); got.ClickHouseProtocol != db.ClickHouseHTTP || got.TLS != db.TLSVerifyFull {
		t.Fatalf("from URL: %+v", got)
	}
}

// A cloud identity takes the password's place, on PostgreSQL and MySQL
// only, and keeps no password of the form; it is part of what a shared
// connection is trusted for.
func TestCloudIdentityForm(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm
	f.engine = db.MySQL.Label()
	f.cfg.Name, f.cfg.Host, f.cfg.User, f.cfg.Password = "Orders", "orders.rds.amazonaws.com", "app", "typed"
	f.envChosen = true
	f.source, f.identity = passwordSources[trust.SourceIdentity], db.IdentityAWS.Label()
	f.cfg.IdentityRegion = " eu-west-1 "
	cfg := f.config()
	if cfg.Identity != db.IdentityAWS || cfg.IdentityRegion != "eu-west-1" || cfg.Password != "" || trust.PasswordSourceOf(&cfg) != trust.SourceIdentity {
		t.Fatalf("config %+v", cfg)
	}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "TLS") {
		t.Fatalf("an identity without TLS: %v", err)
	}
	f.tls = tlsLabels[db.TLSRequire]
	if cfg = f.config(); cfg.Validate() == nil || !strings.Contains(cfg.Validate().Error(), "verify-full") {
		t.Fatalf("an identity over unverified TLS: %v", cfg.Validate())
	}
	f.tls = tlsLabels[db.TLSVerifyFull]
	if cfg = f.config(); cfg.Validate() != nil {
		t.Fatal(cfg.Validate())
	}
	before := trust.Fingerprint(&cfg, "/p")
	cfg.IdentityProfile = "prod"
	if trust.Fingerprint(&cfg, "/p") == before {
		t.Fatal("the identity is not part of the fingerprint")
	}
	if plain := (db.Config{ID: "x"}); trust.Fingerprint(&plain, "/p") == "" {
		t.Fatal("no fingerprint")
	}
	f.engine = db.Redis.Label()
	if slices.Contains(passwordSourcesOf(db.Redis), passwordSources[trust.SourceIdentity]) || f.config().Identity != "" {
		t.Fatal("Redis offered a cloud identity")
	}
}
