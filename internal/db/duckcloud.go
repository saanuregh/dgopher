package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"

	secrets "dgopher/internal/redact"

	"github.com/duckdb/duckdb-go/v2"
)

// CloudAccess is what a DuckDB connection may read beyond local files;
// set by the app before connecting, never saved.
type CloudAccess struct {
	Allowed bool
	// Secrets are CREATE OR REPLACE SECRET statements, run at each
	// connection of the pool.
	Secrets []string
}

// duckDBLockDown is the DSN every DuckDB database opens with: it never
// downloads an extension unasked, and never reads or writes the secrets
// kept under ~/.duckdb. Both must be set before the secret manager is
// first used, so they cannot wait for the init hook.
const duckDBLockDown = "allow_persistent_secrets=false&autoinstall_known_extensions=false"

// remoteFileSystems are the file systems that read beyond the computer.
// DuckDB refuses them in the DSN but takes them as a SET, which a typed
// SET cannot undo; it also holds for one whose extension loads later.
const remoteFileSystems = "HTTPFileSystem,S3FileSystem,AzureBlobStorageFileSystem,AzureDfsStorageFileSystem,HuggingFaceFileSystem"

// duckDBConnector opens the DuckDB database at path (":memory:" for
// none) locked down, with cloud access as access allows.
func duckDBConnector(path string, readOnly bool, access *CloudAccess) (*duckdb.Connector, error) {
	dsn := path + "?" + duckDBLockDown
	// DuckDB finds its home through the C runtime, which on Windows keeps
	// the environment as it was at start: name the one Go sees.
	if home, err := os.UserHomeDir(); err == nil {
		dsn += "&home_directory=" + url.QueryEscape(home)
	}
	if readOnly {
		dsn += "&access_mode=READ_ONLY"
	}
	return duckdb.NewConnector(dsn, duckDBInit(access))
}

// duckDBInit is the driver's hook, run on each new connection before any
// other statement. What it runs never passes the wire recorder, so it
// reaches neither the history nor the audit log.
func duckDBInit(access *CloudAccess) func(driver.ExecerContext) error {
	return func(conn driver.ExecerContext) error {
		ctx := context.Background()
		if access == nil || !access.Allowed {
			_, err := conn.ExecContext(ctx, "SET disabled_filesystems='"+remoteFileSystems+"'", nil)
			return err
		}
		for i, stmt := range access.Secrets {
			_, err := conn.ExecContext(ctx, stmt, nil)
			if _, missing := MissingExtension(err); err == nil || missing {
				// The app learns of a skipped credential from its row.
				continue
			}
			return &secretError{n: i + 1, msg: redactedSecretError(err, stmt)}
		}
		return nil
	}
}

// secretError is a storage credential DuckDB would not load. It keeps
// DuckDB's message only with the statement's secrets hidden, and does not
// wrap DuckDB's error, whose text DescribeError would show whole.
type secretError struct {
	n   int
	msg string
}

func (e *secretError) Error() string {
	return fmt.Sprintf("storage credential %d could not be loaded: %s", e.n, e.msg)
}

// redactedSecretError is err's message without the part DuckDB quotes the
// statement in, and with stmt's secrets hidden.
func redactedSecretError(err error, stmt string) string {
	msg := err.Error()
	if loc := duckLine.FindStringIndex(msg); loc != nil {
		msg = strings.TrimSpace(msg[:loc[0]])
	}
	return secrets.Error(msg, stmt)
}

// Apart opens connections to the pool's DuckDB database outside the
// pool, for the app's own statements on the database, as its storage
// credentials: they run outside the transaction the pool's one connection
// may hold, so its ROLLBACK keeps them and its failure does not fail
// them, and wait for no statement of the pool's. A transaction open on
// the pool sees what they change once it ends. Each connection opens as
// the pool's do, through the init hook, and records what it sends as
// theirs. The caller closes what Apart returns, which leaves the database
// open; it fails for an engine without such connections.
func (d *DB) Apart() (*sql.DB, error) {
	if d.apart == nil {
		return nil, fmt.Errorf("%s has no connections apart from its pool", d.Config.Engine.Label())
	}
	apart := sql.OpenDB(connectOnly{d.apart})
	apart.SetMaxOpenConns(1)
	return apart, nil
}

