package db

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

func (mysqlEngine) BackupFormats() []BackupFormat { return []BackupFormat{BackupSQL} }

func (mysqlEngine) PlanBackup(ctx context.Context, d *DB, o BackupOptions) (ToolRun, error) {
	return planMySQLDump(ctx, d, o, "mysqldump", mysqlClientFlags, true)
}

// planMySQLDump plans the backup of a schema by mysqldump, or a tool that
// takes its options, flags writing how the tool connects; snapshot reads
// the data in one transaction, as one moment's.
func planMySQLDump(ctx context.Context, d *DB, o BackupOptions, tool string, flags func(*DB) []string, snapshot bool) (ToolRun, error) {
	if err := backupOptionsError(d.Config.Engine, o); err != nil {
		return ToolRun{}, err
	}
	run, err := mysqlTool(ctx, d, tool, flags)
	if err != nil {
		return run, err
	}
	database := o.Database
	if database == "" {
		database = d.Config.Database
	}
	if database == "" {
		return ToolRun{}, errors.New("choose the database to back up")
	}
	if snapshot {
		run.Argv = append(run.Argv, "--single-transaction")
	}
	run.Argv = append(run.Argv, "--routines", "--triggers", "--events", "--verbose", "--result-file="+o.Path)
	run.Argv = append(run.Argv, contentFlag(o.Content, "--no-data", "--no-create-info")...)
	// After --, a schema named as an option, as -Ar/tmp/x.sql, is a
	// name.
	run.Argv = append(run.Argv, "--databases", "--", database)
	return run, nil
}

func (mysqlEngine) PlanRestore(_ context.Context, d *DB, _, _ string, _ bool) (ToolRun, error) {
	return ToolRun{}, restoreWithRunSQLFileError(d.Config.Engine)
}

func (mysqlEngine) BackupNote(restore bool) string {
	return backupNoteFor(restore, sqlFileRestoreNote, mysqldumpBackupNote)
}

func (mysqlEngine) BackupChoices() BackupChoices { return BackupChoices{Content: true} }
func (mysqlEngine) BackupScope() BackupScope     { return BackupScopeSchema }

func (mysqlEngine) backupToolChecksCAOnly(d *DB) bool {
	host, _ := d.Address()
	return d.Config.TLS == TLSVerifyFull && host != d.Config.Host
}

func (mysqlEngine) MaintenanceCommands(quotedTable string) []MaintenanceCommand {
	return []MaintenanceCommand{
		{"Analyze", "ANALYZE TABLE " + quotedTable},
		{"Optimize (rebuilds the table)", "OPTIMIZE TABLE " + quotedTable},
		{"Check", "CHECK TABLE " + quotedTable},
	}
}

// MysqldumpChecksCAOnly reports whether mysqldump, under verify-full,
// checks the server's certificate against the CA file alone: through an
// SSH tunnel or a proxy the address it dials is not the server's name,
// and it has no option to name the server.
func MysqldumpChecksCAOnly(d *DB) bool {
	r, ok := d.rules()
	return ok && r.backupToolChecksCAOnly(d)
}

// mysqlTool is a MySQL or MariaDB tool's command reaching the
// connection's server as the app does, flags writing how; its password
// goes in an option file for it alone.
func mysqlTool(ctx context.Context, d *DB, tool string, flags func(*DB) []string) (ToolRun, error) {
	cfg := d.Config
	if cfg.TLS == TLSVerifyFull && cfg.CAFile == "" {
		// VERIFY_CA and VERIFY_IDENTITY need --ssl-ca: the MySQL tools
		// never trust the system's authorities.
		return ToolRun{}, fmt.Errorf("%s checks the server's certificate only against a CA file, and the connection names none: set its CA file to back up under verify-full", tool)
	}
	pw, err := password(ctx, cfg)
	if err != nil {
		return ToolRun{}, err
	}
	host, port := d.Address()
	run := ToolRun{Argv: []string{tool, "--host=" + host, "--port=" + strconv.Itoa(port), "--protocol=TCP", "--user=" + cfg.User}}
	run.Argv = append(run.Argv, flags(d)...)
	if pw != "" {
		if strings.ContainsAny(pw, "\r\n\x00") {
			return ToolRun{}, fmt.Errorf("%s cannot take a password holding a newline or NUL byte in its option file", tool)
		}
		// An option file's value is quoted, its quotes and backslashes
		// escaped.
		run.MySQLDefaults = "[client]\npassword=\"" + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(pw) + "\"\n"
	}
	return run, nil
}

// mysqlClientFlags are how MySQL's tools connect as the connection does:
// its TLS, certificates and clear-text password.
func mysqlClientFlags(d *DB) []string {
	cfg := d.Config
	var argv []string
	switch cfg.TLS {
	case "", TLSDisable:
		argv = append(argv, "--ssl-mode=DISABLED")
	case TLSPrefer:
		argv = append(argv, "--ssl-mode=PREFERRED")
	case TLSRequire:
		argv = append(argv, "--ssl-mode=REQUIRED")
	case TLSVerifyFull:
		if MysqldumpChecksCAOnly(d) {
			argv = append(argv, "--ssl-mode=VERIFY_CA")
		} else {
			argv = append(argv, "--ssl-mode=VERIFY_IDENTITY")
		}
	}
	argv = append(argv, clientCertificateFlags(cfg)...)
	if cfg.ClearTextPassword || cfg.Identity != "" {
		argv = append(argv, "--enable-cleartext-plugin")
	}
	return argv
}
