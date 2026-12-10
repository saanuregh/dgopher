package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/secretcmd"
	"dgopher/internal/store"
	"dgopher/internal/ui/widgets"
)

// Secrets are kept in the system keychain under the connection's ID and
// where they go: a password typed for one host is never sent to another,
// as when a shared project file changes the host of a connection, nor
// through a proxy, with a client certificate, through jump hosts or with
// a cloud identity it was not typed for.
func secretKey(cfg *db.Config, what string) string {
	// A cluster's nodes, the sentinels, a MongoDB deployment's hosts, the
	// client certificate, the jump hosts, the proxy and the identity are
	// where a password goes too.
	// They join only when set, for the keys of the passwords kept before
	// they existed to stay as they were.
	return keyOf(cfg, what, serverWhere(cfg)+clientCertWhere(cfg)+jumpWhere(cfg)+proxyWhere(cfg)+identityWhere(cfg))
}

// legacySecretKey is the key a secret was kept under before the client
// certificate, the jump hosts, the proxy and the identity joined it: the
// same as secretKey for a connection without them.
func legacySecretKey(cfg *db.Config, what string) string {
	return keyOf(cfg, what, serverWhere(cfg))
}

// keyOf is the keychain key of a secret of a connection that goes where
// says; an SSH secret goes to the SSH host alone.
func keyOf(cfg *db.Config, what, where string) string {
	if strings.HasPrefix(what, "ssh-") {
		where = fmt.Sprintf("ssh|%s|%d|%s|%s", cfg.SSH.Host, cfg.SSH.Port, cfg.SSH.User, cfg.SSH.KeyPath)
	}
	sum := sha256.Sum256([]byte(where))
	return "conn/" + cfg.ID + "/" + hex.EncodeToString(sum[:6]) + "/" + what
}

// serverWhere is the server a connection's password goes to, and its SSH
// tunnel.
func serverWhere(cfg *db.Config) string {
	return fmt.Sprintf("%s|%s|%d|%s|%s|%v|%s|%d|%s%s", cfg.Engine, cfg.Host, cfg.Port, cfg.User, cfg.Database,
		cfg.SSH.Enabled, cfg.SSH.Host, cfg.SSH.Port, cfg.SSH.User, redisWhere(cfg)+mongoWhere(cfg))
}

// redisWhere is where a Redis connection's passwords go besides its host,
// "" for one server.
func redisWhere(cfg *db.Config) string {
	if cfg.Redis == (db.RedisConfig{}) {
		return ""
	}
	return fmt.Sprintf("|redis|%s|%s|%s|%s", cfg.Redis.Mode, cfg.Redis.Nodes, cfg.Redis.Master, cfg.Redis.SentinelUser)
}

// clientCertWhere is the client certificate a connection logs in with,
// "" for none, which keeps the fingerprints of connections without one.
func clientCertWhere(cfg *db.Config) string {
	if cfg.CertFile == "" {
		return ""
	}
	return fmt.Sprintf("|cert|%q|%q", cfg.CertFile, cfg.KeyFile)
}

// jumpWhere is the SSH servers a connection goes through before its SSH
// host, "" for none, which keeps the fingerprints of connections without.
func jumpWhere(cfg *db.Config) string {
	if !cfg.SSH.Enabled || cfg.SSH.Jump == "" {
		return ""
	}
	return fmt.Sprintf("|jump|%q", cfg.SSH.Jump)
}

// proxyWhere is the proxy a connection goes through, "" for none, which
// keeps the fingerprints of connections without one.
func proxyWhere(cfg *db.Config) string {
	if cfg.Proxy.Kind == "" {
		return ""
	}
	p := cfg.Proxy
	return fmt.Sprintf("|proxy|%s|%s|%d|%s", p.Kind, p.Host, p.Port, p.User)
}

// identityWhere is the cloud identity a connection logs in with, and
// whether it sends its password as clear text, "" for neither, which
// keeps the fingerprints of connections without them.
func identityWhere(cfg *db.Config) string {
	if cfg.Identity == "" && !cfg.ClearTextPassword {
		return ""
	}
	return fmt.Sprintf("|identity|%s|%s|%s|%v", cfg.Identity, cfg.IdentityRegion, cfg.IdentityProfile, cfg.ClearTextPassword)
}

