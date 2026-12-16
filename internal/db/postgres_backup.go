package db

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func (postgresEngine) BackupFormats() []BackupFormat {
	return []BackupFormat{BackupArchive, BackupSQL}
}

func (postgresEngine) PlanBackup(ctx context.Context, d *DB, o BackupOptions) (ToolRun, error) {
	return planPgDump(ctx, d, o)
}

// planPgDump is how pg_dump backs up a database of PostgreSQL's family.
func planPgDump(ctx context.Context, d *DB, o BackupOptions) (ToolRun, error) {
	return planPostgresDump(ctx, d, o, "pg_dump")
}

// planPostgresDump is how tool, pg_dump or one taking its options, backs
// up a database of PostgreSQL's family.
func planPostgresDump(ctx context.Context, d *DB, o BackupOptions, tool string) (ToolRun, error) {
	if err := backupOptionsError(d.Config.Engine, o); err != nil {
		return ToolRun{}, err
	}
	run, err := postgresTool(ctx, d, tool, o.Database)
	if err != nil {
		return run, err
	}
	format := "custom"
	if o.Format == BackupSQL {
		format = "plain"
	}
	run.Argv = append(run.Argv, "--format", format, "--file", o.Path, "--verbose")
	run.Argv = append(run.Argv, contentFlag(o.Content, "--schema-only", "--data-only")...)
	return run, nil
}

// PlanRestore: YugabyteDB's differs, without --single-transaction, and
// TimescaleDB's runs between its pre- and post-restore calls.
func (postgresEngine) PlanRestore(ctx context.Context, d *DB, database, path string, clean bool) (ToolRun, error) {
	run, err := postgresTool(ctx, d, "pg_restore", database)
	if err != nil {
		return run, err
	}
	run.Argv = append(run.Argv, "--verbose", "--single-transaction", "--exit-on-error")
	if clean {
		run.Argv = append(run.Argv, "--clean", "--if-exists")
	}
	// After --, an archive named as an option is the archive.
	run.Argv = append(run.Argv, "--", path)
	return run, nil
}

func (postgresEngine) BackupNote(restore bool) string {
	return backupNoteFor(restore,
		"A .dump of pg_dump, or a SQL file.",
		"pg_dump writes it, reaching the server as the connection does; it must be installed, of the server's version or later.")
}

func (postgresEngine) BackupChoices() BackupChoices {
	return BackupChoices{Content: true, Clean: true}
}

func (postgresEngine) BackupScope() BackupScope        { return BackupScopeDatabase }
func (postgresEngine) backupToolChecksCAOnly(*DB) bool { return false }

func (postgresEngine) MaintenanceCommands(quotedTable string) []MaintenanceCommand {
	return []MaintenanceCommand{
		{"Vacuum", "VACUUM " + quotedTable},
		{"Vacuum and Analyze", "VACUUM ANALYZE " + quotedTable},
		{"Analyze", "ANALYZE " + quotedTable},
		{"Reindex (locks writes)", "REINDEX TABLE " + quotedTable},
		{"Vacuum Full (locks reads and writes)", "VACUUM FULL " + quotedTable},
	}
}

// pgSystemRoots is the first PostgreSQL whose libpq reads
// sslrootcert=system as the system's certificate authorities.
const pgSystemRoots = 16

// postgresTool is a PostgreSQL tool's command reaching a database of the
// connection as the app does: through its tunnel or proxy, by libpq's
// hostaddr, while TLS checks the server's own name.
func postgresTool(ctx context.Context, d *DB, tool, database string) (ToolRun, error) {
	cfg := d.Config
	if database == "" {
		database = cfg.Database
	}
	roots := ""
	switch {
	case cfg.CAFile != "":
		roots = ExpandPath(cfg.CAFile)
	case cfg.TLS == TLSVerifyFull:
		// The system's authorities, as the app trusts, rather than
		// whatever ~/.postgresql/root.crt holds.
		if major, ok := pgToolVersion(ctx, tool); ok && major < pgSystemRoots {
			return ToolRun{}, fmt.Errorf("%s %d cannot check the server's certificate against the system's certificate authorities, as verify-full without a CA file needs: set the connection's CA file, or install %s %d or later", tool, major, tool, pgSystemRoots)
		}
		roots = "system"
	}
	pw, err := password(ctx, cfg)
	if err != nil {
		return ToolRun{}, err
	}
	host, port := d.Address()
	// The name is a value of a connection string, quoted: a bare --dbname
	// holding = or starting postgresql:// is read as a connection string
	// of its own, which can name another server.
	conninfo := "dbname='" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(database) + "'"
	run := ToolRun{Argv: []string{tool, "--host", cfg.Host, "--port", strconv.Itoa(port), "--username", cfg.User, "--dbname", conninfo, "--no-password"}}
	// The connection's password alone, never one ~/.pgpass holds.
	run.Env = append(run.Env, "PGAPPNAME="+appName, "PGPASSFILE="+os.DevNull)
	if host != cfg.Host {
		run.Env = append(run.Env, "PGHOSTADDR="+host)
	}
	if pw != "" {
		run.Env = append(run.Env, "PGPASSWORD="+pw)
	}
	mode := map[TLSMode]string{"": "disable", TLSDisable: "disable", TLSPrefer: "prefer", TLSRequire: "require", TLSVerifyFull: "verify-full"}[cfg.TLS]
	run.Env = append(run.Env, "PGSSLMODE="+mode)
	if cfg.TLS == TLSPrefer || cfg.TLS == TLSRequire {
		// As the app's own connections: libpq 16 and later refuse to send
		// the password as it is; older ones ignore the variable.
		run.Env = append(run.Env, "PGREQUIREAUTH=!password")
	}
	if roots != "" {
		run.Env = append(run.Env, "PGSSLROOTCERT="+roots)
	}
	if cfg.CertFile != "" {
		run.Env = append(run.Env, "PGSSLCERT="+ExpandPath(cfg.CertFile), "PGSSLKEY="+ExpandPath(cfg.KeyFile))
	} else {
		// libpq 16 and later otherwise read ~/.postgresql/postgresql.crt;
		// older ones ignore the variable.
		run.Env = append(run.Env, "PGSSLCERTMODE=disable")
	}
	return run, nil
}

// pgVersionPattern reads a tool's major version: YugabyteDB's ysql_dump
// says its version as YSQL's.
var pgVersionPattern = regexp.MustCompile(`\((?:PostgreSQL|YSQL)\) (\d+)`)

// pgToolVersion is the major version of an installed PostgreSQL tool, as
// its --version says; ok is false when it is not installed or does not
// say.
func pgToolVersion(ctx context.Context, tool string) (major int, ok bool) {
	path, err := exec.LookPath(tool)
	if err != nil {
		return 0, false
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "--version").Output()
	if err != nil {
		return 0, false
	}
	m := pgVersionPattern.FindSubmatch(out)
	if m == nil {
		return 0, false
	}
	major, err = strconv.Atoi(string(m[1]))
	return major, err == nil
}