// connectOnly is a connector without its Close, which for DuckDB's closes
// the database: closing a pool made of it leaves the database open.
type connectOnly struct{ driver.Connector }

// OpenScratchDuckDB opens an in-memory DuckDB, locked down as a
// connection's, for the app's own reads of files and buckets.
func OpenScratchDuckDB(access *CloudAccess) (*sql.DB, error) {
	connector, err := duckDBConnector(":memory:", false, access)
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(connector), nil
}

var (
	installFirst      = regexp.MustCompile(`Install it first using "INSTALL ([a-z0-9_]+)"`)
	requiredExtension = regexp.MustCompile(`required extension '([a-z0-9_]+)`)
	extensionName     = regexp.MustCompile(`^[a-z0-9_]+$`)
)

// MissingExtension names the DuckDB extension err says must be installed
// first, as with autoinstall off DuckDB says it.
func MissingExtension(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	msg := err.Error()
	for _, re := range []*regexp.Regexp{installFirst, requiredExtension} {
		if m := re.FindStringSubmatch(msg); m != nil {
			return m[1], true
		}
	}
	return "", false
}

// InstallExtensions downloads and loads DuckDB's extensions, on one
// connection of d.
func InstallExtensions(ctx context.Context, d *sql.DB, names []string) error {
	for _, name := range names {
		if !extensionName.MatchString(name) {
			return fmt.Errorf("%q is not a DuckDB extension's name", name)
		}
	}
	conn, err := d.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	for _, name := range names {
		for _, verb := range []string{"INSTALL", "LOAD"} {
			if _, err := conn.ExecContext(ctx, verb+" "+name); err != nil {
				return fmt.Errorf("%s %s: %w", verb, name, err)
			}
		}
	}
	return nil
}

// extensionSizes are the download sizes of the extensions cloud files
// need, measured on linux_amd64 for DuckDB v2.0.1: other platforms and
// versions differ a little.
var extensionSizes = map[string]string{"httpfs": "25 MB", "aws": "72 MB", "azure": "26 MB"}

// ExtensionSize is about how much installing a DuckDB extension
// downloads, "" when unknown.
func ExtensionSize(name string) string { return extensionSizes[name] }

// duckMissingExtension names the extension a DuckDB error says is not
// installed, its text whole as the detail: its first line names a path
// in the user's home, and the title should say what is needed.
func duckMissingExtension(info *ErrorInfo, duck *duckdb.Error) {
	if name, ok := MissingExtension(duck); ok {
		info.Message, info.Detail, info.Line, info.Near = "This query needs DuckDB's "+name+" extension", duck.Msg, 0, ""
	}
}

// duckURL is a URL DuckDB quotes in an error about reading it.
var duckURL = regexp.MustCompile(`'((?:https?|s3)://[^']*)'`)

// duckCloudHint is the hint of a DuckDB error about reading beyond the
// computer, "" for any other.
func duckCloudHint(duck *duckdb.Error) string {
	msg := duck.Msg
	if _, ok := MissingExtension(duck); ok {
		return "It isn't built into DGopher, which downloads it only after asking."
	}
	switch {
	case strings.Contains(msg, "Failed to download extension"):
		return "Can't reach extensions.duckdb.org: offline, or a proxy is needed."
	case strings.Contains(msg, "has been disabled by configuration"):
		return "Cloud access is off for this DuckDB connection."
	case strings.Contains(msg, "Failed to get token from ChainedTokenCredential"):
		return "Azure sign-in failed: run `az login`, or check the credential's sign-in."
	case strings.Contains(msg, "(HTTP 403"):
		return "Access denied: the storage credential that signs this URL can't read it."
	case strings.Contains(msg, "Could not resolve hostname"), strings.Contains(msg, "Could not connect to server"),
		strings.Contains(strings.ToLower(msg), "connection refused"):
		if m := duckURL.FindStringSubmatch(msg); m != nil {
			if u, err := url.Parse(m[1]); err == nil && u.Host != "" {
				return "Can't reach " + u.Host + ": offline, or a proxy is needed."
			}
		}
	}
	return ""
}
