package db

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"unicode"
	"unicode/utf8"

	"dgopher/internal/netproxy"
	"dgopher/internal/secretcmd"
	"dgopher/internal/sshtunnel"

	"github.com/ClickHouse/clickhouse-go/v2/lib/proto"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	mssql "github.com/microsoft/go-mssqldb"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"golang.org/x/crypto/ssh"
)

// wsaeConnRefused is Windows' WSAECONNREFUSED, which its
// syscall.ECONNREFUSED does not match.
const wsaeConnRefused = syscall.Errno(10061)

// ProblemKind is what a connection error most likely means.
type ProblemKind int

const (
	ProblemUnknown ProblemKind = iota
	ProblemAuth
	ProblemPasswordRequired
	ProblemUnknownDatabase
	ProblemRefused
	ProblemHostNotFound
	ProblemTimeout
	ProblemTLS
	ProblemSSHAuth
	ProblemSSHHostKey
	ProblemTunnelClosed
	ProblemKeychain
	ProblemReadOnlyRefused
	ProblemProxy
	ProblemClearTextRefused
	ProblemVersion

	// lastProblemKind is the last kind above, for the tests that cover
	// every kind.
	lastProblemKind = ProblemVersion
)

var problemHints = map[ProblemKind]string{
	ProblemAuth:             "The server rejected the user name or password.",
	ProblemPasswordRequired: "The server needs a password, and none was given.",
	ProblemUnknownDatabase:  "The server has no database by that name.",
	ProblemRefused:          "Nothing is listening at that host and port. Is the server running?",
	ProblemHostNotFound:     "The host name could not be found. Check it, or your VPN or DNS.",
	ProblemTimeout:          "The server did not answer in time. Check the host, port, firewall or VPN.",
	ProblemTLS:              "The server's certificate could not be verified, or TLS failed. Check the TLS settings.",
	ProblemSSHAuth:          "The SSH server rejected the user, key or password.",
	ProblemSSHHostKey:       "The SSH server's host key does not match the one trusted before.",
	ProblemTunnelClosed:     "The SSH tunnel closed, so the connection to the database was lost.",
	ProblemKeychain:         "A saved password could not be read from the keychain. Unlock the keychain, or edit the connection.",
	ProblemReadOnlyRefused:  "This server refuses the read-only setting, as TiDB does: set the connection's engine to TiDB, whose read-only is the app's check.",
	ProblemProxy:            "The proxy could not be reached, or it refused the connection or its user and password. Check the proxy's host, port and login.",
	ProblemVersion:          "The other end may not take DGopher's DuckDB version. A Quack server, a beta protocol, needs the same version; MotherDuck lists the versions it takes at https://motherduck.com/docs/duckdb-versions.json.",
	ProblemClearTextRefused: "The server asked for the password in clear text. DGopher sends it only with TLS set to Verify, where the server's certificate is checked, as Warpgate needs.",
}

// Hint is a short plain-language cause and next step, "" for ProblemUnknown.
func (k ProblemKind) Hint() string { return problemHints[k] }

// TunnelClosedError is an SSH tunnel's end after connecting.
type TunnelClosedError struct{ Err error }

func (e *TunnelClosedError) Error() string {
	if e.Err == nil {
		return "SSH tunnel closed"
	}
	return "SSH tunnel closed: " + e.Err.Error()
}
func (e *TunnelClosedError) Unwrap() error { return e.Err }

// SecretReadError is a keychain read that failed for a reason other than absence.
type SecretReadError struct {
	Name string // "password", "ssh-password", ... as secretNames
	Err  error
}

func (e *SecretReadError) Error() string {
	msg := "could not read the saved " + e.Name + " from the keychain"
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}
func (e *SecretReadError) Unwrap() error { return e.Err }

// proxyFailedError is a driver's error whose cause is the proxy's
// failure, which the driver could not see: it dialed a local port that
// forwards through the proxy, or the proxy's error stayed inside the
// driver. Its text is the driver's.
type proxyFailedError struct {
	err   error
	proxy *netproxy.Error
}

