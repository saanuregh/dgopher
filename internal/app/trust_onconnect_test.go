package app

import (
	"slices"
	"strings"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/trust"
)

// kubectlBilling is billing reached through a kept kubectl port-forward,
// with statements on connect, as the mocks draw it.
func kubectlBilling() db.Config {
	cfg := billing
	cfg.SSH = db.SSHConfig{}
	cfg.Host, cfg.Port, cfg.TLS = "127.0.0.1", 15432, db.TLSPrefer
	cfg.OnConnect = db.OnConnect{Before: "kubectl port-forward -n billing svc/postgres 15432:5432", KeepRunning: true,
		ReadyAt: "127.0.0.1:15432", Statements: "SET search_path = billing, public;\nSET ROLE reporting;"}
	return cfg
}

// changedRow is the row labelled label of what trustCheck shows for cn,
// and whether it is marked changed.
func changedRow(t *testing.T, a *App, label string) (row agreementRow, ask bool) {
	t.Helper()
	ask, details := a.trustCheck(a.conns[len(a.conns)-1])
	i := slices.IndexFunc(details, func(d agreementRow) bool { return d.Label == label })
	if i < 0 {
		t.Fatalf("no %q row in %+v", label, details)
	}
	return details[i], ask
}

func TestTrustAsksWhenCommandChanges(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, kubectlBilling())
	if !a.trusted(cn) {
		t.Fatal("not trusted once agreed")
	}
	row, _ := changedRow(t, a, "Run before")
	want := "runs kubectl port-forward -n billing svc/postgres 15432:5432 on this computer, kept running; ready when 127.0.0.1:15432 opens"
	if row.Value != want {
		t.Errorf("Run before = %q, want %q", row.Value, want)
	}
	cn.Config.OnConnect.Before = "kubectl port-forward -n billing svc/postgres-primary 15432:5432"
	row, ask := changedRow(t, a, "Run before")
	if !ask || !row.Changed {
		t.Errorf("a changed command does not ask again: ask %v, row %+v", ask, row)
	}
	a.trust(cn)
	cn.Config.OnConnect.After = "kubectl config unset contexts.tmp"
	if row, ask := changedRow(t, a, "Run after"); !ask || !row.Changed || row.Value != "runs kubectl config unset contexts.tmp on this computer" {
		t.Errorf("a new Run after: ask %v, row %+v", ask, row)
	}
}

func TestTrustAsksWhenStatementsChange(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, kubectlBilling())
	cn.Config.OnConnect.Statements = "SET search_path = billing, public;\nSET ROLE billing_admin;"
	row, ask := changedRow(t, a, "Statements")
	if !ask || !row.Changed || !strings.Contains(row.Value, "SET ROLE billing_admin") {
		t.Errorf("changed statements: ask %v, row %+v", ask, row)
	}
}

// A connection without commands or statements keeps its rows and its
// fingerprint: no one is asked again after upgrading.
func TestTrustUnchangedWithoutOnConnect(t *testing.T) {
	t.Parallel()
	cfg := billing
	for _, d := range secretDetails(&cfg) {
		if d.Label == "Run before" || d.Label == "Run after" || d.Label == "Statements" {
			t.Errorf("row %q on a connection without them", d.Label)
		}
	}
	with := kubectlBilling()
	without := with
	without.OnConnect = db.OnConnect{}
	if trust.Fingerprint(&with, "/p") == trust.Fingerprint(&without, "/p") {
		t.Error("commands are not in the fingerprint")
	}
}

// The surface says a command runs, and lists it on the route.
func TestNoticeSaysCommandRuns(t *testing.T) {
	t.Parallel()
	a, tt := surfaceApp(t, false, 1200, 840)
	cn := addConn(a, kubectlBilling())
	pulled(a)
	a.Connect(cn, nil)
	settleSurface(tt)
	if asked(a, stepAgree) == nil {
		t.Fatal("not asked")
	}
	testutil.Snapshot(t, tt, "connect-trust-command")
	for _, s := range []string{
		"proj’s project file sets where this connection sends your password, and a command it runs on this computer.",
		"Run before", "Statements",
	} {
		if !tt.HasText(s) {
			t.Errorf("%q not shown: %q", s, tt.Texts())
		}
	}
}

// The server's rows stay on its hop, though the statements come after
// it on the route.
func TestAgreementRowsOnServerHop(t *testing.T) {
	t.Parallel()
	cfg := kubectlBilling()
	route := formRoute(cfg)
	fl := &connectFlow{details: secretDetails(&cfg), routeRows: len(secretDetails(&cfg))}
	byHop, _ := agreementRows(route, fl)
	for i, h := range route {
		for _, d := range byHop[i] {
			want := map[string]db.ConnectStage{"Run before": db.StageCommand, "Run after": db.StageCommand, "Statements": db.StageStatements}[d.Label]
			if want == 0 {
				want = db.StageServer
			}
			if h.stage != want {
				t.Errorf("%s is on %s", d.Label, h.title)
			}
		}
	}
}

// A connection imported with commands from another's file asks before
// they first run, as a teammate's would.
func TestDistrustAsksFirst(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, kubectlBilling())
	if !a.trusted(cn) {
		t.Fatal("not trusted")
	}
	a.distrust(cn)
	if a.trusted(cn) {
		t.Error("still trusted")
	}
}

func TestKubectlLineQuotes(t *testing.T) {
	t.Parallel()
	_, _, f := openOnConnectSheet(t, db.Postgres)
	f.kubectl.namespace, f.kubectl.target = "my ns", "svc/pg"
	if got := f.kubectlLine(); got != "kubectl port-forward -n 'my ns' svc/pg 15432:5432" {
		t.Errorf("line %q", got)
	}
}
