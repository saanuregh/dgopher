package db

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"

	"dgopher/internal/testutil/duckhome"
)

// The statements that attach MotherDuck: the token as the setting, which
// DuckDB shows redacted, never in the database's name; md: for all the
// account's databases, working in its default one.
func TestMotherDuckAttachStatements(t *testing.T) {
	for _, c := range []struct {
		database, attach, use string
	}{
		{"", "ATTACH IF NOT EXISTS 'md:'", "my_db"},
		{"analytics", "ATTACH IF NOT EXISTS 'md:analytics'", "analytics"},
	} {
		a := motherduckEngine{}.attach(Config{Database: c.database, Password: "t'ok"}, endpoint{})
		want := []string{"LOAD motherduck", "SET motherduck_token = 't''ok'", c.attach}
		if strings.Join(a.setup, "\n") != strings.Join(want, "\n") || a.use != c.use {
			t.Errorf("%q: %q use %q", c.database, a.setup, a.use)
		}
	}
}

// Without a token MotherDuck's extension would look in the environment,
// or open a browser: the open refuses first, before anything downloads.
func TestMotherDuckNeedsToken(t *testing.T) {
	duckhome.Isolate(t)
	_, err := Open(context.Background(), Config{Name: "md", Engine: MotherDuck}, nil)
	if err == nil || ClassifyConnectError(err) != ProblemPasswordRequired {
		t.Fatalf("got %v (%v), want a token asked for", err, ClassifyConnectError(err))
	}
	cfg := Config{Name: "md", Engine: MotherDuck, Password: "x"}
	_, err = Open(context.Background(), cfg, nil)
	var need *ExtensionsNeededError
	if !errors.As(err, &need) || strings.Join(need.Names, ",") != "motherduck" {
		t.Fatalf("got %v, want the extension asked for", err)
	}
}

func TestMotherDuckCheckConfig(t *testing.T) {
	for db, ok := range map[string]bool{"": true, "analytics": true, "my db": true,
		"analytics?motherduck_token=x": false, "md:analytics": false, "a/b": false} {
		c := Config{Name: "md", Engine: MotherDuck, Database: db}
		if got := c.Validate() == nil; got != ok {
			t.Errorf("%q: valid %v, want %v (%v)", db, got, ok, c.Validate())
		}
	}
	for _, u := range []string{"md:analytics?motherduck_token=x", "md://host/analytics", "md://user:secret@host"} {
		if _, err := ParseURL(u); err == nil {
			t.Errorf("%s was taken", u)
		}
	}
	for _, c := range []Config{
		{Name: "md", Engine: MotherDuck, Host: "h"},
		{Name: "md", Engine: MotherDuck, SSH: SSHConfig{Enabled: true, Host: "s", User: "u"}},
		{Name: "md", Engine: MotherDuck, CAFile: "ca.pem"},
		{Name: "md", Engine: MotherDuck, TLS: TLSDisable},
	} {
		if c.Validate() == nil {
			t.Errorf("%+v was valid", c)
		}
	}
}

// DuckDB shows MotherDuck's token redacted, so a typed statement does
// not print it. It needs the motherduck extension, downloaded once into
// the tests' cache, and no MotherDuck account: nothing is attached.
func TestMotherDuckTokenRedacted(t *testing.T) {
	if os.Getenv("DGOPHER_IT") == "" {
		t.Skip("set DGOPHER_IT=1 to download the motherduck extension")
	}
	duckhome.Isolate(t, "motherduck")
	d, err := OpenScratchDuckDB(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	conn, err := d.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	a := motherduckEngine{}.attach(Config{Password: "md-secret-token"}, endpoint{})
	for _, stmt := range a.setup[:2] { // LOAD and SET; the ATTACH would reach MotherDuck
		if _, err := conn.ExecContext(context.Background(), stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	for _, q := range []string{"SELECT current_setting('motherduck_token')",
		"SELECT value FROM duckdb_settings() WHERE name = 'motherduck_token'"} {
		var v sql.NullString
		if err := conn.QueryRowContext(context.Background(), q).Scan(&v); err != nil || strings.Contains(v.String, "md-secret-token") {
			t.Fatalf("%s: %q %v", q, v.String, err)
		}
	}
}