func (e *proxyFailedError) Error() string   { return e.err.Error() }
func (e *proxyFailedError) Unwrap() []error { return []error{e.err, e.proxy} }

// withProxyFailure puts the proxy's failure, when dialErr is one, under
// err, unless err already reaches it, or says a cause of its own, as
// another server's refused login: one dial's failure through the proxy
// must not hide it. A driver that waited for a server, as MongoDB's
// server selection, says only that it timed out: the proxy is why.
func withProxyFailure(err, dialErr error) error {
	var proxyErr *netproxy.Error
	if err == nil || !errors.As(dialErr, &proxyErr) || errors.As(err, new(*netproxy.Error)) {
		return err
	}
	if kind := ClassifyConnectError(err); kind != ProblemUnknown && kind != ProblemTimeout {
		return err
	}
	return &proxyFailedError{err: err, proxy: proxyErr}
}

// lastDialErr is the last error of dials made on a driver's goroutines,
// nil once one succeeds.
type lastDialErr struct {
	mu  sync.Mutex
	err error
}

func (l *lastDialErr) set(err error) {
	l.mu.Lock()
	l.err = err
	l.mu.Unlock()
}

func (l *lastDialErr) get() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err
}

// ClassifyConnectError reads what a connect or connection error means; a
// *redactedError answers with the class it kept.
func ClassifyConnectError(err error) ProblemKind {
	if err == nil {
		return ProblemUnknown
	}
	// The proxy's own failure comes first: the driver's error over it,
	// a connection that closed, does not say why.
	var proxyErr *netproxy.Error
	if errors.As(err, &proxyErr) {
		return ProblemProxy
	}
	var redacted *redactedError
	if errors.As(err, &redacted) {
		return redacted.kind
	}
	var remote *remoteError
	if errors.As(err, &remote) {
		return remote.kind
	}
	// The wrappers of this package come first: a tunnel that closed on a
	// timeout is a closed tunnel.
	var secretErr *SecretReadError
	var tunnelErr *TunnelClosedError
	var hostKeyErr *sshtunnel.HostKeyError
	var passphraseErr *ssh.PassphraseMissingError
	switch {
	case errors.As(err, &secretErr):
		return ProblemKeychain
	case errors.As(err, &tunnelErr):
		return ProblemTunnelClosed
	case errors.As(err, &hostKeyErr):
		return ProblemSSHHostKey
	case errors.As(err, &passphraseErr), strings.Contains(err.Error(), "ssh: unable to authenticate"):
		return ProblemSSHAuth
	}

	// pgx's refusal of the require_auth "!password" that prefer and require
	// set (postgresConfig); not a typed error.
	if strings.Contains(err.Error(), `authentication method requirement "!password" failed`) {
		return ProblemClearTextRefused
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "28P01": // 28000 is also pg_hba.conf's refusal, not a password's
			return ProblemAuth
		case "3D000":
			return ProblemUnknownDatabase
		}
	}
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		switch mysqlErr.Number {
		case 1045:
			return ProblemAuth
		case 1049:
			return ProblemUnknownDatabase
		case 1235:
			// Not supported: TiDB's refusal of the read-only setting a
			// read-only connection sends.
			if strings.Contains(mysqlErr.Message, "READ ONLY") {
				return ProblemReadOnlyRefused
			}
		}
	}
	var msErr mssql.Error
	if errors.As(err, &msErr) {
		switch msErr.Number {
		case 18456:
			return ProblemAuth
		case 4060:
			return ProblemUnknownDatabase
		}
	}
	var chErr *proto.Exception
	if errors.As(err, &chErr) {
		switch chErr.Code {
		case 516:
			return ProblemAuth
		case 194:
			return ProblemPasswordRequired
		case 81:
			return ProblemUnknownDatabase
		}
	}
	// rueidis reports server errors as text; wrapped, the code may not lead.
	if msg := err.Error(); strings.Contains(msg, "WRONGPASS") {
		return ProblemAuth
	} else if strings.Contains(msg, "NOAUTH") {
		return ProblemPasswordRequired
	}
	var mongoErr mongo.CommandError
	if errors.As(err, &mongoErr) && mongoErr.Code == 18 || strings.Contains(err.Error(), "(AuthenticationFailed)") {
		return ProblemAuth
	}

	var certErr *tls.CertificateVerificationError
	var alertErr tls.AlertError
	var authorityErr x509.UnknownAuthorityError
	var hostnameErr x509.HostnameError
	var invalidErr x509.CertificateInvalidError
	if errors.As(err, &certErr) || errors.As(err, &alertErr) || errors.As(err, &authorityErr) ||
		errors.As(err, &hostnameErr) || errors.As(err, &invalidErr) || errors.Is(err, mysql.ErrNoTLS) ||
		// SQL Server's driver words its TLS failures without wrapping them.
		strings.Contains(err.Error(), "TLS Handshake failed") || strings.Contains(err.Error(), "server does not support encryption") {
		return ProblemTLS
	}

	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
		return ProblemHostNotFound
	}
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, wsaeConnRefused) {
		return ProblemRefused
	}
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || pgconn.Timeout(err) || errors.As(err, &netErr) && netErr.Timeout() {
		return ProblemTimeout
	}
	return ProblemUnknown
}

