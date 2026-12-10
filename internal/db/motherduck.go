package db

import (
	"cmp"
	"context"
	"crypto/tls"
	"database/sql"
	"fmt"
	"net/url"
	"strings"
)

// motherduckDefaultDatabase is the database MotherDuck makes for every
// account, which a connection to all of them works in.
const motherduckDefaultDatabase = "my_db"

// motherduckDialect is DuckDB's Dialect but for the engine it names, so
// that the rules found through it are MotherDuck's.
type motherduckDialect struct{ duckdbDialect }

func (motherduckDialect) Engine() Engine { return MotherDuck }

// motherduckEngine is MotherDuck, reached through its DuckDB extension: a
// private in-memory DuckDB attaches the account's databases, md:, or one
// of them, md:name, and uses it, so DuckDB's rules hold but for how it is
// reached and what the service enforces.
type motherduckEngine struct{ duckdbEngine }

var (
	_ SQLRules     = motherduckEngine{}
	_ remoteDuckDB = motherduckEngine{}
)

func (motherduckEngine) Engine() Engine       { return MotherDuck }
func (motherduckEngine) dialect() Dialect     { return motherduckDialect{} }
func (motherduckEngine) Label() string        { return "MotherDuck" }
func (motherduckEngine) Mark() string         { return "MD" }
func (motherduckEngine) ColorHex() string     { return "#3a3a3a" }
func (motherduckEngine) urlSchemes() []string { return []string{"md"} }

// DatabaseField: one database of the account, or all of them.
func (motherduckEngine) DatabaseField() (string, string) { return "Database", "all databases" }

func (motherduckEngine) FileExtensions() []string { return nil }

// ServerEnforcesReadOnly: the app's check alone, but for a read-scaling
// token, which MotherDuck holds read-only itself.
func (motherduckEngine) ServerEnforcesReadOnly() bool { return false }

func (motherduckEngine) ConnectionFields() ConnectionFields {
	return ConnectionFields{Token: true, TokenRequired: true, KeepsAlive: true, NoHost: true,
		TokenNote: "A read-scaling token is read-only on MotherDuck's side too."}
}

func (motherduckEngine) CreateFile(context.Context, string) error { return noFileError(MotherDuck) }

func (motherduckEngine) identify(context.Context, *sql.DB) (Engine, string, error) {
	return MotherDuck, "", nil
}

// connectExtensions: LOAD motherduck downloads its motherduck_impl too,
// as the download that installs it loads it.
func (motherduckEngine) connectExtensions() []string { return []string{"motherduck"} }

// open refuses a connection without a token, which the extension would
// otherwise look for in the environment, or ask a browser for.
func (m motherduckEngine) open(ctx context.Context, cfg Config, ep endpoint, _ *tls.Config, w wire) (openedPool, error) {
	if cfg.Password == "" {
		return openedPool{}, &remoteError{msg: "MotherDuck needs a token", kind: ProblemPasswordRequired}
	}
	return openRemoteDuckDB(ctx, cfg, ep, w, m)
}

// attach: MotherDuck takes no secret for its token, only the setting,
// which DuckDB shows redacted, and which is each connection's own.
func (motherduckEngine) attach(cfg Config, _ endpoint) remoteAttach {
	name := strings.TrimSpace(cfg.Database)
	return remoteAttach{
		setup: []string{
			"LOAD motherduck",
			"SET motherduck_token = " + Literal(DuckDB, cfg.Password),
			"ATTACH IF NOT EXISTS " + Literal(DuckDB, "md:"+name),
		},
		use: cmp.Or(name, motherduckDefaultDatabase),
	}
}

func (motherduckEngine) tlsState(context.Context, *sql.DB, Config, *tls.Config) string {
	return tlsWord(true)
}

// defaultTLS: MotherDuck's extension always speaks TLS, verified.
func (motherduckEngine) defaultTLS(Config) TLSMode { return TLSVerifyFull }

// checkConfig: a database name is a name, so that no token or option
// rides in it as md:name?motherduck_token=… would; and nothing of a host,
// which a shared file may carry but the extension would not use.
func (motherduckEngine) checkConfig(c *Config) []string {
	var errs []string
	if strings.ContainsAny(c.Database, "?:#/&") {
		errs = append(errs, "a MotherDuck database is named by its name alone")
	}
	if c.Host != "" || c.Port != 0 || c.SSH.Enabled || c.Proxy.Kind != "" {
		errs = append(errs, "MotherDuck is reached by its name alone: no host, SSH tunnel or proxy")
	}
	if c.CAFile != "" || c.CertFile != "" || c.KeyFile != "" || c.TLSFingerprint != "" {
		errs = append(errs, "MotherDuck's certificate is checked against the system's: no certificate files or pin")
	}
	if c.TLS != "" && c.TLS != TLSVerifyFull {
		errs = append(errs, "MotherDuck is reached over TLS, verified")
	}
	return errs
}

// readURL reads md:name, as DuckDB names a MotherDuck database.
func (motherduckEngine) readURL(cfg *Config, u *url.URL) error {
	if u.RawQuery != "" {
		return fmt.Errorf("an md: URL's options, as its token, are not taken: give the token in the form")
	}
	if u.Opaque == "" && (u.Host != "" || u.User != nil || u.Path != "") {
		return fmt.Errorf("a MotherDuck URL is md: or md:name, with no host")
	}
	cfg.Database = u.Opaque
	return nil
}

// BackupFormats: none, as EXPORT DATABASE would write through MotherDuck.
func (motherduckEngine) BackupFormats() []BackupFormat { return nil }
