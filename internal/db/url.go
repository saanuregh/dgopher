package db

import (
	"cmp"
	"context"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// IsRemoteDuckDBName reports whether s is a remote database as DuckDB
// names it, its engine's scheme and a colon without a //: md:analytics,
// quack:host:9494.
func IsRemoteDuckDBName(s string) bool {
	scheme, _, ok := strings.Cut(strings.TrimSpace(s), ":")
	scheme = strings.ToLower(scheme)
	return ok && slices.ContainsFunc(Engines(), func(e Engine) bool {
		_, remote := rulesOf(e).(remoteDuckDB)
		return remote && slices.Contains(rulesOf(e).urlSchemes(), scheme)
	})
}

// ParseURL reads a connection from a URL, as tools and hosting services
// print them: postgres://user:pass@host:5432/db?sslmode=require,
// mysql://…, clickhouse://…, redis://…/0, rediss:// for TLS,
// mongodb://h1,h2/db, mongodb+srv://…, oracle://…
// or an Oracle connect descriptor, (DESCRIPTION=…), or a path to a SQLite
// or DuckDB file. The password, if any, comes back in Password.
// ClickHouse's JDBC URLs, as DBeaver shows them, name HTTP in the scheme:
// [jdbc:]clickhouse:http://… or :https://…, ch for clickhouse.
func ParseURL(s string) (Config, error) {
	s = strings.TrimSpace(s)
	var cfg Config
	var schemeTLS TLSMode
	if m := clickhouseJDBC.FindStringSubmatch(s); m != nil {
		s = "clickhouse://" + s[len(m[0]):]
		switch strings.ToLower(m[1] + m[2]) {
		case "https":
			cfg.ClickHouseProtocol, schemeTLS = ClickHouseHTTP, TLSVerifyFull
		case "http":
			cfg.ClickHouseProtocol = ClickHouseHTTP
		}
	}
	if strings.HasPrefix(s, "(") {
		// Oracle's connect descriptor, (DESCRIPTION=…), as tnsnames.ora
		// holds them.
		return oracleDescriptorConfig(s)
	}
	lower := strings.ToLower(s)
	switch {
	case strings.HasSuffix(lower, ".duckdb") && !strings.Contains(s, "://") && !IsRemoteDuckDBName(s):
		return Config{Engine: DuckDB, Database: s, Name: filepath.Base(s)}, nil
	case !strings.Contains(s, "://") && !IsRemoteDuckDBName(s) && (strings.HasSuffix(lower, ".sqlite") || strings.HasSuffix(lower, ".sqlite3") || strings.HasSuffix(lower, ".db")):
		return Config{Engine: SQLite, Database: s, Name: filepath.Base(s)}, nil
	}
	var mongoHosts []string
	if strings.HasPrefix(lower, "mongodb://") || strings.HasPrefix(lower, "mongodb+srv://") {
		var err error
		if s, mongoHosts, err = splitMongoHosts(s); err != nil {
			return cfg, err
		}
	}
	u, err := url.Parse(s)
	if err != nil {
		return cfg, err
	}
	scheme := strings.ToLower(u.Scheme)
	i := slices.IndexFunc(Engines(), func(e Engine) bool { return slices.Contains(rulesOf(e).urlSchemes(), scheme) })
	if i < 0 {
		return cfg, fmt.Errorf("unknown kind of URL %q: use postgres://, mysql://, clickhouse://, redis://, valkey:// or a file path", u.Scheme)
	}
	cfg.Engine = Engines()[i]
	if cfg.Engine.IsFile() {
		return Config{Engine: cfg.Engine, Database: u.Host + u.Path, Name: filepath.Base(u.Path)}, nil
	}
	if scheme == "rediss" || scheme == "valkeys" {
		cfg.TLS = TLSVerifyFull
	}
	cfg.Host = u.Hostname()
	if p := u.Port(); p != "" {
		port, err := strconv.Atoi(p)
		if err != nil {
			return cfg, fmt.Errorf("bad port %q", p)
		}
		cfg.Port = port
	}
	if u.User != nil {
		cfg.User = u.User.Username()
		cfg.Password, _ = u.User.Password()
	}
	cfg.Database = strings.TrimPrefix(u.Path, "/")
	q := u.Query()
	mode, err := urlTLS(cfg.Engine, q)
	if err != nil {
		return cfg, err
	}
	if schemeTLS != "" && mode != "" && mode != schemeTLS {
		return cfg, fmt.Errorf("the URL's https disagrees with its TLS parameters")
	}
	if mode = cmp.Or(mode, schemeTLS); mode != "" {
		cfg.TLS = mode
	}
	if _, ok := q["tls_server_name"]; ok {
		return cfg, fmt.Errorf("tls_server_name in the URL cannot be used: the server is verified against the URL's host")
	}
	if _, ok := q["skip_verify"]; ok && (cfg.Engine == ClickHouse || cfg.Engine.IsKeyValue()) {
		skip, err := urlBool("skip_verify", q.Get("skip_verify"))
		if err != nil {
			return cfg, err
		}
		if cfg.TLS == "" || cfg.TLS == TLSDisable {
			return cfg, fmt.Errorf("the URL's skip_verify needs TLS")
		}
		if skip {
			cfg.TLS = TLSRequire
		}
	}
	if cfg.Engine == ClickHouse && q.Get("database") != "" {
		cfg.Database = q.Get("database")
	}
	cfg.Mongo.Hosts = mongoHosts
	if r, ok := rulesOf(cfg.Engine).(urlReader); ok {
		if err := r.readURL(&cfg, u); err != nil {
			return cfg, err
		}
	}
	cfg.Name = cfg.Host
	if cfg.Database != "" {
		cfg.Name += "/" + cfg.Database
	}
	if r, ok := SQL(cfg.Engine); ok && r.ConnectionFields().NoHost {
		cfg.Name = cmp.Or(cfg.Database, cfg.Engine.Label())
	}
	return cfg, nil
}

// urlReader is the rules of an engine whose URLs say more than the
// others', in a form of their own, as SQL Server's.
type urlReader interface {
	readURL(cfg *Config, u *url.URL) error
}

// clickhouseJDBC matches the scheme of a ClickHouse JDBC URL, with the
// protocol it names, if any: jdbc:clickhouse://, ch:https://.
var clickhouseJDBC = regexp.MustCompile(`(?i)^(?:jdbc:(?:clickhouse|ch)(?::(https?))?|(?:clickhouse|ch):(https?))://`)

// The TLS parameters each scheme's tools take, and the modes their values
// mean to that scheme's driver: MySQL's tls=true and ClickHouse's
// secure=true verify the server, as rediss:// does, unless skip_verify
// says otherwise.
var (
	postgresURLTLS = map[string]map[string]TLSMode{
		"sslmode": {"disable": TLSDisable, "allow": TLSPrefer, "prefer": TLSPrefer, "require": TLSRequire,
			"verify-ca": TLSVerifyFull, "verify-full": TLSVerifyFull},
		"ssl": {"true": TLSRequire, "false": TLSDisable},
	}
	mysqlURLTLS = map[string]map[string]TLSMode{
		"ssl-mode": {"disabled": TLSDisable, "preferred": TLSPrefer, "required": TLSRequire,
			"verify_ca": TLSVerifyFull, "verify_identity": TLSVerifyFull},
		"tls": {"true": TLSVerifyFull, "skip-verify": TLSRequire, "preferred": TLSPrefer, "false": TLSDisable},
		"ssl": {"true": TLSRequire, "false": TLSDisable},
	}
	clickhouseURLTLS = map[string]map[string]TLSMode{
		"secure": {"true": TLSVerifyFull, "false": TLSDisable},
		"ssl":    {"true": TLSVerifyFull, "false": TLSDisable}, // JDBC's
	}
)

// urlTLS is the TLS mode a URL's parameters ask for, "" when they name
// none. A TLS parameter of another scheme, a value the scheme does not
// know, or parameters that disagree are an error: ignored, they would
// leave the connection less safe than the URL said.
func urlTLS(e Engine, q url.Values) (TLSMode, error) {
	params := rulesOf(e).urlTLSParameters()
	var mode TLSMode
	var from string
	for _, key := range []string{"sslmode", "ssl-mode", "tls", "ssl", "secure"} {
		values, ok := q[key]
		if !ok {
			continue
		}
		meanings, known := params[key]
		if !known {
			return "", fmt.Errorf("%s is no %s URL parameter", key, e.Label())
		}
		for _, v := range values {
			value := strings.ToLower(v)
			if e == ClickHouse {
				// clickhouse-go reads secure with strconv.ParseBool, bare as true.
				b, err := urlBool(key, v)
				if err != nil {
					return "", err
				}
				value = strconv.FormatBool(b)
			}
			m, ok := meanings[value]
			if !ok {
				return "", fmt.Errorf("unknown %s=%s in the URL", key, v)
			}
			if mode != "" && m != mode {
				return "", fmt.Errorf("the URL's %s=%s disagrees with %s", key, v, from)
			}
			mode, from = m, key+"="+v
		}
	}
	return mode, nil
}

// urlBool reads a flag as clickhouse-go and rueidis do: bare means true,
// otherwise what strconv.ParseBool takes.
func urlBool(key, v string) (bool, error) {
	if v == "" {
		return true, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("unknown %s=%s in the URL", key, v)
	}
	return b, nil
}

// onlyAddress dials only the address a tunnel or a proxy listens on.
// Azure SQL, and an Oracle listener, may send a connection on to another
// server, which would leave the tunnel or the proxy behind; hint says
// what to do instead.
type onlyAddress struct{ addr, hint string }

func (o onlyAddress) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if addr != o.addr {
		return nil, fmt.Errorf("the server sent the connection on to %s, which the SSH tunnel or proxy does not lead to: %s", addr, o.hint)
	}
	var d net.Dialer
	return d.DialContext(ctx, network, addr)
}
