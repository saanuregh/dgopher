package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/duckdb/duckdb-go/v2"
)

// remoteDuckDB is the rules of an engine whose database DuckDB reaches
// on a server: a private in-memory DuckDB attaches it and works in it.
type remoteDuckDB interface {
	// connectExtensions are the DuckDB extensions it needs to connect,
	// none of them built into DGopher.
	connectExtensions() []string
	// attach is what attaches the server's database, reached at ep.
	attach(cfg Config, ep endpoint) remoteAttach
}

// remoteAttach is what each connection of a remote DuckDB runs as it
// opens, after the lock-down: setup, idempotent as the database is the
// connections', then USE of the attached database, as USE is each
// connection's own. Each runs in the driver's init hook, so neither the
// history nor the audit log sees them or the secrets they carry.
type remoteAttach struct {
	setup []string
	use   string
}

// MissingConnectExtensions are the DuckDB extensions an engine needs
// before it can connect that are not installed, none for most.
func MissingConnectExtensions(ctx context.Context, e Engine) ([]string, error) {
	r, ok := rulesOf(e).(remoteDuckDB)
	if !ok {
		return nil, nil
	}
	return missingExtensions(ctx, r.connectExtensions())
}

// missingExtensions are those of names not installed, read on a DuckDB of
// its own, which shares the extensions' folder with every DuckDB of the
// app's.
func missingExtensions(ctx context.Context, names []string) ([]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	d, err := OpenScratchDuckDB(nil)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	have, err := InstalledExtensions(ctx, d)
	if err != nil {
		return nil, err
	}
	var missing []string
	for _, n := range names {
		if !have[n] {
			missing = append(missing, n)
		}
	}
	return missing, nil
}

// ExtensionsNeededError is a connect that stopped before reaching the
// server, as DuckDB extensions it needs are not installed.
type ExtensionsNeededError struct {
	Engine Engine
	Names  []string
}

func (e *ExtensionsNeededError) Error() string {
	noun, verb := "extensions", "are"
	if len(e.Names) == 1 {
		noun, verb = "extension", "is"
	}
	return fmt.Sprintf("%s needs DuckDB's %s %s, which %s not installed", e.Engine.Label(), joinAnd(e.Names), noun, verb)
}

// joinAnd joins words as a sentence lists them.
func joinAnd(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

// openRemoteDuckDB opens the pool of a remote DuckDB: an in-memory DuckDB,
// never read-only, which DuckDB refuses in memory, and with the remote
// file systems off, as a DuckDB file without cloud access has them. The
// extensions are checked first, so that a missing one is named whole
// rather than one at a time as DuckDB fails on them.
func openRemoteDuckDB(ctx context.Context, cfg Config, ep endpoint, w wire, r remoteDuckDB) (openedPool, error) {
	missing, err := missingExtensions(ctx, r.connectExtensions())
	if err != nil {
		return openedPool{}, err
	}
	if len(missing) > 0 {
		return openedPool{}, &ExtensionsNeededError{Engine: cfg.Engine, Names: missing}
	}
	connector, err := duckdb.NewConnector(duckDBDSN(":memory:", false), remoteDuckDBInit(r.attach(cfg, ep)))
	if err != nil {
		return openedPool{}, err
	}
	wired := w.connector(connector)
	auxWire := w
	auxWire.statements = nil
	aux := auxWire.connector(connector)
	return openedPool{sql: sql.OpenDB(wired), connector: aux, apart: aux, single: true}, nil
}

// remoteDuckDBInit is the driver's hook of a remote DuckDB: the lock-down
// of a DuckDB without cloud access, then the attach.
func remoteDuckDBInit(a remoteAttach) func(driver.ExecerContext) error {
	lockDown := duckDBInit(nil)
	return func(conn driver.ExecerContext) error {
		if err := lockDown(conn); err != nil {
			return err
		}
		ctx := context.Background()
		for _, stmt := range append(slices.Clip(a.setup), "USE "+quoteDouble(a.use)) {
			if _, err := conn.ExecContext(ctx, stmt, nil); err != nil {
				return attachError(err, stmt)
			}
		}
		return nil
	}
}

// remoteError is a remote DuckDB's failure to attach its server: DuckDB's
// message without the statement it quotes, its secrets hidden, and what
// it most likely means. It does not wrap DuckDB's error, whose text
// DescribeError would show whole.
type remoteError struct {
	msg  string
	kind ProblemKind
}

func (e *remoteError) Error() string { return e.msg }

// attachError is err, of stmt, as a *remoteError.
func attachError(err error, stmt string) error {
	var duck *duckdb.Error
	if !errors.As(err, &duck) {
		return err
	}
	return &remoteError{msg: redactedSecretError(err, stmt), kind: remoteProblem(duck.Msg)}
}

// remoteProblem is what a DuckDB error attaching a server most likely
// means, by DuckDB's words for it (2.0.1's quack extension), or by
// MotherDuck's for a version it does not take, which are not checked
// against the service.
func remoteProblem(msg string) ProblemKind {
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(msg, "Authentication failed"):
		return ProblemAuth
	case strings.Contains(msg, "Could not find a Quack authentication token"):
		return ProblemPasswordRequired
	case strings.Contains(msg, "SSL peer certificate"), strings.Contains(msg, "pinned ssl_fingerprint"),
		strings.Contains(msg, "Invalid SSL fingerprint"), strings.Contains(msg, "SSL connect error"):
		return ProblemTLS
	case strings.Contains(msg, "Could not resolve hostname"):
		return ProblemHostNotFound
	case strings.Contains(msg, "Could not connect to server"):
		return ProblemRefused
	case strings.Contains(msg, "Timeout was reached"):
		return ProblemTimeout
	case strings.Contains(msg, "Request returned HTTP 500"):
		// What a DuckDB 1.5.3 server answers a 2.0.1 client.
		return ProblemVersion
	case strings.Contains(lower, "version") && (strings.Contains(lower, "not supported") ||
		strings.Contains(lower, "unsupported") || strings.Contains(lower, "upgrade")):
		return ProblemVersion
	}
	return ProblemUnknown
}

// NormalizeFingerprint is a SHA-256 certificate fingerprint as
// Config.TLSFingerprint keeps it, 64 lower-case hex digits, from one
// written with colons, spaces or in upper case.
func NormalizeFingerprint(s string) (string, error) {
	h := strings.ToLower(strings.NewReplacer(":", "", " ", "", "-", "").Replace(strings.TrimSpace(s)))
	if b, err := hex.DecodeString(h); err != nil || len(b) != 32 {
		return "", fmt.Errorf("a certificate fingerprint is a SHA-256: 64 hex digits")
	}
	return h, nil
}
