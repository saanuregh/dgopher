package db

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	"dgopher/internal/testutil/pins"
)

// The SQL the change guard and a session's connection send for an
// engine's behavior, and how each engine reads its rows, for every SQL
// engine: MySQL's family alone sends any.
func TestPinChangeGuardAndConnectionSQL(t *testing.T) {
	const tableTransactions = "SELECT e.TRANSACTIONS FROM information_schema.TABLES t\n" +
		"JOIN information_schema.ENGINES e ON e.ENGINE = t.ENGINE\n" +
		"WHERE t.TABLE_SCHEMA = COALESCE(NULLIF(?, ''), DATABASE()) AND t.TABLE_NAME = ?"
	mysqlFamily := fmt.Sprintf("%q keeps NO=false no=false YES=true | %q kept 1196=true 1265=false | %q",
		tableTransactions, "SHOW WARNINGS", "SELECT CONNECTION_ID()")
	none := `"" keeps NO=true no=true YES=true | "" kept 1196=false 1265=false | ""`
	// Read only where the connection cancels by statement (CancelWith).
	postgresFamily := `"" keeps NO=true no=true YES=true | "" kept 1196=false 1265=false | "SELECT pg_backend_pid()"`
	pins.Values(t, "change guard and connection sql", map[string]string{
		"postgres":    postgresFamily,
		"cockroachdb": postgresFamily,
		"yugabytedb":  postgresFamily,
		"timescaledb": postgresFamily,
		"mysql":       mysqlFamily,
		"mariadb":     mysqlFamily,
		"tidb":        mysqlFamily,
		"clickhouse":  none,
		"sqlserver":   none,
		"oracle":      none,
		"sqlite":      none,
		"duckdb":      none,
		"quack":       none,
		"motherduck":  none,
	}, func(add func(key, got string)) {
		for _, e := range Engines() {
			r, ok := SQL(e)
			if !ok {
				continue
			}
			warnings := func(code any) [][]any { return [][]any{{"Note", int64(1003), "x"}, {"Warning", code, "y"}} }
			add(string(e), fmt.Sprintf("%q keeps NO=%v no=%v YES=%v | %q kept 1196=%v 1265=%v | %q",
				r.TableTransactionsSQL(), r.TableKeepsTransactions([]any{"NO"}), r.TableKeepsTransactions([]any{[]byte("no")}), r.TableKeepsTransactions([]any{"YES"}),
				r.RollbackWarningsSQL(), r.RollbackKeptChanges(warnings([]byte("1196"))), r.RollbackKeptChanges(warnings(int64(1265))),
				r.connectionIDSQL()))
		}
	})
}

// Each engine reads the transaction from its own driver's connection
// only: a connection of another driver tells it nothing.
func TestDriverTxStateReadsOwnDriverOnly(t *testing.T) {
	ctx := context.Background()
	pool, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "s.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	conn, err := pool.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, e := range Engines() {
		r, ok := SQL(e)
		if !ok {
			continue
		}
		state, read := r.driverTxState(ctx, conn, nil)
		if want := e == SQLite; read != want || state != TxNone {
			t.Errorf("%s on a SQLite connection: %v, read %v; want read %v", e, state, read, want)
		}
	}
}
