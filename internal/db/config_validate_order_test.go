package db

import "testing"

// Validate reports every problem, joined in a fixed order.
func TestValidateJoinsEveryProblemInOrder(t *testing.T) {
	cases := map[string]struct {
		cfg  Config
		want string
	}{
		"postgres": {
			cfg: Config{
				Engine:                Postgres,
				Catalog:               map[string]CatalogDepth{"public": "deepest"},
				Oracle:                OracleConfig{SID: true},
				Port:                  70000,
				CertFile:              "c.pem",
				ClickHouseProtocol:    ClickHouseNative,
				SSH:                   SSHConfig{Enabled: true, Port: -1},
				Proxy:                 ProxyConfig{Kind: "carrier-pigeon"},
				StatementTimeout:      -1,
				IdleTxTimeout:         -2,
				IdleConnectionTimeout: -2,
				KeepAlive:             -1,
				PasswordEnv:           "PW",
				PasswordCommand:       "pw",
				Identity:              "nobody",
				ClearTextPassword:     true,
			},
			want: "a name is required; " +
				`"deepest" is no depth to read the catalog of public at; ` +
				"a host is required; " +
				"a SID names an Oracle instance: PostgreSQL has none; " +
				"the port must be between 1 and 65535; " +
				"a client certificate needs both its file and its key's; " +
				"a client certificate needs TLS; " +
				"a protocol is chosen for ClickHouse only; " +
				"the SSH host is required; " +
				"the SSH user is required; " +
				"the SSH port must be between 1 and 65535; " +
				`unknown proxy kind "carrier-pigeon"; ` +
				"the statement timeout cannot be negative; " +
				"the idle transaction timeout must be -1 (never), 0 (default) or more; " +
				"the idle connection timeout must be -1 (never), 0 (default) or more; " +
				"the keep-alive interval cannot be negative; " +
				"choose one way to get the password: ask, an environment variable, a command or a cloud identity; " +
				`unknown identity "nobody"; ` +
				"a password sent as clear text goes only to MySQL",
		},
		"redis": {
			cfg: Config{Name: "r", Engine: Redis, Host: "h", Database: "x", Redis: RedisConfig{Mode: RedisSentinel}, Identity: IdentityAWS},
			want: "the Redis database must be a number such as 0; " +
				"the name of the master the sentinels watch is required; " +
				"a cloud identity logs in to an engine of PostgreSQL's or MySQL's family, or to SQL Server; " +
				"an AWS identity's user is made of letters, digits and _ . @ -",
		},
	}
	for name, tc := range cases {
		err := tc.cfg.Validate()
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s:\n got %v\nwant %s", name, err, tc.want)
		}
	}
}
