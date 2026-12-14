package db

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"dgopher/internal/netproxy"
	"dgopher/internal/sshtunnel"
)

// Validate reports every problem that keeps the connection from being
// used, joined in one error.
func (c *Config) Validate() error {
	var errs []string
	errs = append(errs, c.validateTarget()...)
	errs = append(errs, c.validateTLS()...)
	errs = append(errs, c.validateRedisDatabase()...)
	switch {
	case c.ClickHouseProtocol == ClickHouseByPort:
	case c.Engine != ClickHouse:
		errs = append(errs, "a protocol is chosen for ClickHouse only")
	case c.ClickHouseProtocol != ClickHouseNative && c.ClickHouseProtocol != ClickHouseHTTP:
		errs = append(errs, fmt.Sprintf("unknown ClickHouse protocol %q", c.ClickHouseProtocol))
	}
	errs = append(errs, c.validateRedis()...)
	errs = append(errs, c.validateSSH()...)
	errs = append(errs, c.onConnectProblems()...)
	errs = append(errs, c.validateProxy()...)
	errs = append(errs, c.validateTimeouts()...)
	errs = append(errs, c.validatePasswordSource()...)
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// validateTarget checks the name, the engine, the catalog depths, the
// host or file, the engine's own fields and the port.
func (c *Config) validateTarget() []string {
	var errs []string
	if strings.TrimSpace(c.Name) == "" {
		errs = append(errs, "a name is required")
	}
	if _, unknown := rulesOf(c.Engine).(unknownEngine); unknown {
		errs = append(errs, fmt.Sprintf("unknown engine %q", c.Engine))
	}
	for schema, d := range c.Catalog {
		if !slices.Contains(CatalogDepths, d) {
			errs = append(errs, fmt.Sprintf("%q is no depth to read the catalog of %s at", d, schema))
		}
	}
	if c.Engine.IsFile() {
		if strings.TrimSpace(c.Database) == "" {
			errs = append(errs, "a database file is required")
		}
	}
	var fields ConnectionFields
	if r, ok := SQL(c.Engine); ok {
		fields = r.ConnectionFields()
	}
	if !c.Engine.IsFile() && !fields.NoHost && strings.TrimSpace(c.Host) == "" {
		errs = append(errs, "a host is required")
	}
	if c.Oracle.SID && !fields.SID {
		errs = append(errs, "a SID names an Oracle instance: "+c.Engine.Label()+" has none")
	}
	if c.Oracle.Wallet != "" && !fields.Wallet {
		errs = append(errs, "a wallet is Oracle's: "+c.Engine.Label()+" takes none")
	}
	if r, ok := rulesOf(c.Engine).(configChecker); ok {
		errs = append(errs, r.checkConfig(c)...)
	}
	if c.Port < 0 || c.Port > 65535 {
		errs = append(errs, "the port must be between 1 and 65535")
	}
	return errs
}

func (c *Config) validateTLS() []string {
	var errs []string
	if (c.CertFile == "") != (c.KeyFile == "") {
		errs = append(errs, "a client certificate needs both its file and its key's")
	}
	if c.CertFile != "" && (c.TLS == "" || c.TLS == TLSDisable) {
		errs = append(errs, "a client certificate needs TLS")
	}
	return errs
}

func (c *Config) validateRedisDatabase() []string {
	if c.Engine.IsKeyValue() && c.Database != "" {
		var n int
		if _, err := fmt.Sscanf(c.Database, "%d", &n); err != nil || n < 0 {
			return []string{"the " + c.Engine.Label() + " database must be a number such as 0"}
		} else if kv, _ := KeyValue(c.Engine); n != 0 && c.Redis.Mode == RedisCluster && !kv.ClusterDatabases() {
			return []string{"a " + c.Engine.Label() + " cluster has only database 0"}
		}
	}
	return nil
}

// validateRedis checks Redis's mode and its nodes.
func (c *Config) validateRedis() []string {
	var errs []string
	if c.Engine.IsKeyValue() {
		switch c.Redis.Mode {
		case RedisStandalone, RedisCluster:
		case RedisSentinel:
			if strings.TrimSpace(c.Redis.Master) == "" {
				errs = append(errs, "the name of the master the sentinels watch is required")
			}
		default:
			errs = append(errs, fmt.Sprintf("unknown Redis mode %q", c.Redis.Mode))
		}
		if _, err := c.RedisAddrs(); err != nil {
			errs = append(errs, err.Error())
		}
	}
	return errs
}

func (c *Config) validateSSH() []string {
	if !c.SSH.Enabled || c.Engine.IsFile() {
		return nil
	}
	var errs []string
	if strings.TrimSpace(c.SSH.Host) == "" {
		errs = append(errs, "the SSH host is required")
	} else if err := sshtunnel.ValidateHost(c.SSH.Host); err != nil {
		errs = append(errs, err.Error())
	}
	if strings.TrimSpace(c.SSH.User) == "" {
		errs = append(errs, "the SSH user is required")
	}
	if c.SSH.Port < 0 || c.SSH.Port > 65535 {
		errs = append(errs, "the SSH port must be between 1 and 65535")
	}
	jumps, err := c.SSH.Jumps()
	if err != nil {
		errs = append(errs, err.Error())
	} else {
		for _, h := range jumps {
			if err := sshtunnel.ValidateHost(h.Host); err != nil {
				errs = append(errs, err.Error())
			}
		}
	}
	return errs
}

func (c *Config) validateProxy() []string {
	switch c.Proxy.Kind {
	case "":
	case netproxy.SOCKS5, netproxy.HTTP:
		if strings.TrimSpace(c.Proxy.Host) == "" || c.Proxy.Port < 1 || c.Proxy.Port > 65535 {
			return []string{"the proxy needs a host and a port"}
		}
	default:
		return []string{fmt.Sprintf("unknown proxy kind %q", c.Proxy.Kind)}
	}
	return nil
}

func (c *Config) validateTimeouts() []string {
	var errs []string
	if c.StatementTimeout < 0 {
		errs = append(errs, "the statement timeout cannot be negative")
	}
	if c.IdleTxTimeout < -1 {
		errs = append(errs, "the idle transaction timeout must be -1 (never), 0 (default) or more")
	}
	if c.IdleConnectionTimeout < -1 {
		errs = append(errs, "the idle connection timeout must be -1 (never), 0 (default) or more")
	}
	if c.KeepAlive < 0 {
		errs = append(errs, "the keep-alive interval cannot be negative")
	}
	switch {
	case c.CancelWith == CancelByRequest:
	case c.CancelWith != CancelByStatement:
		errs = append(errs, fmt.Sprintf("unknown cancel method %q", c.CancelWith))
	case !c.Engine.OffersCancelChoice():
		errs = append(errs, c.Engine.Label()+" has no choice of how to cancel a statement")
	}
	return errs
}

// validatePasswordSource checks that one way gets the password, and that
// a cloud identity or a clear-text password goes only where it may.
func (c *Config) validatePasswordSource() []string {
	var errs []string
	sources := 0
	for _, set := range []bool{c.AskPassword, c.PasswordEnv != "", c.PasswordCommand != "", c.Identity != ""} {
		if set {
			sources++
		}
	}
	if sources > 1 {
		errs = append(errs, "choose one way to get the password: ask, an environment variable, a command or a cloud identity")
	}
	// Prefer may fall back to plain text, and require trusts any
	// certificate, so whoever sits in the middle would read the token or
	// the clear password: they go only to a verified server.
	verified := c.TLS == TLSVerifyFull
	switch {
	case c.Identity == "":
	case !slices.Contains(Identities(), c.Identity):
		errs = append(errs, fmt.Sprintf("unknown identity %q", c.Identity))
	case !c.Engine.CloudIdentity():
		errs = append(errs, "a cloud identity logs in to an engine of PostgreSQL's or MySQL's family, or to SQL Server")
	case !slices.Contains(c.Engine.CloudIdentities(), c.Identity):
		errs = append(errs, fmt.Sprintf("%s does not log in to %s", c.Identity.Label(), c.Engine.Label()))
	case !verified:
		errs = append(errs, "a cloud identity's token goes only over verified TLS: choose TLS verify-full "+
			"(Verify certificate and host) and, unless the system trusts it, the server's CA file: AWS's RDS CA bundle, Cloud SQL's server CA")
	}
	if c.Identity == IdentityAWS {
		errs = append(errs, awsIdentityProblems(c)...)
	}
	switch {
	case !c.ClearTextPassword:
	case !rulesOf(c.Engine).ClearTextPassword():
		errs = append(errs, "a password sent as clear text goes only to MySQL")
	case !verified:
		errs = append(errs, "a password sent as clear text goes only over verified TLS: choose TLS verify-full "+
			"(Verify certificate and host) and, unless the system trusts it, the server's CA file")
	}
	return errs
}
