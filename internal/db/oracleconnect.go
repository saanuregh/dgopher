package db

import (
	"context"
	"crypto"
	"crypto/tls"
	"crypto/x509"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	go_ora "github.com/sijms/go-ora/v3"
	"github.com/sijms/go-ora/v3/configurations"
	"github.com/sijms/go-ora/v3/network"
)

// oracleConnector makes the connections of an Oracle pool, each from a
// connector of its own, as go-ora writes into the TLS configuration it is
// given; and sets each up as the connection's settings say.
type oracleConnector struct {
	driver *go_ora.OracleDriver
	// dsn holds the password: it never goes into an error or a log.
	dsn      string
	tls      *tls.Config
	dialer   configurations.DialerContext
	readOnly bool
	w        wire
}

func newOracleConnector(cfg Config, ep endpoint, tc *tls.Config, w wire) (*oracleConnector, error) {
	if tc != nil && cfg.Oracle.Wallet != "" {
		var err error
		if tc, err = withOracleWallet(tc, cfg.Oracle.Wallet); err != nil {
			return nil, err
		}
	}
	if tc != nil {
		tc = oracleVerifiedAs(tc, ep.serverName)
	}
	c := &oracleConnector{driver: newOracleDriver(), dsn: oracleConnectString(cfg, ep, tc != nil), tls: tc, readOnly: cfg.ReadOnly, w: w}
	if _, err := go_ora.ParseConfig(c.dsn); err != nil {
		// Its error may quote the connect string, the password with it.
		return nil, errors.New("the connection's settings make no Oracle connect string: check its host, port, user and service name")
	}
	if addr := net.JoinHostPort(ep.host, strconv.Itoa(ep.port)); ep.host != cfg.Host || ep.port != cfg.EffectivePort() {
		c.dialer = onlyAddress{addr: addr, hint: "connect to the instance's own listener, or to a service its listener does not redirect"}
	}
	return c, nil
}

// oracleConnectString is the go-ora URL of a connection: the service or
// SID, the user and the password, and the program name the server shows;
// TLS is the connector's, whose configuration the URL leaves to it.
func oracleConnectString(cfg Config, ep endpoint, tls bool) string {
	q := url.Values{}
	service := cfg.Database
	if cfg.Oracle.SID {
		q.Set("SID", cfg.Database)
		service = ""
	}
	if tls {
		q.Set("SSL", "TRUE")
	}
	q.Set("PROGRAM", appName)
	q.Set("CONNECT TIMEOUT", "15")
	// go-ora v3.0.1 logs in again from what its first login kept of the
	// server, process-wide, and fails with EOF once that connection's pool
	// closed.
	q.Set("FAST LOGIN", "FALSE")
	u := url.URL{Scheme: "oracle", User: url.UserPassword(cfg.User, cfg.Password), Host: net.JoinHostPort(ep.host, strconv.Itoa(ep.port)),
		Path: "/" + service, RawQuery: q.Encode()}
	return u.String()
}

// oracleVerifiedAs returns tc, checking the server's certificate against
// name itself where tc verifies: go-ora sets ServerName to the address it
// dials, a tunnel's local one too.
func oracleVerifiedAs(tc *tls.Config, name string) *tls.Config {
	tc = tc.Clone()
	if tc.InsecureSkipVerify {
		return tc
	}
	roots := tc.RootCAs
	tc.InsecureSkipVerify = true
	tc.VerifyConnection = func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) == 0 {
			return errors.New("the server sent no certificate")
		}
		opts := x509.VerifyOptions{DNSName: name, Roots: roots, Intermediates: x509.NewCertPool()}
		for _, c := range cs.PeerCertificates[1:] {
			opts.Intermediates.AddCert(c)
		}
		_, err := cs.PeerCertificates[0].Verify(opts)
		return err
	}
	return tc
}

// withOracleWallet adds to tc the certificates of the wallet in dir: those
// it trusts, besides the system's or the chosen CA's, and the client
// certificate its private key goes with, unless a certificate file gives
// one. The wallet is read from its auto-login file, cwallet.sso; a wallet
// that only a password opens (ewallet.p12) is not read.
func withOracleWallet(tc *tls.Config, dir string) (*tls.Config, error) {
	w, err := readOracleWallet(filepath.Join(ExpandPath(dir), "cwallet.sso"))
	if err != nil {
		return nil, fmt.Errorf("reading the wallet's cwallet.sso in %s: %w", dir, err)
	}
	tc = tc.Clone()
	roots := tc.RootCAs
	if roots == nil {
		if roots, err = x509.SystemCertPool(); err != nil {
			roots = x509.NewCertPool()
		}
	}
	for _, cert := range w.Certificates {
		roots.AddCert(cert)
		if len(tc.Certificates) > 0 {
			continue
		}
		for _, key := range w.PrivateKeys {
			if oracleKeyMatchesCert(key, cert) {
				tc.Certificates = []tls.Certificate{{Certificate: [][]byte{cert.Raw}, PrivateKey: key, Leaf: cert}}
				break
			}
		}
	}
	tc.RootCAs = roots
	return tc, nil
}

