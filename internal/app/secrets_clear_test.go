package app

import (
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/trust"
)

// setSecret sets the secret of cfg that trust.SecretNames calls what.
func setSecret(t *testing.T, cfg *db.Config, what, v string) {
	switch what {
	case "password":
		cfg.Password = v
	case "ssh-password":
		cfg.SSH.Password = v
	case "ssh-passphrase":
		cfg.SSH.KeyPassphrase = v
	case "sentinel-password":
		cfg.Redis.SentinelPassword = v
	case "proxy-password":
		cfg.Proxy.Password = v
	default:
		t.Fatalf("no way to set %s here: add it, and check withoutSecrets clears it", what)
	}
}

// withoutSecrets clears every secret a connection keeps, so one added to
// trust.SecretNames later cannot be left in memory.
func TestWithoutSecretsClearsEverySecretName(t *testing.T) {
	t.Parallel()
	for _, what := range trust.SecretNames {
		cfg := db.Config{Name: "c", Engine: db.Redis}
		setSecret(t, &cfg, what, "s3cret")
		if secretValue(&cfg, what) != "s3cret" {
			t.Fatalf("%s: not set", what)
		}
		if got := withoutSecrets(cfg); secretValue(&got, what) != "" {
			t.Errorf("%s kept", what)
		}
	}
}

// A duplicate keeps its secrets in the keychain, as before, and none in
// memory: neither the proxy's nor the sentinels' password.
func TestDuplicateKeepsNoSecretInMemory(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "r", Name: "r", Engine: db.Redis, Host: "127.0.0.1", Port: 6379,
		Redis: db.RedisConfig{Mode: db.RedisSentinel, Master: "mymaster"}, Proxy: db.ProxyConfig{Kind: "socks5", Host: "127.0.0.1", Port: 1080, User: "me"}})
	sec := a.st.Secrets()
	sec.Set(trust.KeychainKey(&cn.Config, "sentinel-password"), "sentinel-secret")
	sec.Set(trust.KeychainKey(&cn.Config, "proxy-password"), "proxy-secret")
	a.duplicateConn(cn)
	dup := a.conns[len(a.conns)-1]
	if dup == cn || dup.Config.Redis.SentinelPassword != "" || dup.Config.Proxy.Password != "" {
		t.Fatalf("in memory: sentinel %q, proxy %q", dup.Config.Redis.SentinelPassword, dup.Config.Proxy.Password)
	}
	for what, want := range map[string]string{"sentinel-password": "sentinel-secret", "proxy-password": "proxy-secret"} {
		if got, _ := sec.Get(trust.KeychainKey(&dup.Config, what)); got != want {
			t.Errorf("the keychain's %s of the copy: %q", what, got)
		}
	}
}