// projectEnvPrefix is what the environment variables named by a project
// file must start with: a cloned repository may not have the app send
// GITHUB_TOKEN, or any other variable, to a host of its choice.
const projectEnvPrefix = "DGOPHER_"

// envAllowed says why a connection may not read its password from its
// environment variable, "" when it may.
func envAllowed(cfg *db.Config) string {
	if cfg.PasswordEnv == "" || strings.HasPrefix(cfg.PasswordEnv, projectEnvPrefix) {
		return ""
	}
	return fmt.Sprintf("A connection may only read its password from a variable whose name starts with %s, not %s.", projectEnvPrefix, cfg.PasswordEnv)
}

// loadSecrets fills cfg's secrets from its variable and the keychain. It
// returns, by secretNames name, why a keychain read failed for another
// reason than absence; that secret is left empty, and what was read is
// filled all the same.
func (a *App) loadSecrets(cfg *db.Config) map[string]error {
	if cfg.Password == "" && cfg.PasswordEnv != "" && envAllowed(cfg) == "" {
		cfg.Password = os.Getenv(cfg.PasswordEnv)
	}
	sec := a.st.Secrets()
	if !sec.Available() {
		return nil
	}
	var unread map[string]error
	get := func(v *string, what string) {
		if *v != "" {
			return
		}
		got, err := sec.Get(secretKey(cfg, what))
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			if unread == nil {
				unread = map[string]error{}
			}
			unread[what] = err
		}
		*v = got
	}
	if passwordInKeychain(cfg) {
		get(&cfg.Password, "password")
	} else if cfg.Password == "" {
		// Not the password's source: a read that fails here costs nothing.
		cfg.Password, _ = sec.Get(secretKey(cfg, "password"))
	}
	if cfg.Redis.Mode == db.RedisSentinel {
		get(&cfg.Redis.SentinelPassword, "sentinel-password")
	}
	if cfg.Proxy.Kind != "" {
		get(&cfg.Proxy.Password, "proxy-password")
	}
	if cfg.SSH.Enabled {
		get(&cfg.SSH.Password, "ssh-password")
		get(&cfg.SSH.KeyPassphrase, "ssh-passphrase")
	}
	return unread
}

// passwordInKeychain reports whether cfg's password is the keychain's to
// give, so that one it cannot read leaves the connection without it.
func passwordInKeychain(cfg *db.Config) bool {
	return sourceOf(cfg) == sourceKeychain && !cfg.Engine.IsFile()
}

// saveSecrets keeps cfg's secrets in the keychain, and removes those left
// empty, but for a name in keep: a secret the keychain could not read, so
// that an empty field there is not a choice to remove it.
func (a *App) saveSecrets(cfg *db.Config, savePassword bool, keep map[string]error) error {
	sec := a.st.Secrets()
	if !sec.Available() {
		return nil
	}
	set := func(what, v string) error {
		if v == "" && keep[what] != nil {
			return nil
		}
		if v == "" || !savePassword {
			return sec.Delete(secretKey(cfg, what))
		}
		return sec.Set(secretKey(cfg, what), v)
	}
	return errors.Join(set("password", cfg.Password), set("ssh-password", cfg.SSH.Password), set("ssh-passphrase", cfg.SSH.KeyPassphrase),
		set("sentinel-password", cfg.Redis.SentinelPassword), set("proxy-password", cfg.Proxy.Password))
}

// withoutSecrets is cfg without the secrets secretNames names, as a
// connection keeps it in memory once they are in the keychain.
func withoutSecrets(cfg db.Config) db.Config {
	cfg.Password, cfg.SSH.Password, cfg.SSH.KeyPassphrase, cfg.Redis.SentinelPassword, cfg.Proxy.Password = "", "", "", "", ""
	return cfg
}

