package db

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/duckdb/duckdb-go/v2"
)

// ErrRestoreInTransaction refuses a DuckDB restore while a transaction is
// open on the connection, which all its editors share: the restore would
// run inside it, to be committed or rolled back with their work.
var ErrRestoreInTransaction = errors.New("a transaction is open on the connection, which its editors share: commit it or roll it back, then restore")

// planDuckDBRestore plans the restore of a DuckDB backup folder. IMPORT
// DATABASE runs the folder's schema.sql as it is, and a folder from
// elsewhere may hold COPY … TO or ATTACH, which write any file the user
// can: so RestoreDuckDB imports the folder into a database of its own,
// which reaches no file outside the folder, and the connection then
// copies what that made into its current database.
func planDuckDBRestore(ctx context.Context, d *DB, folder string) (ToolRun, error) {
	if r, ok := SQL(d.Config.Engine); !ok || len(r.BackupFormats()) == 0 {
		return ToolRun{}, fmt.Errorf("%s does not support restore", d.Config.Engine.Label())
	}
	if d.sharedTxOpen() {
		return ToolRun{}, ErrRestoreInTransaction
	}
	if strings.TrimSpace(folder) == "" {
		return ToolRun{}, errors.New("choose the backup's folder")
	}
	folder, err := filepath.Abs(ExpandPath(folder))
	if err != nil {
		return ToolRun{}, err
	}
	var target string
	if err := d.SQL.QueryRowContext(ctx, "SELECT current_database()").Scan(&target); err != nil {
		return ToolRun{}, err
	}
	token := make([]byte, 8)
	rand.Read(token)
	name := "dgopher_restore_" + hex.EncodeToString(token)
	stage := filepath.Join(os.TempDir(), name, "stage.duckdb")
	q := DialectOf(DuckDB).Quote
	return ToolRun{Import: folder, Stage: stage, Statements: []string{
		"ATTACH " + Literal(DuckDB, stage) + " AS " + q(name) + " (READ_ONLY)",
		"COPY FROM DATABASE " + q(name) + " TO " + q(target),
		"DETACH " + q(name),
	}}, nil
}

// sharedTxOpen reports whether a transaction is open on a pool of one
// connection, as the sessions sharing it last saw.
func (d *DB) sharedTxOpen() bool {
	state, _ := d.SharedTx()
	return state != TxNone
}

// ErrBackupInTransaction refuses a DuckDB backup while a transaction is
// open on the connection, which all its editors share: EXPORT DATABASE
// would write its uncommitted rows, and a failed one can abort it.
var ErrBackupInTransaction = errors.New("a transaction is open on the connection, which its editors share: commit it or roll it back, then back up")

// BackupDuckDB runs the statement of a DuckDB backup PlanBackup planned,
// refused while a transaction is open (ErrBackupInTransaction). Holding
// the one connection, no editor's statement comes between the check and
// the export.
func BackupDuckDB(ctx context.Context, d *DB, statement string) error {
	if d.sharedTxOpen() {
		return ErrBackupInTransaction
	}
	conn, err := d.SQL.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if state, ok := readTxState(ctx, d.Config.Engine, conn); d.sharedTxOpen() || ok && state != TxNone {
		return ErrBackupInTransaction
	}
	_, err = conn.ExecContext(ctx, statement)
	return err
}

// RestoreDuckDB runs a DuckDB restore PlanRestore planned: it imports the
// backup folder into run.Stage, in a DuckDB of its own that reaches no file
// outside the folder, then runs run.Statements on the connection, which
// attach the stage, copy what it holds and detach it. The stage is removed
// however the restore ends.
func RestoreDuckDB(ctx context.Context, d *DB, run ToolRun) error {
	if run.Import == "" || run.Stage == "" || len(run.Statements) != 3 {
		return errors.New("not a planned DuckDB restore")
	}
	if d.sharedTxOpen() {
		return ErrRestoreInTransaction
	}
	dir := filepath.Dir(run.Stage)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := importSandboxed(ctx, run.Import, run.Stage); err != nil {
		return err
	}
	// Holding the one connection, no editor's statement comes between
	// the check and the copy. The copy attaches outside any transaction:
	// inside one, COPY FROM DATABASE copies nothing.
	conn, err := d.SQL.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if state, ok := readTxState(ctx, d.Config.Engine, conn); d.sharedTxOpen() || ok && state != TxNone {
		return ErrRestoreInTransaction
	}
	attach, copyAll, detach := run.Statements[0], run.Statements[1], run.Statements[2]
	if _, err := conn.ExecContext(ctx, attach); err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, copyAll)
	// Detached however the copy ended, even cancelled, for the stage to
	// be removed.
	detachCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, derr := conn.ExecContext(detachCtx, detach); err == nil {
		err = derr
	}
	return err
}

// importSandboxed imports a DuckDB backup folder into a new database at
// stage, in a DuckDB that reaches only the folder: its schema.sql runs as
// it is.
func importSandboxed(ctx context.Context, folder, stage string) error {
	sandbox, err := sql.Open("duckdb", stage)
	if err != nil {
		return err
	}
	defer sandbox.Close()
	conn, err := sandbox.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	// In this order: the allowed directories are set while external access
	// is on, and the locked configuration keeps schema.sql from changing
	// either.
	for _, q := range []string{
		"SET allowed_directories = [" + Literal(DuckDB, folder) + "]",
		"SET enable_external_access = false",
		"SET lock_configuration = true",
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	if _, err := conn.ExecContext(ctx, "IMPORT DATABASE "+Literal(DuckDB, folder)); err != nil {
		var de *duckdb.Error
		if errors.As(err, &de) && de.Type == duckdb.ErrorTypePermission {
			return fmt.Errorf("the backup's schema.sql reaches a file outside its folder, which a restore does not allow; a view reading a file elsewhere cannot be restored: remove the view from schema.sql, restore, then make it again (%w)", err)
		}
		return err
	}
	// Closed before the connection attaches the stage: one file open in
	// two DuckDBs of one process is not safe.
	conn.Close()
	return sandbox.Close()
}
