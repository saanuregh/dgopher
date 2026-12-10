package db

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// BackupFormat is the form a backup is written in.
type BackupFormat string

const (
	// BackupSQL is the statements making the database again, in a file,
	// which Run SQL File restores.
	BackupSQL BackupFormat = "sql"
	// BackupArchive is PostgreSQL's custom format, which pg_restore
	// restores, all or in part.
	BackupArchive BackupFormat = "archive"
	// BackupCopy is a copy of a SQLite database, consistent as of when it
	// was made.
	BackupCopy BackupFormat = "copy"
	// BackupParquet is a folder of a DuckDB database's schema and its
	// tables' rows in Parquet files, which IMPORT DATABASE restores.
	BackupParquet BackupFormat = "parquet"
	// BackupBacpac is a SQL Server database's schema and rows in a BACPAC
	// file, which sqlpackage writes and imports.
	BackupBacpac BackupFormat = "bacpac"
	// BackupServerFile is SQL Server's BACKUP DATABASE into a file on the
	// server's disk, which RESTORE DATABASE restores.
	BackupServerFile BackupFormat = "server"
	// BackupDataPump is an Oracle schema in a dump file on the server,
	// which Data Pump's expdp writes and impdp imports.
	BackupDataPump BackupFormat = "datapump"
)

// Label names a format.
func (f BackupFormat) Label() string {
	switch f {
	case BackupSQL:
		return "SQL file"
	case BackupArchive:
		return "pg_dump archive"
	case BackupCopy:
		return "Copy of the database"
	case BackupParquet:
		return "Folder of Parquet files"
	case BackupBacpac:
		return "BACPAC file"
	case BackupServerFile:
		return "Backup file on the server"
	case BackupDataPump:
		return "Data Pump file on the server"
	}
	return string(f)
}

// OnServer reports whether a format's file is on the server's disk, at a
// path the server reads, which this computer cannot choose.
func (f BackupFormat) OnServer() bool { return f == BackupServerFile || f == BackupDataPump }

// BackupContent is what of a database a backup keeps.
type BackupContent int

const (
	BackupAll BackupContent = iota
	BackupSchemaOnly
	BackupDataOnly
)

// BackupOptions say what a backup writes, and where.
type BackupOptions struct {
	Format   BackupFormat
	Content  BackupContent
	Database string // PostgreSQL's database, or MySQL's schema; "" for the connection's
	Path     string // the file, or DuckDB's folder
}

// ToolRun is how a backup or a restore runs (RunPlanned): a tool's
// command, a statement on the connection, or a DuckDB restore
// (RestoreDuckDB), between steps of its own.
type ToolRun struct {
	Argv []string
	// Env is added to the tool's environment: passwords go there, or in
	// MySQLDefaults, never on its command line.
	Env []string
	// MySQLDefaults, when set, is an option file the tool reads first,
	// written for it alone.
	MySQLDefaults string
	// ArgsFile, when set, holds arguments, one a line, in a file written
	// for the tool alone, named after the others behind ArgsFilePrefix:
	// sqlpackage's connection, with its password.
	ArgsFile string
	// ArgsFilePrefix is how the tool is told the file's name: "@" when
	// empty, as sqlpackage reads it; "parfile=" for Oracle's Data Pump.
	ArgsFilePrefix string
	Statement      string
	// StatementDatabase is the database Statement runs on, "" for the one
	// the run backs up or restores into.
	StatementDatabase string
	// Import is a DuckDB backup folder, which RestoreDuckDB imports into
	// Stage, a database of its own, before Statements copy what it made
	// into the connection's.
	Import     string
	Stage      string
	Statements []string
	// Before and After run before the run and after it, After even when
	// Before or the run fails, unless the server refused the first Before
	// step for want of a privilege, which changed nothing. Undo runs when
	// an After step fails, to undo what Before did another way.
	Before, After, Undo []RunStep
	// Warning, when set, is asked about before the run.
	Warning string
}

