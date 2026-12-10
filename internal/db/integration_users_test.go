package db

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"dgopher/internal/testutil/servers"
)

// An account made, granted, listed, taken back and dropped on each
// server; one made with a password logs in with it, which on PostgreSQL
// proves the verifier hashed here.
func TestIntegrationUsers(t *testing.T) {
	servers.Integration(t)
	ctx := context.Background()
	for _, c := range []struct {
		cfg    Config
		schema string
		table  string
	}{
		{Config{Name: "pg", Engine: Postgres, Host: servers.Host, Port: servers.Postgres.Port, User: servers.Postgres.User, Password: servers.Postgres.Password, Database: servers.Postgres.Database}, "public", "it_users"},
		{Config{Name: "my", Engine: MySQL, Host: servers.Host, Port: servers.MySQL.Port, User: servers.MySQL.User, Password: servers.MySQL.Password, Database: servers.MySQL.Database}, "shop", "it_users"},
		{mariadbConfig, "shop", "it_users"},
		{tidbConfig, "shop", "it_users"},
		{cockroachdbConfig, "public", "it_users"},
		{yugabytedbConfig, "public", "it_users"},
		{timescaledbConfig, "public", "it_users"},
		{sqlserverConfig, "dbo", "it_users"},
		{Config{Name: "ch", Engine: ClickHouse, Host: servers.Host, Port: servers.ClickHouse.Port, User: servers.ClickHouse.User, Password: servers.ClickHouse.Password}, "default", "it_users"},
		// As SYSTEM, who makes users.
		{oracleSystemConfig, "DGOPHER", "it_users"},
	} {
		t.Run(string(c.cfg.Engine), func(t *testing.T) {
			skipUnlessRunning(t, c.cfg)
			d, err := Open(ctx, c.cfg, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			table := QualifiedName(d.Dialect, c.schema, c.table)
			create := "CREATE TABLE " + table + " (id int)"
			if c.cfg.Engine == ClickHouse {
				create += " ENGINE = Memory"
			}
			ada := Account{Name: "dgopher_it_ada"}
			if c.cfg.Engine.Base() == MySQL {
				ada.Host = "%"
			}
			if c.cfg.Engine == Oracle {
				ada.Name = "DGOPHER_IT_ADA" // as Oracle keeps the name made
			}
			cleanup := func() {
				for _, q := range DropAccountSQL(d.Dialect, ada) {
					d.SQL.ExecContext(ctx, q)
				}
				d.SQL.ExecContext(ctx, "DROP TABLE IF EXISTS "+table)
			}
			cleanup()
			defer cleanup()
			stmt, err := CreateAccountSQL(d.Dialect, NewAccount{Account: ada, Password: "Correct-Horse-1"})
			if err != nil {
				t.Fatal(err)
			}
			grants, err := GrantSQL(d.Dialect, []string{"SELECT"}, c.schema, c.table, ada)
			if err != nil {
				t.Fatal(err)
			}
			mustExec(t, d, append([]string{create, stmt}, grants...)...)
			if c.cfg.Engine == Oracle {
				// A user logs in once granted CREATE SESSION, which CONNECT holds.
				mustExec(t, d, GrantRoleSQL(d.Dialect, Account{Name: "CONNECT", Role: true}, ada))
			}
			accounts, err := ListAccounts(ctx, d.Dialect, d.SQL)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, a := range accounts {
				found = found || a.Name == ada.Name
			}
			if !found {
				t.Fatalf("%s not listed in %+v", ada.Name, accounts)
			}
			privs, err := AccountPrivileges(ctx, d.Dialect, d.SQL, ada)
			if err != nil {
				t.Fatal(err)
			}
			var revoke string
			for _, p := range privs {
				if strings.Contains(p.Text, "SELECT") && strings.Contains(p.Text, c.table) {
					revoke = p.Revoke
				}
			}
			if revoke == "" {
				t.Fatalf("no SELECT on %s in %+v", c.table, privs)
			}
			// The new account logs in with its password, and reads.
			as := c.cfg
			as.User, as.Password = ada.Name, "Correct-Horse-1"
			login, err := Open(ctx, as, nil)
			if err != nil {
				t.Fatalf("logging in as the new account: %v", err)
			}
			var n int
			err = login.SQL.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&n)
			login.Close()
			if err != nil {
				t.Fatalf("reading as the new account: %v", err)
			}
			if _, err := d.SQL.ExecContext(ctx, revoke); err != nil {
				t.Fatal(revoke, err)
			}
			// Dropped although it still holds USAGE on the schema, on
			// PostgreSQL.
			mustExec(t, d, DropAccountSQL(d.Dialect, ada)...)
		})
	}
}

