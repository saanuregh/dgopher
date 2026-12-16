package app

import (
	"cmp"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/testutil"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// The sheet in each state its mocks draw, as snapshots to compare with
// them, each with what it must show.
func TestConnectionSheetLooks(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		w, h int
		dark bool
		edit *db.Config
		set  func(a *App, f *connForm)
		show []string
	}{
		{name: "connection-sheet", show: []string{"New PostgreSQL Connection", "Options", "Not tested yet"}},
		{name: "connection-sheet-mongodb", set: func(a *App, f *connForm) {
			f.chooseEngine("MongoDB")
			f.cfg.Host, f.cfg.User, f.cfg.Password = "mongo-1.internal.example.com", "app", "pw"
			f.cfg.Mongo.ReplicaSet, f.mongo.hosts = "rs0", "mongo-2.internal.example.com:27017, mongo-3.internal.example.com:27017"
			f.tls = tlsLabels[db.TLSPrefer]
		}, show: []string{"Replica set rs0 and sign in", "choose one", "Read from"}},
		{name: "connection-sheet-mongodb-srv", set: func(a *App, f *connForm) {
			f.chooseEngine("MongoDB")
			f.cfg.Host, f.cfg.Mongo.SRV = "cluster0.ab1cd.mongodb.net", true
		}, show: []string{"The record names the servers and their ports.", "cluster0.ab1cd.mongodb.net (DNS SRV)"}},
		{name: "connection-sheet-redis", set: func(a *App, f *connForm) {
			f.chooseEngine("Redis")
			f.cfg.Host, f.envChosen = "cache.internal.example.com", true
		}, show: []string{"Single server", "Separator", "Database"}},
		{name: "connection-sheet-redis-cluster", set: func(a *App, f *connForm) {
			f.chooseEngine("Valkey")
			f.cfg.Host, f.cfg.Redis.Nodes, f.envChosen = "10.0.0.1", "10.0.0.2:6379, 10.0.0.3:6379", true
			f.redisMode = slices.Index(redisModes, db.RedisCluster)
		}, show: []string{"A node", "More nodes", "Cluster and sign in", "Database index"}},
		{name: "connection-sheet-redis-sentinel", set: func(a *App, f *connForm) {
			f.chooseEngine("Redis")
			f.cfg.Host, f.cfg.Redis.Nodes, f.cfg.Redis.Master, f.envChosen = "10.0.0.1", "10.0.0.2:26379, 10.0.0.3:26379", "mymaster", true
			f.redisMode = slices.Index(redisModes, db.RedisSentinel)
		}, show: []string{"A sentinel", "Master name", "More sentinels", "Sentinel user", "Sentinel password", "Sentinel and sign in"}},
		{name: "connection-sheet-clickhouse", set: func(a *App, f *connForm) {
			f.chooseEngine("ClickHouse")
			f.cfg.Host, f.envChosen = "clickhouse.internal.example.com", true
		}, show: []string{"Native", "HTTP", "9000"}},
		{name: "connection-sheet-oracle-wallet", set: func(a *App, f *connForm) {
			f.chooseEngine("Oracle")
			f.cfg.Host, f.cfg.Database, f.envChosen = "oracle.internal.example.com", "ORCLPDB1", true
			f.tls, f.cfg.Oracle.Wallet = tlsLabels[db.TLSVerifyFull], "~/wallet_mydb"
			f.focus = fieldTLS
		}, show: []string{"Service name", "It is the instance's SID, not a service name", "Wallet", "CA certificate"}},
		{name: "connection-sheet-sqlite-missing", set: func(a *App, f *connForm) {
			f.chooseEngine("SQLite")
			f.cfg.Database = "/no/such/folder/shop.sqlite"
		}, show: []string{"Database file", "No such file", "Choose…", "New…", "File"}},
		{name: "connection-sheet-production", set: func(a *App, f *connForm) {
			f.cfg.Name, f.cfg.Host, f.cfg.User, f.cfg.Database, f.cfg.Password = "Billing", "billing-db.internal.example.com", "app", "billing", "pw"
			f.env, f.envChosen, f.cfg.ReadOnly, f.tls = 2, true, true, tlsLabels[db.TLSVerifyFull]
			f.cfg.SSH = db.SSHConfig{Enabled: true, Host: "bastion.example.com", User: "deploy", KeyPath: "~/.ssh/id_ed25519"}
			f.initSSHChips()
			f.focus = fieldSSHHost
		}, show: []string{"Billing", "PostgreSQL · production · read-only", "SSH tunnel", "deploy@bastion.example.com:22", "deploy@bastion.example.com"}},
		{name: "connection-sheet-proxy", set: func(_ *App, f *connForm) {
			f.proxy, f.cfg.Proxy.Host = 1, "proxy.example.com"
			f.focus = fieldProxyPassword
		}, show: []string{"Proxy host", "Proxy password", "SOCKS5 proxy", "proxy.example.com"}},
		{name: "connection-sheet-client-cert-ssh-command", set: func(_ *App, f *connForm) {
			f.tls, f.cfg.CAFile, f.cfg.CertFile, f.cfg.KeyFile = tlsLabels[db.TLSVerifyFull], "~/certs/rds-ca.pem", "~/certs/app.pem", "~/certs/app.key"
			f.cfg.SSH = db.SSHConfig{Enabled: true, Host: "bastion.example.com", User: "deploy", KeyPath: "~/.ssh/id_ed25519", PasswordCommand: `op read "op://Vault/Bastion/password"`}
			f.sshSource = sshSources[1]
			f.initSSHChips()
			f.focus = fieldSSHSecret
		}, show: []string{"Client key", "Command that prints the passphrase", "Command"}},
		{name: "connection-sheet-keychain-unread",
			edit: &db.Config{ID: "billing", Name: "Billing", Engine: db.Postgres, Host: "billing-db", User: "app", Env: db.Staging},
			set: func(_ *App, f *connForm) {
				f.unread = map[string]error{"password": errors.New("the keychain is locked")}
			}, show: []string{"Couldn't read the saved password from the keychain: the keychain is locked. Leave this empty to keep it."}},
		{name: "connection-sheet-port-refused", set: func(a *App, f *connForm) {
			f.cfg.Name, f.cfg.Host, f.port, f.envChosen = "Billing", "billing-db.internal.example.com", "54322x", true
			f.saveConnForm(a, false)
		}, show: []string{"The port must be a number from 1 to 65535"}},
		{name: "connection-sheet-save-refused", set: func(a *App, f *connForm) {
			f.cfg.Name, f.envChosen = "Billing", true
			os.WriteFile(filepath.Join(f.project.Dir, project.File), []byte(`{"connections": []}`), 0o644)
			f.saveConnForm(a, false)
		}, show: []string{"Could not save dgopher.json"}},
		{name: "connection-sheet-edit-dark", dark: true,
			edit: &db.Config{ID: "billing", Name: "Billing", Engine: db.Postgres, Host: "billing-db.staging.example.com", User: "app", Database: "billing",
				Env: db.Staging, Color: "#7c3aed", TLS: db.TLSVerifyFull, KeepAlive: 60},
			show: []string{"Billing", "· edit", "Change engine", "1 changed", "Not tested yet"}},
		{name: "connection-sheet-neon-dark", dark: true, set: func(a *App, f *connForm) {
			f.chooseEngine("Neon (PostgreSQL)")
			f.cfg.Host = ""
		}, show: []string{"New PostgreSQL Connection", "· Neon", "TLS will verify"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := newTestApp(t)
			if c.dark {
				a.settings.Theme = "dark"
			}
			var cn *connection.Conn
			if c.edit != nil {
				cn = addConn(a, *c.edit)
			}
			w, h := cmp.Or(c.w, 1200), cmp.Or(c.h, 840)
			tt := testutil.NewTester(t, a.viewMain, float32(w), float32(h))
			tt.SetDark(c.dark)
			a.openConnForm(cn)
			f := a.dialogSlots.connForm.Peek()
			if c.set != nil {
				c.set(a, f)
				f.sync()
				f.bumpFocus()
			}
			tt.Frame()
			tt.Advance(time.Second)
			tt.Frame()
			testutil.Snapshot(t, tt, c.name)
			for _, s := range c.show {
				if !testutil.HasTextContaining(tt, s) {
					t.Errorf("no %q: %q", s, tt.Texts())
				}
			}
		})
	}
}