// RunStep is a statement a run runs before or after its work, on a
// connection of its own, closed after it.
type RunStep struct {
	SQL string
	// Database is the database it runs on; "" for the one the run backs
	// up or restores into.
	Database string
	// Needs says what the step needs that a user may lack, told when the
	// server refuses it for want of a privilege.
	Needs string
}

// Shown is the run as the app shows and audits it, without its secrets.
func (r ToolRun) Shown() string {
	run := strings.Join(r.Argv, " ")
	switch {
	case len(r.Statements) > 0:
		run = strings.Join(r.Statements, ";\n")
	case r.Statement != "":
		run = r.Statement
	}
	return strings.Join(append(append(stepsSQL(r.Before), run), stepsSQL(r.After)...), ";\n")
}

// stepsSQL are the statements of steps.
func stepsSQL(steps []RunStep) []string {
	out := make([]string, len(steps))
	for i, s := range steps {
		out[i] = s.SQL
	}
	return out
}

// Address is where a tool reaches the server: the local port of its SSH
// tunnel or proxy, else its host and port.
func (d *DB) Address() (string, int) {
	if d.route != nil {
		return "127.0.0.1", d.route.LocalPort()
	}
	return d.Config.Host, d.Config.port()
}

// password is what a tool logs in with: the connection's password, or its
// cloud identity's token.
func password(ctx context.Context, cfg Config) (string, error) {
	if cfg.Identity != "" {
		return identityToken(ctx, cfg)
	}
	return cfg.Password, nil
}

// PlanBackup is how the backup of a database of a connection runs.
func PlanBackup(ctx context.Context, d *DB, o BackupOptions) (ToolRun, error) {
	if r, ok := SQL(d.Config.Engine); ok {
		return r.PlanBackup(ctx, d, o)
	}
	return ToolRun{}, backupOptionsError(d.Config.Engine, o)
}

// backupOptionsError says what of a backup's options the engine cannot
// take.
func backupOptionsError(e Engine, o BackupOptions) error {
	var formats []BackupFormat
	if r, ok := SQL(e); ok {
		formats = r.BackupFormats()
	}
	if !slices.Contains(formats, o.Format) {
		return fmt.Errorf("%s backs up as %v", e.Label(), formats)
	}
	if strings.TrimSpace(o.Path) == "" {
		return errors.New("choose where the backup goes")
	}
	return nil
}

func contentFlag(c BackupContent, schemaOnly, dataOnly string) []string {
	switch c {
	case BackupSchemaOnly:
		return []string{schemaOnly}
	case BackupDataOnly:
		return []string{dataOnly}
	}
	return nil
}

// PlanRestore is how a backup restores into a database of a connection:
// a pg_dump archive with pg_restore, DuckDB's folder with RestoreDuckDB.
// clean drops what the archive makes before making it. A SQL file
// restores with Run SQL File instead.
func PlanRestore(ctx context.Context, d *DB, database, path string, clean bool) (ToolRun, error) {
	if r, ok := SQL(d.Config.Engine); ok {
		return r.PlanRestore(ctx, d, database, path, clean)
	}
	return ToolRun{}, restoreWithRunSQLFileError(d.Config.Engine)
}

// restoreWithRunSQLFileError is PlanRestore's error for an engine whose
// backups are SQL files.
func restoreWithRunSQLFileError(e Engine) error {
	return fmt.Errorf("%s restores a SQL file with Run SQL File", e.Label())
}

// IsArchive reports whether a file is a pg_dump archive, which pg_restore
// reads, rather than SQL.
func IsArchive(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 5)
	n, _ := f.Read(head)
	return string(head[:n]) == "PGDMP"
}

// clientCertificateFlags name the connection's CA, certificate and key
// files to a MySQL or MariaDB tool.
func clientCertificateFlags(cfg Config) []string {
	var argv []string
	if cfg.CAFile != "" {
		argv = append(argv, "--ssl-ca="+ExpandPath(cfg.CAFile))
	}
	if cfg.CertFile != "" {
		argv = append(argv, "--ssl-cert="+ExpandPath(cfg.CertFile), "--ssl-key="+ExpandPath(cfg.KeyFile))
	}
	return argv
}

