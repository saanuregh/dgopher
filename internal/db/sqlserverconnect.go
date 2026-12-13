package db

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/user"
	"runtime"
	"strconv"
	"strings"

	mssql "github.com/microsoft/go-mssqldb"
	_ "github.com/microsoft/go-mssqldb/integratedauth/krb5" // the krb5 authenticator a connection without a user logs in with
	"github.com/microsoft/go-mssqldb/msdsn"
)

func init() {
	// The driver hands each message of PRINT and RAISERROR to its logger,
	// with the context of the statement that got it: the logger keeps it
	// for the session that ran the statement (Session.TakeMessages).
	mssql.SetContextLogger(sqlserverMessages{})
}

// sqlserverMessages gives the messages SQL Server sends with a statement
// to the session the statement's context names.
type sqlserverMessages struct{}

func (sqlserverMessages) Log(ctx context.Context, category msdsn.Log, msg string) {
	if category != msdsn.LogMessages {
		return
	}
	if l, ok := ctx.Value(messagesKey{}).(*messageLog); ok {
		l.add(msg)
	}
}

// sqlserverConnector makes the connections of a SQL Server pool. Its
// settings are the connection's alone; the password and the token never
// go into a connection string.
func sqlserverConnector(cfg Config, ep endpoint, tc *tls.Config) (*mssql.Connector, error) {
	p, err := sqlserverParams(cfg, ep, tc)
	if err != nil {
		return nil, err
	}
	var c *mssql.Connector
	if cfg.Identity != "" {
		p.User, p.Password = "", ""
		c, err = mssql.NewSecurityTokenConnector(p, func(ctx context.Context) (string, error) { return identityToken(ctx, cfg) })
		if err != nil {
			return nil, err
		}
	} else {
		c = mssql.NewConnectorConfig(p)
	}
	if addr := net.JoinHostPort(ep.host, strconv.Itoa(ep.port)); ep.host != cfg.Host || ep.port != cfg.EffectivePort() {
		c.Dialer = onlyAddress{addr: addr, hint: "set the server's connection policy to Proxy"}
	}
	return c, nil
}

// sqlserverParams are the driver's settings of a connection.
func sqlserverParams(cfg Config, ep endpoint, tc *tls.Config) (msdsn.Config, error) {
	q := url.Values{}
	q.Set("app name", appName)
	q.Set("dial timeout", "15")
	switch cfg.TLS {
	case "", TLSDisable, TLSPrefer:
		// The login is encrypted, and the rest when the server asks it:
		// encrypt=disable would send the password scrambled only.
		q.Set("encrypt", "false")
	default:
		q.Set("encrypt", "true")
	}
	kerberos := cfg.User == "" && cfg.Identity == ""
	if kerberos && runtime.GOOS != "windows" {
		// Windows logs in as its user (SSPI) without being told.
		cache, err := kerberosCache()
		if err != nil {
			return msdsn.Config{}, err
		}
		q.Set("authenticator", "krb5")
		q.Set("krb5-credcachefile", cache)
	}
	u := url.URL{Scheme: "sqlserver", Host: net.JoinHostPort(ep.host, strconv.Itoa(ep.port)), RawQuery: q.Encode()}
	p, err := msdsn.Parse(u.String())
	if err != nil {
		return msdsn.Config{}, err
	}
	p.User, p.Password, p.Database = cfg.User, cfg.Password, cfg.Database
	// Ours: verified against the connection's host even through a tunnel,
	// with the CA the user chose; the driver's would name the tunnel's
	// local address.
	if tc == nil {
		// disable: the login's TLS, unverified, as prefer's.
		tc, err = serverTLS(&Config{TLS: TLSPrefer}, cfg.Host)
		if err != nil {
			return msdsn.Config{}, err
		}
	}
	p.TLSConfig = tc
	p.TrustServerCertificate = tc.InsecureSkipVerify
	// Kerberos asks for a ticket to the server the connection names, not
	// to a tunnel's local port.
	p.ServerSPN = "MSSQLSvc/" + net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.EffectivePort()))
	p.LogFlags = msdsn.LogMessages
	return p, nil
}

// kerberosCache is the file of the credentials cache kinit fills: that of
// KRB5CCNAME, else MIT Kerberos' default.
func kerberosCache() (string, error) {
	name := os.Getenv("KRB5CCNAME")
	if name == "" {
		u, err := user.Current()
		if err != nil {
			return "", fmt.Errorf("Kerberos: %w", err)
		}
		return "/tmp/krb5cc_" + u.Uid, nil
	}
	if kind, path, ok := strings.Cut(name, ":"); ok && !strings.Contains(kind, "/") {
		if kind != "FILE" {
			return "", fmt.Errorf("Kerberos: KRB5CCNAME names a cache of kind %s; DGopher reads a file's, as KRB5CCNAME=FILE:/tmp/krb5cc_%s", kind, "<uid>")
		}
		return path, nil
	}
	return name, nil
}

// sqlserverVersion is a server's version, Azure's editions named
// (SERVERPROPERTY('EngineEdition')).
func sqlserverVersion(version string, edition int) string {
	switch edition {
	case 5:
		return version + " (Azure SQL Database)"
	case 8:
		return version + " (Azure SQL Managed Instance)"
	case 9:
		return version + " (Azure SQL Edge)"
	case 11:
		return version + " (Azure Synapse serverless SQL pool)"
	case 12:
		return version + " (Microsoft Fabric SQL database)"
	}
	return version
}