// redact takes the connection's secrets out of an error's message, as
// drivers may quote what they were given.
func redact(err error, cfg Config) error {
	if err == nil {
		return nil
	}
	msg := redactText(err.Error(), cfg)
	if msg == err.Error() {
		return err
	}
	re := &redactedError{msg: msg, kind: ClassifyConnectError(err), hop: HopOf(err)}
	var ce *secretcmd.CommandError
	var hk *sshtunnel.HostKeyError
	switch {
	case errors.As(err, &ce):
		kept := *ce
		kept.Command, kept.Stderr = redactText(kept.Command, cfg), redactText(kept.Stderr, cfg)
		re.kept = &kept
	case errors.As(err, &hk):
		re.kept = hk
	}
	return re
}

// redactText hides the connection's secrets, its cloud identity's token
// among them. A secret shorter than three bytes is hidden only where it
// stands as a word of its own: inside other words it would hide them.
func redactText(s string, cfg Config) string {
	for _, secret := range []string{cfg.Password, cfg.SSH.Password, cfg.SSH.KeyPassphrase, cfg.Redis.SentinelPassword, cfg.Proxy.Password,
		url.QueryEscape(cfg.Password), url.PathEscape(cfg.Password), cachedIdentityToken(cfg)} {
		switch {
		case len(secret) >= 3:
			s = strings.ReplaceAll(s, secret, "•••")
		case secret != "":
			s = replaceWord(s, secret, "•••")
		}
	}
	return s
}

// replaceWord replaces each occurrence of word in s that no letter or
// digit touches on either side.
func replaceWord(s, word, with string) string {
	var b strings.Builder
	for {
		i := strings.Index(s, word)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		before, _ := utf8.DecodeLastRuneInString(s[:i])
		after, _ := utf8.DecodeRuneInString(s[i+len(word):])
		b.WriteString(s[:i])
		if i > 0 && isWordRune(before) || i+len(word) < len(s) && isWordRune(after) {
			b.WriteString(word)
		} else {
			b.WriteString(with)
		}
		s = s[i+len(word):]
	}
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// redactedError is an error with the connection's secrets taken out of its
// message. It still unwraps to what callers look for in it: a command's
// failure, its own text redacted too, for the audit log to leave out what
// the command printed; an unknown SSH host key, for the app to ask about.
// Nothing else of the original is reachable, as it may quote a secret, so
// it keeps the original's class for ClassifyConnectError, and where it
// happened for HopOf.
type redactedError struct {
	msg  string
	kept error
	kind ProblemKind
	hop  ConnectStage
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.kept }