// The Safety rows and the TLS row in each state the feedback mocks draw.
func TestFeedbackLooks(t *testing.T) {
	t.Parallel()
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
			tt := themedTester(t, a, cmp.Or(c.w, 1200), cmp.Or(c.h, 840), c.dark)
			a.openConnForm(nil)
			f := a.dialogSlots.connForm.Peek()
			c.set(f)
			f.sync()
			f.bumpFocus()
			tt.Frame()
			tt.Advance(time.Second)
			tt.MoveTo(ui.Point{X: 4, Y: 4}) // no tooltip in the picture
			tt.Frame()
			testutil.Snapshot(t, tt, c.name)
		})
	}
}

// tooltips are the descriptions assistive technology reads in the frame.
func tooltips(tt *ui.Tester) []string {
	var out []string
	for _, n := range tt.AccessAll() {
		out = append(out, n.Description)
	}
	return out
}

// Editing, the project shows in the header, not as a row of the form, at
// every window width.
func TestEditShowsProjectInHeader(t *testing.T) {
	t.Parallel()
	for _, w := range []int{1200, 700} {
		a := newTestApp(t)
		cn := addConn(a, db.Config{ID: "billing", Name: "Billing", Engine: db.Postgres, Host: "db", Env: db.Staging, Color: "#7c3aed"})
		tt := themedTester(t, a, w, 840, true)
		a.openConnForm(cn)
		f := a.dialogSlots.connForm.Peek()
		f.focus = fieldName
		f.sync()
		f.bumpFocus()
		tt.Frame()
		tt.Advance(time.Second)
		if w == 1200 {
			testutil.Snapshot(t, tt, "polish-edit-header-dark")
		}
		where, ok := tt.Find("in " + a.projectLabel(a.projects[0]))
		title, _ := tt.Find("· edit")
		if !ok || abs(where.Y-title.Y) > 6 || shown(tt, "Project") {
			t.Errorf("%d: in-project at %v, title %v: %q", w, where, title, tt.Texts())
		}
	}
}
