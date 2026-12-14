package db

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modernc.org/sqlite"
)

func TestSQLiteRejectsQueryAndFragmentPaths(t *testing.T) {
	dir := t.TempDir()
	realDB := filepath.Join(dir, "ok.sqlite")
	ctx := context.Background()
	if err := CreateFile(ctx, SQLite, realDB); err != nil {
		t.Fatal(err)
	}

	// Exact ":memory:" stays valid and single-connection.
	memCfg := Config{Name: "mem", Engine: SQLite, Database: ":memory:"}
	if err := memCfg.Validate(); err != nil {
		t.Fatalf("exact :memory: rejected by Validate: %v", err)
	}
	memDB, err := Open(ctx, memCfg, nil)
	if err != nil {
		t.Fatalf("open :memory:: %v", err)
	}
	if !memDB.Single() {
		t.Error("exact :memory: should use a single shared connection")
	}
	memDB.Close()

	// Normal file path stays valid.
	fileCfg := Config{Name: "file", Engine: SQLite, Database: realDB}
	if err := fileCfg.Validate(); err != nil {
		t.Fatalf("valid file path rejected by Validate: %v", err)
	}

	// Only exact ":memory:" is treated as in-memory.
	for _, p := range []string{
		":memory:?mode=memory",
		"file::memory:?mode=memory",
		realDB + "?mode=memory",
		realDB + "#mode=memory",
	} {
		if isMemory(p) {
			t.Errorf("isMemory(%q) = true, want false", p)
		}
	}
	if !isMemory(":memory:") {
		t.Error("isMemory(\":memory:\") = false, want true")
	}

	pwned := filepath.Join(dir, "pwned.sqlite")
	badPaths := []string{
		realDB + "?mode=memory",
		realDB + "#mode=memory",
		realDB + "?_pragma=foreign_keys(1);ATTACH '" + pwned + "' AS pwn",
		realDB + "?_query_only=0",
		filepath.Join(dir, "has?mark.sqlite"),
		filepath.Join(dir, "has#hash.sqlite"),
	}
	for _, p := range badPaths {
		cfg := Config{Name: "bad", Engine: SQLite, Database: p, ReadOnly: true}
		if err := cfg.Validate(); err == nil {
			t.Errorf("Validate(%q) = nil, want error", p)
		}
		if d, err := openSQLite(cfg, wire{}); err == nil {
			d.Close()
			t.Errorf("openSQLite(%q) = nil error, want error", p)
		}
		if err := CreateFile(ctx, SQLite, p); err == nil {
			t.Errorf("CreateFile(%q) = nil, want error", p)
		}
	}
	if _, err := os.Stat(pwned); !os.IsNotExist(err) {
		t.Fatalf("smuggled pragma created %s", pwned)
	}
}

func TestSQLiteReadOnlyStrictPragmas(t *testing.T) {
	if !sqlite.StrictPragmasEnabled() {
		t.Fatal("sqlite.StrictPragmasEnabled() = false, want true")
	}

	// Verify multi-statement _pragma is rejected by the driver process-wide.
	badDSN := ":memory:?_pragma=" + url.QueryEscape("foreign_keys(1);CREATE TABLE pwn(x INT)")
	conn, err := sqlite.NewConnector(badDSN)
	if err == nil {
		db := sql.OpenDB(conn)
		err = db.Ping()
		db.Close()
	}
	if !errors.Is(err, sqlite.ErrMultiStatementPragma) {
		t.Fatalf("multi-statement _pragma error = %v, want ErrMultiStatementPragma", err)
	}

	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "ro.sqlite")
	if err := CreateFile(ctx, SQLite, path); err != nil {
		t.Fatal(err)
	}
	rw, err := Open(ctx, Config{Name: "rw", Engine: SQLite, Database: path}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rw.SQL.ExecContext(ctx, "CREATE TABLE items (id INTEGER PRIMARY KEY)"); err != nil {
		rw.Close()
		t.Fatal(err)
	}
	rw.Close()

	for _, target := range []string{path, ":memory:"} {
		d, err := Open(ctx, Config{Name: "ro", Engine: SQLite, Database: target, ReadOnly: true}, nil)
		if err != nil {
			t.Fatalf("open read-only %q: %v", target, err)
		}
		var qonly int
		if err := d.SQL.QueryRowContext(ctx, "PRAGMA query_only").Scan(&qonly); err != nil {
			d.Close()
			t.Fatalf("read query_only on %q: %v", target, err)
		}
		if qonly != 1 {
			d.Close()
			t.Fatalf("PRAGMA query_only on %q = %d, want 1", target, qonly)
		}
		if _, err := d.SQL.ExecContext(ctx, "CREATE TABLE nope (id INT)"); err == nil {
			d.Close()
			t.Fatalf("write succeeded on read-only %q", target)
		} else if !strings.Contains(strings.ToLower(err.Error()), "readonly") {
			t.Logf("read-only %q write error: %v", target, err)
		}
		d.Close()
	}
}