// secretNames are what a connection keeps in the keychain, as secretKey
// names them.
var secretNames = []string{"password", "ssh-password", "ssh-passphrase", "sentinel-password", "proxy-password"}

// secretValue is the secret of cfg that secretNames calls what.
func secretValue(cfg *db.Config, what string) string {
	switch what {
	case "password":
		return cfg.Password
	case "ssh-password":
		return cfg.SSH.Password
	case "ssh-passphrase":
		return cfg.SSH.KeyPassphrase
	case "sentinel-password":
		return cfg.Redis.SentinelPassword
	case "proxy-password":
		return cfg.Proxy.Password
	}
	return ""
}

func (a *App) deleteSecrets(cfg *db.Config) {
	sec := a.st.Secrets()
	for _, what := range secretNames {
		sec.Delete(secretKey(cfg, what))
		if old := legacySecretKey(cfg, what); old != secretKey(cfg, what) {
			sec.Delete(old)
		}
	}
}

// passwordLost reports whether a connection whose password is kept in the
// keychain had one under the key of before (legacySecretKey) and has none
// under its own: as after the proxy, the certificate, the jump hosts or the
// identity joined its key, or a pull added one of them. The old password is
// not for where it goes now, so it is asked for again.
func (a *App) passwordLost(cfg *db.Config) bool {
	if cfg.Password != "" || sourceOf(cfg) != sourceKeychain || cfg.Engine.IsFile() {
		return false
	}
	old := legacySecretKey(cfg, "password")
	if old == secretKey(cfg, "password") {
		return false
	}
	sec := a.st.Secrets()
	if !sec.Available() {
		return false
	}
	_, err := sec.Get(old)
	return err == nil
}

// keepPassword keeps a password typed again for a connection whose
// keychain lost it, and forgets the one kept under the key of before.
func (a *App) keepPassword(cfg *db.Config, pw string) {
	sec := a.st.Secrets()
	if err := sec.Set(secretKey(cfg, "password"), pw); err != nil {
		a.ShowReport(widgets.ErrorReportOf("Could not save the password in the keychain", err))
		return
	}
	sec.Delete(legacySecretKey(cfg, "password"))
}

func (a *App) knownHosts() []string {
	var files []string
	if home, err := os.UserHomeDir(); err == nil {
		files = append(files, filepath.Join(home, ".ssh", "known_hosts"))
	}
	return append(files, a.appKnownHosts)
}

// resolveCommandSecrets runs the commands that print a connection's
// secrets, for those not known yet. It runs off the main thread: a
// password manager may wait for a fingerprint.
func resolveCommandSecrets(ctx context.Context, cfg *db.Config) error {
	if runsServerPasswordCommand(cfg) {
		pw, err := secretcmd.Run(ctx, cfg.PasswordCommand)
		if err != nil {
			return fmt.Errorf("the password command failed: %w", err)
		}
		cfg.Password = pw
	}
	if runsSSHPasswordCommand(cfg) {
		pw, err := secretcmd.Run(ctx, cfg.SSH.PasswordCommand)
		if err != nil {
			return fmt.Errorf("the SSH command failed: %w", err)
		}
		// Never both: a key's passphrase is not for the server to see.
		if cfg.SSH.KeyPath != "" {
			cfg.SSH.KeyPassphrase = pw
		} else {
			cfg.SSH.Password = pw
		}
	}
	return nil
}

// runsPasswordCommand reports whether connecting with cfg runs a command
// for a secret (resolveCommandSecrets), which may ask the user, as a
// password manager does.
func runsPasswordCommand(cfg *db.Config) bool {
	return runsServerPasswordCommand(cfg) || runsSSHPasswordCommand(cfg)
}

func runsServerPasswordCommand(cfg *db.Config) bool {
	return cfg.PasswordCommand != "" && cfg.Password == ""
}

func runsSSHPasswordCommand(cfg *db.Config) bool {
	return cfg.SSH.Enabled && cfg.SSH.PasswordCommand != "" && cfg.SSH.Password == "" && cfg.SSH.KeyPassphrase == ""
}