// toolEnv is the environment a tool runs in: the app's, without the
// variables the PostgreSQL and MySQL clients read, which would choose
// where it connects and what it sends there, as PGPASSWORD, PGSERVICE or
// MYSQL_PWD; the tool's own are added after.
func toolEnv(environ []string) []string {
	return slices.DeleteFunc(slices.Clone(environ), func(kv string) bool {
		return strings.HasPrefix(kv, "PG") || strings.HasPrefix(kv, "MYSQL_") || strings.HasPrefix(kv, "LIBMYSQL_")
	})
}

// RunTool runs a tool's command, telling each line it writes to its
// standard error, as pg_dump's progress; it stops when ctx ends.
func RunTool(ctx context.Context, run ToolRun, line func(string)) error {
	if len(run.Argv) == 0 {
		return errors.New("no command")
	}
	path, err := exec.LookPath(run.Argv[0])
	if err != nil {
		return &toolMissingError{tool: run.Argv[0], err: err}
	}
	args := slices.Clone(run.Argv[1:])
	if run.MySQLDefaults != "" {
		name, err := writePrivateFile("dgopher-*.cnf", run.MySQLDefaults)
		if err != nil {
			return err
		}
		defer os.Remove(name)
		// MySQL reads it only as the first option; it alone, not the
		// user's ~/.my.cnf, whose password is for some other server.
		args = append([]string{"--defaults-file=" + name}, args...)
	} else if base := filepath.Base(run.Argv[0]); strings.HasPrefix(base, "mysql") || strings.HasPrefix(base, "mariadb") {
		args = append([]string{"--no-defaults"}, args...)
	}
	if run.ArgsFile != "" {
		name, err := writePrivateFile("dgopher-*.args", run.ArgsFile)
		if err != nil {
			return err
		}
		defer os.Remove(name)
		args = append(args, cmp.Or(run.ArgsFilePrefix, "@")+name)
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = append(toolEnv(os.Environ()), run.Env...)
	cmd.WaitDelay = 5 * time.Second
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	var last []string
	scan := bufio.NewScanner(stderr)
	scan.Buffer(nil, 16<<20)
	for scan.Scan() {
		text := scan.Text()
		line(text)
		last = append(last, text)
		if len(last) > 5 {
			last = last[1:]
		}
	}
	if err := scan.Err(); err != nil {
		// The tool's success does not depend on its messages, so this is
		// shown rather than returned; the rest is drained so a full pipe
		// cannot block the tool.
		line(fmt.Sprintf("Could not read the rest of %s's messages: %v", run.Argv[0], err))
		_, _ = io.Copy(io.Discard, stderr)
	}
	err = cmd.Wait()
	switch {
	case ctx.Err() != nil && err != nil:
		return fmt.Errorf("cancelled (%w); %s: %w: %s", context.Cause(ctx), run.Argv[0], err, strings.Join(last, " "))
	case ctx.Err() != nil:
		return fmt.Errorf("cancelled (%w)", context.Cause(ctx))
	case err != nil:
		return fmt.Errorf("%s: %w: %s", run.Argv[0], err, strings.Join(last, " "))
	}
	return nil
}

// toolMissingError reports a backup tool that is not installed; it
// unwraps to the lookup's error, such as exec.ErrNotFound.
type toolMissingError struct {
	tool string
	err  error
}

func (e *toolMissingError) Error() string {
	return e.tool + " is not installed, or not on the PATH: install it to back up or restore this database"
}

func (e *toolMissingError) Unwrap() error { return e.err }

// writePrivateFile writes text into a new temporary file only its owner
// reads, named after pattern, and returns its name.
func writePrivateFile(pattern, text string) (string, error) {
	f, err := os.CreateTemp("", pattern)
	if err != nil {
		return "", err
	}
	err = f.Chmod(0o600)
	if err == nil {
		_, err = f.WriteString(text)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// AfterStepsWait is how long a run's After and Undo steps may take in
// all, which run even when the run was stopped.
const AfterStepsWait = 30 * time.Second

// RunPlanned runs a planned backup or restore: its Before steps, then the
// DuckDB import, the statement or the tool, then its After steps, and Undo
// should one of them fail. pool gives the database the run backs up or
// restores into, asked for only when the run needs it; line is told each
// line the tool writes. After the steps, no connection of the pool opened
// before or during them is used again: they may hold what the steps set.
func RunPlanned(ctx context.Context, run ToolRun, pool func(context.Context) (*DB, error), line func(string)) error {
	var d *DB
	database := func(ctx context.Context) (*DB, error) {
		if d != nil {
			return d, nil
		}
		var err error
		d, err = pool(ctx)
		return d, err
	}
	refused, err := runSteps(ctx, database, run.Before)
	if err == nil {
		err = runPlannedWork(ctx, run, database, line)
	}
	if len(run.After) > 0 && !refused {
		actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), AfterStepsWait)
		defer cancel()
		_, aerr := runSteps(actx, database, run.After)
		if aerr != nil && len(run.Undo) > 0 {
			undo := strings.Join(stepsSQL(run.Undo), "; ")
			if _, uerr := runSteps(actx, database, run.Undo); uerr != nil {
				aerr = fmt.Errorf("%w; undoing what came before failed too (%w): run %s", aerr, uerr, undo)
			} else {
				aerr = fmt.Errorf("%w; DGopher ran %s instead", aerr, undo)
			}
		}
		err = errors.Join(err, aerr)
	}
	if d != nil && len(run.Before)+len(run.After) > 0 {
		d.RetireConnections()
	}
	return err
}

// runPlannedWork runs what a plan runs between its steps.
func runPlannedWork(ctx context.Context, run ToolRun, database func(context.Context) (*DB, error), line func(string)) error {
	if run.Import == "" && run.Statement == "" {
		return RunTool(ctx, run, line)
	}
	d, err := database(ctx)
	if err == nil && run.StatementDatabase != "" {
		d, err = d.Database(ctx, run.StatementDatabase)
	}
	switch {
	case err != nil:
		return err
	case run.Import != "":
		return RestoreDuckDB(ctx, d, run)
	}
	if r, ok := SQL(d.Config.Engine); ok && r.BackupChoices().Folder {
		return BackupDuckDB(ctx, d, run.Statement)
	}
	_, err = d.SQL.ExecContext(ctx, run.Statement)
	return err
}

// runSteps runs steps in order, each on a connection of its own to its
// database, closed after, up to the first that fails; refused reports that
// the server refused the first for want of a privilege, which then
// changed nothing.
func runSteps(ctx context.Context, database func(context.Context) (*DB, error), steps []RunStep) (refused bool, err error) {
	for i, step := range steps {
		var d *DB
		if d, err = database(ctx); err == nil {
			d, err = d.Database(ctx, step.Database)
		}
		if err == nil {
			err = runStep(ctx, d, step.SQL)
		}
		if err == nil {
			continue
		}
		if !privilegeRefused(err) {
			return false, err
		}
		if step.Needs != "" {
			err = fmt.Errorf("%s (%w)", step.Needs, err)
		}
		return i == 0, err
	}
	return false, nil
}

// runStep runs a statement on a connection of d's own, closed after it
// rather than given back to the pool, with what the statement set; on a
// pool of one connection, on that one.
func runStep(ctx context.Context, d *DB, statement string) error {
	if d.single {
		_, err := d.SQL.ExecContext(ctx, statement)
		return err
	}
	conn, err := d.SQL.Conn(ctx)
	if err != nil {
		return err
	}
	defer discard(conn)
	_, err = conn.ExecContext(ctx, statement)
	return err
}
