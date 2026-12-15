package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"dgopher/internal/db"
	"dgopher/internal/secretcmd"
	"dgopher/internal/store"
	"dgopher/internal/trust"
	"dgopher/internal/ui/widgets"
)

// loadSecrets fills cfg's secrets from its variable and the keychain. It
// returns, by trust.SecretNames name, why a keychain read failed for another
// reason than absence; that secret is left empty, and what was read is
// filled all the same.
func (a *App) loadSecrets(cfg *db.Config) map[string]error {
	if cfg.Password == "" && cfg.PasswordEnv != "" && trust.EnvAllowed(cfg) == "" {
		cfg.Password = os.Getenv(cfg.PasswordEnv)
	}
	sec := a.st.Secrets()
	if !sec.Available() {
		return nil
	}
	var unread map[string]error
	read := func(what string) (string, error) {
		v2 := trust.KeychainKey(cfg, what)
		got, err := sec.Get(v2)
		if !errors.Is(err, store.ErrNotFound) {
			return got, err
		}
		v1, ok := trust.V1KeychainKey(cfg, what)
		if !ok {
			return "", err
		}
		got, err = sec.Get(v1)
		if err != nil {
			return "", err
		}
		if err := sec.Set(v2, got); err == nil {
			sec.Delete(v1)
		}
		return got, nil
	}
	get := func(v *string, what string) {
		if *v != "" {
			return
		}
		got, err := read(what)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			if unread == nil {
				unread = map[string]error{}
			}
			unread[what] = err
		}
		*v = got
	}
	if trust.PasswordInKeychain(cfg) {
		get(&cfg.Password, "password")
	} else if cfg.Password == "" {
		// Not the password's source: a read that fails here costs nothing.
		cfg.Password, _ = read("password")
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
		cur := trust.KeychainKey(cfg, what)
		if v == "" || !savePassword {
			err := sec.Delete(cur)
			if v1, ok := trust.V1KeychainKey(cfg, what); ok && v1 != cur {
				err = errors.Join(err, sec.Delete(v1))
			}
			return err
		}
		if err := sec.Set(cur, v); err != nil {
			return err
		}
		_ = deleteSecretKeys(sec, cfg, what, cur)
		return nil
	}
	return errors.Join(set("password", cfg.Password), set("ssh-password", cfg.SSH.Password), set("ssh-passphrase", cfg.SSH.KeyPassphrase),
		set("sentinel-password", cfg.Redis.SentinelPassword), set("proxy-password", cfg.Proxy.Password))
}

// withoutSecrets is cfg without the secrets trust.SecretNames names, as a
// connection keeps it in memory once they are in the keychain.
func withoutSecrets(cfg db.Config) db.Config {
	cfg.Password, cfg.SSH.Password, cfg.SSH.KeyPassphrase, cfg.Redis.SentinelPassword, cfg.Proxy.Password = "", "", "", "", ""
	return cfg
}

// secretValue is the secret of cfg that trust.SecretNames calls what.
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

// deleteSecretKeys deletes every keychain key variant of (cfg, what) except
// keepKey (when non-empty).
func deleteSecretKeys(sec store.Secrets, cfg *db.Config, what, keepKey string) error {
	keys := []string{
		trust.KeychainKey(cfg, what),
		trust.BaseKeychainKey(cfg, what),
		trust.LegacyKeychainKey(cfg, what),
	}
	if v1, ok := trust.V1KeychainKey(cfg, what); ok {
		keys = append(keys, v1)
	}
	seen := map[string]bool{}
	var err error
	for _, k := range keys {
		if k == "" || k == keepKey || seen[k] {
			continue
		}
		seen[k] = true
		err = errors.Join(err, sec.Delete(k))
	}
	return err
}

func (a *App) deleteSecrets(cfg *db.Config) {
	sec := a.st.Secrets()
	for _, what := range trust.SecretNames {
		_ = deleteSecretKeys(sec, cfg, what, "")
	}
}

// passwordLost reports whether a connection whose password is kept in the
// keychain had one under the key of before (trust.LegacyKeychainKey) and has none
// under its own: as after the proxy, the certificate, the jump hosts or the
// identity joined its key, or a pull added one of them. The old password is
// not for where it goes now, so it is asked for again.
func (a *App) passwordLost(cfg *db.Config) bool {
	if cfg.Password != "" || trust.PasswordSourceOf(cfg) != trust.SourceKeychain || cfg.Engine.IsFile() {
		return false
	}
	sec := a.st.Secrets()
	if !sec.Available() {
		return false
	}
	cur := trust.KeychainKey(cfg, "password")
	for _, prior := range []string{trust.BaseKeychainKey(cfg, "password"), trust.LegacyKeychainKey(cfg, "password")} {
		if prior == cur {
			continue
		}
		if _, err := sec.Get(prior); err == nil {
			return true
		}
	}
	return false
}

// keepPassword keeps a password typed again for a connection whose
// keychain lost it, and forgets the one kept under the key of before.
func (a *App) keepPassword(cfg *db.Config, pw string) {
	sec := a.st.Secrets()
	cur := trust.KeychainKey(cfg, "password")
	if err := sec.Set(cur, pw); err != nil {
		a.ShowReport(widgets.ErrorReportOf("Could not save the password in the keychain", err))
		return
	}
	_ = deleteSecretKeys(sec, cfg, "password", cur)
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
