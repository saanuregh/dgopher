package db

import (
	"context"
	"crypto/tls"
	"database/sql"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// quackCatalog is the name the server's database is attached by.
const quackCatalog = "remote"

// quackSecret is the name of the secret that holds the token: dg_, as
// the app's storage credentials' (cloudstorage.Credential.SecretName).
const quackSecret = "dg_quack"

// quackDialect is DuckDB's Dialect but for the engine it names, so that
// the rules found through it are Quack's.
type quackDialect struct{ duckdbDialect }

func (quackDialect) Engine() Engine { return Quack }

// quackEngine is a DuckDB server reached over Quack, DuckDB's own
// protocol: a private in-memory DuckDB attaches the server's database
// and uses it, so DuckDB's rules hold but for how it is reached, what the
// server enforces, and what runs where. Every statement runs on the
// server (EXPLAIN shows one "Quack Query By Name" step).
type quackEngine struct{ duckdbEngine }

var (
	_ SQLRules     = quackEngine{}
	_ remoteDuckDB = quackEngine{}
)

func (quackEngine) Engine() Engine       { return Quack }
func (quackEngine) dialect() Dialect     { return quackDialect{} }
func (quackEngine) Label() string        { return "DuckDB server (beta)" }
func (quackEngine) Mark() string         { return "DQ" }
func (quackEngine) ColorHex() string     { return "#a67c00" }
func (quackEngine) DefaultPort() int     { return 9494 }
func (quackEngine) urlSchemes() []string { return []string{"quack"} }

// DatabaseField: the server's database is the one it serves.
func (quackEngine) DatabaseField() (string, string) { return "", "" }

func (quackEngine) FileExtensions() []string { return nil }

// ServerEnforcesReadOnly: Quack has no read-only attach ("READ_ONLY is
// not currently supported for Quack databases"), so the app's check is
// the only one, unless the server's own admin made it read-only.
func (quackEngine) ServerEnforcesReadOnly() bool { return false }

func (quackEngine) ConnectionFields() ConnectionFields {
	return ConnectionFields{Token: true, CertPin: true, KeepsAlive: true}
}

func (quackEngine) CreateFile(context.Context, string) error { return noFileError(Quack) }

func (quackEngine) identify(context.Context, *sql.DB) (Engine, string, error) {
	return Quack, "", nil
}

func (quackEngine) connectExtensions() []string { return []string{"httpfs", "quack"} }

func (q quackEngine) open(ctx context.Context, cfg Config, ep endpoint, _ *tls.Config, w wire) (openedPool, error) {
	return openRemoteDuckDB(ctx, cfg, ep, w, q)
}

// attach signs in with a secret, never the ATTACH's TOKEN, which
// duckdb_databases() would show in its options. DISABLE_SSL is always
// said, as DuckDB would otherwise take a tunnel's 127.0.0.1 for a local
// server and speak plain HTTP.
func (quackEngine) attach(cfg Config, ep endpoint) remoteAttach {
	uri := quackURI(ep)
	var setup []string
	if cfg.Password != "" {
		setup = append(setup, "CREATE SECRET IF NOT EXISTS "+quackSecret+" (TYPE quack, TOKEN "+Literal(DuckDB, cfg.Password)+
			", SCOPE "+Literal(DuckDB, uri)+")")
	}
	useTLS := quackTLS(cfg)
	opts := "DISABLE_SSL " + strconv.FormatBool(!useTLS)
	if useTLS && cfg.TLSFingerprint != "" {
		fp := cfg.TLSFingerprint
		if norm, err := NormalizeFingerprint(fp); err == nil {
			fp = norm
		}
		opts += ", SSL_FINGERPRINT " + Literal(DuckDB, fp)
	}
	setup = append(setup, "ATTACH IF NOT EXISTS "+Literal(DuckDB, uri)+" AS "+quackCatalog+" (TYPE quack, "+opts+")")
	return remoteAttach{setup: setup, use: quackCatalog}
}

// quackURI is the Quack address of a server.
func quackURI(ep endpoint) string {
	return "quack:" + net.JoinHostPort(ep.host, strconv.Itoa(ep.port))
}

// quackTLS reports whether a Quack connection speaks HTTPS.
func quackTLS(cfg Config) bool {
	cfg.Engine = Quack // as the attach and the checks are its, whatever they were given
	return cfg.TLSInEffect() != TLSDisable
}

// defaultTLS: unset, TLS is as DuckDB decides it by the host the user
// named: plain on this computer, verified elsewhere.
func (quackEngine) defaultTLS(cfg Config) TLSMode {
	if IsLoopbackHost(cfg.Host) {
		return TLSDisable
	}
	return TLSVerifyFull
}

// IsLoopbackHost reports a name of this computer, as DuckDB tells them
// when it chooses plain HTTP for a Quack server.
func IsLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func (quackEngine) tlsState(_ context.Context, _ *sql.DB, cfg Config, _ *tls.Config) string {
	return tlsWord(quackTLS(cfg))
}

// checkConfig: DuckDB checks the server itself, against the system's
// certificates or a pinned fingerprint, and takes neither a CA file nor a
// client certificate, nor TLS that is not verified. Through an SSH tunnel
// or a proxy DuckDB reaches 127.0.0.1, which no certificate names, so
// TLS there needs the fingerprint.
func (quackEngine) checkConfig(c *Config) []string {
	var errs []string
	switch c.TLS {
	case "", TLSDisable, TLSVerifyFull:
	default:
		errs = append(errs, "a DuckDB server's TLS is off, verified or pinned")
	}
	if c.CAFile != "" || c.CertFile != "" || c.KeyFile != "" {
		errs = append(errs, "a DuckDB server's TLS takes no certificate files: pin its certificate instead")
	}
	if c.TLSFingerprint != "" {
		if _, err := NormalizeFingerprint(c.TLSFingerprint); err != nil {
			errs = append(errs, err.Error())
		} else if !quackTLS(*c) {
			errs = append(errs, "a pinned certificate needs TLS")
		}
	}
	if quackTLS(*c) && c.TLSFingerprint == "" && (c.SSH.Enabled || c.Proxy.Kind != "") {
		errs = append(errs, "through an SSH tunnel or a proxy the server's host name can't be checked: pin its certificate")
	}
	return errs
}

// readURL reads quack:host:port, as DuckDB writes a server's address,
// besides quack://host:port.
func (quackEngine) readURL(cfg *Config, u *url.URL) error {
	if u.Opaque == "" {
		return nil
	}
	host, port, err := net.SplitHostPort(u.Opaque)
	if err != nil {
		host, port = u.Opaque, ""
	}
	cfg.Host = host
	if port != "" {
		if cfg.Port, err = strconv.Atoi(port); err != nil {
			return fmt.Errorf("bad port %q", port)
		}
	}
	return nil
}

// versionQuery reads the server's DuckDB version, not the local one's.
func (quackEngine) versionQuery() string {
	return "SELECT * FROM quack_query_by_name(" + Literal(DuckDB, quackCatalog) + ", 'SELECT version()')"
}

// cancelQuerySQL cancels what the server runs for this DuckDB: one
// remote connection serves all of its local ones, so the id is read in
// the statement, and no session needs one. A local interrupt does not
// reach the server.
func (quackEngine) cancelQuerySQL(int64) string {
	c := Literal(DuckDB, quackCatalog)
	return "SELECT * FROM quack_cancel(" + c + ", quack_connection_id(" + c + "))"
}

// afterCancelSQL takes the failure the server keeps for the next
// statement after a cancel ("Current transaction is aborted"), through
// the attached database's transaction, as a remote table's statement
// would; quack_query_by_name without it does not.
func (quackEngine) afterCancelSQL() string {
	return "SELECT * FROM quack_query_by_name(" + Literal(DuckDB, quackCatalog) + ", 'SELECT 1', use_transaction := true)"
}

// BackupFormats: none, as EXPORT DATABASE would write on the server.
func (quackEngine) BackupFormats() []BackupFormat { return nil }
