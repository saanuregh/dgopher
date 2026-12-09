package dataview

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
)

// Grid changes applied into an open transaction stay in the tab's log;
// those an apply commits at once, under auto-commit, do not.
func TestTxLogKeepsGridEdits(t *testing.T) {
	for _, manual := range []bool{true, false} {
		a := NewFakeHost(t)
		file := filepath.Join(t.TempDir(), "n.sqlite")
		os.WriteFile(file, nil, 0o600)
		setup, _ := db.Open(context.Background(), db.Config{Name: "s", Engine: db.SQLite, Database: file}, nil)
		setup.SQL.Exec("CREATE TABLE n (id INTEGER PRIMARY KEY, label TEXT)")
		setup.SQL.Exec("INSERT INTO n VALUES (1, 'one'), (2, 'two')")
		setup.Close()
		cfg := db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file}
		if manual {
			cfg.Commit = db.CommitManual
		}
		cn := a.AddConn(cfg)
		tt := ui.NewTester(a.View, 1200, 700)
		a.Connect(cn, nil)
		testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
		tb := NewTableTab(a, cn, "", db.Object{Schema: "main", Name: "n", Kind: db.KindTable, Rows: -1}, PageData)
		a.AddTab(tb)
		v := tb.view
		testutil.WaitFor(t, tt, "rows", func() bool { return v.src.Rows != nil && !v.loading && tb.columns != nil })
		editLabels(t, v, "uno", "dos")
		testutil.WaitFor(t, tt, "the apply", func() bool { return !v.applying && !v.loading && v.grid.edits.count() == 0 })
		log := tb.Log().Statements()
		if !manual {
			if len(log) != 0 || tb.OpenTx() {
				t.Fatalf("auto-commit: log %+v, tx %v", log, tb.Tx)
			}
			continue
		}
		if len(log) != 2 || tb.Log().Changed() != 2 {
			t.Fatalf("manual commit: log %+v", log)
		}
		if !log[0].Writes || log[0].Rows != 1 || !strings.Contains(log[0].SQL, "uno") {
			t.Fatalf("entry %+v", log[0])
		}
	}
}