// A ClickHouse user in readonly mode (readonly=1) may not change any
// setting: it connects and queries, with a deadline, over either protocol,
// though the driver turns a deadline into max_execution_time, and on a
// read-only connection, which sets readonly for a user that may write.
func TestIntegrationClickHouseReadonlyUser(t *testing.T) {
	servers.Integration(t)
	ctx := context.Background()
	admin, err := Open(ctx, Config{Name: "ch", Engine: ClickHouse, Host: servers.Host, Port: servers.ClickHouse.Port, User: servers.ClickHouse.User, Password: servers.ClickHouse.Password}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	mustExec(t, admin, "DROP USER IF EXISTS it_readonly",
		"CREATE USER it_readonly IDENTIFIED BY 'reader' SETTINGS readonly = 1", "GRANT SELECT ON default.* TO it_readonly")
	defer admin.SQL.ExecContext(ctx, "DROP USER IF EXISTS it_readonly")
	cfg := Config{Name: "readonly", Engine: ClickHouse, Host: "127.0.0.1", User: "it_readonly", Password: "reader"}
	for _, c := range []struct {
		name string
		port int // the one cfg names, which chooses the protocol
		ep   endpoint
	}{
		{"native", 9000, endpoint{host: "127.0.0.1", port: 19000, serverName: "127.0.0.1"}},
		{"http", 8123, endpoint{host: "127.0.0.1", port: 18123, serverName: "127.0.0.1"}},
	} {
		for _, readOnly := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/read-only=%v", c.name, readOnly), func(t *testing.T) {
				cfg := cfg
				cfg.Port = c.port
				cfg.ReadOnly = readOnly
				d, err := openWith(ctx, cfg, c.ep, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer d.Close()
				qctx, cancel := context.WithTimeout(ctx, time.Minute)
				defer cancel()
				var n int
				if err := d.SQL.QueryRowContext(qctx, "SELECT 1").Scan(&n); err != nil {
					t.Errorf("query: %v", err)
				}
			})
		}
	}
}

// A ClickHouse user granted its database alone, as ClickHouse Cloud's
// users often are, may not read system.projections or
// system.data_skipping_indices: the catalog and a table's indexes are
// read without them, over either protocol.
func TestIntegrationClickHouseLimitedUser(t *testing.T) {
	servers.Integration(t)
	ctx := context.Background()
	admin, err := Open(ctx, Config{Name: "ch", Engine: ClickHouse, Host: servers.Host, Port: servers.ClickHouse.Port, User: servers.ClickHouse.User, Password: servers.ClickHouse.Password}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	mustExec(t, admin, "DROP USER IF EXISTS it_limited", "DROP TABLE IF EXISTS default.it_limited",
		"CREATE TABLE default.it_limited (a Int32, b String, INDEX ib b TYPE bloom_filter GRANULARITY 1, "+
			"PROJECTION pb (SELECT b ORDER BY b)) ENGINE = MergeTree ORDER BY a",
		"CREATE USER it_limited IDENTIFIED BY 'limited'", "GRANT SELECT ON default.* TO it_limited")
	defer admin.SQL.ExecContext(ctx, "DROP USER IF EXISTS it_limited")
	defer admin.SQL.ExecContext(ctx, "DROP TABLE IF EXISTS default.it_limited")
	cfg := Config{Name: "limited", Engine: ClickHouse, Host: "127.0.0.1", User: "it_limited", Password: "limited"}
	for _, c := range []struct {
		name string
		port int // the one cfg names, which chooses the protocol
		ep   endpoint
	}{
		{"native", 9000, endpoint{host: "127.0.0.1", port: 19000, serverName: "127.0.0.1"}},
		{"http", 8123, endpoint{host: "127.0.0.1", port: 18123, serverName: "127.0.0.1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := cfg
			cfg.Port = c.port
			d, err := openWith(ctx, cfg, c.ep, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			if _, err := d.Dialect.Items(ctx, d.SQL, "default"); err != nil {
				t.Errorf("items: %v", err)
			}
			ixs, err := d.Dialect.Indexes(ctx, d.SQL, "default", "it_limited")
			if err != nil {
				t.Fatalf("indexes: %v", err)
			}
			if len(ixs) == 0 || !ixs[0].Primary {
				t.Errorf("indexes %+v: want the primary key, read from system.tables", ixs)
			}
		})
	}
}