func oracleKeyMatchesCert(key crypto.PrivateKey, cert *x509.Certificate) bool {
	signer, ok := key.(crypto.Signer)
	if !ok {
		return false
	}
	pub, ok := signer.Public().(interface{ Equal(crypto.PublicKey) bool })
	return ok && pub.Equal(cert.PublicKey)
}

// oracleSessionSettings make the text of times and numbers the same on
// every connection, whatever the server's territory: what an edit types
// reads back, and the grid shows ISO dates.
const oracleSessionSettings = "ALTER SESSION SET NLS_DATE_FORMAT = 'YYYY-MM-DD HH24:MI:SS' NLS_TIMESTAMP_FORMAT = 'YYYY-MM-DD HH24:MI:SS.FF' " +
	"NLS_TIMESTAMP_TZ_FORMAT = 'YYYY-MM-DD HH24:MI:SS.FF TZH:TZM' NLS_NUMERIC_CHARACTERS = '.,'"

// oracleReadOnlySQL makes the session refuse writes, from 23ai.
const oracleReadOnlySQL = "ALTER SESSION SET READ_ONLY = TRUE"

func (c *oracleConnector) Connect(ctx context.Context) (driver.Conn, error) {
	inner, err := c.driver.OpenConnector(c.dsn)
	if err != nil {
		return nil, err
	}
	oc := inner.(*go_ora.OracleConnector)
	if c.tls != nil {
		oc.WithTLSConfig(c.tls.Clone())
	}
	if c.dialer != nil {
		oc.Dialer(c.dialer)
	}
	dc, err := oc.Connect(ctx)
	if err != nil {
		return nil, err
	}
	conn := dc.(*go_ora.Connection)
	setup := []string{oracleSessionSettings}
	if c.readOnly {
		setup = append(setup, oracleReadOnlySQL)
	}
	for _, text := range setup {
		start := time.Now()
		_, err := conn.ExecContext(ctx, text, nil)
		c.w.record(text, 0, start, err)
		if text == oracleReadOnlySQL {
			// Before 23ai, which answers ORA-02248, an invalid option of
			// ALTER SESSION, the app's check alone refuses writes.
			if oracleErrorIs(err, 2248) {
				err = nil
			}
		}
		if err != nil {
			conn.Close()
			return nil, err
		}
	}
	return oracleConn{conn}, nil
}

func (c *oracleConnector) Driver() driver.Driver { return c.driver }

// oracleErrorIs reports an error the server answered with ORA-code.
func oracleErrorIs(err error, code int) bool {
	var oe *network.OracleError
	return errors.As(err, &oe) && oe.ErrCode == code
}

// oracleDescriptorConfig reads a connect descriptor, as tnsnames.ora and
// Oracle's tools write them, (DESCRIPTION=(ADDRESS=…)(CONNECT_DATA=…)):
// its one address, the service or SID, and TCPS as verified TLS.
func oracleDescriptorConfig(s string) (Config, error) {
	var info configurations.DatabaseInfo
	if err := info.UpdateDatabaseInfo(s); err != nil {
		return Config{}, fmt.Errorf("reading the connect descriptor: %w", err)
	}
	if len(info.Servers) != 1 {
		return Config{}, fmt.Errorf("the connect descriptor names %d addresses: DGopher connects to one, as host and port", len(info.Servers))
	}
	srv := info.Servers[0]
	cfg := Config{Engine: Oracle, Host: srv.Addr, Port: srv.Port, Database: info.ServiceName}
	if info.SID != "" {
		if cfg.Database != "" {
			return Config{}, errors.New("the connect descriptor names both a SERVICE_NAME and a SID")
		}
		cfg.Database, cfg.Oracle.SID = info.SID, true
	}
	if strings.EqualFold(srv.Protocol, "tcps") {
		cfg.TLS = TLSVerifyFull
	}
	cfg.Name = cfg.Host + "/" + cfg.Database
	return cfg, nil
}
