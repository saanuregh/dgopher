// Package trust holds the rules for where a connection's secrets may go
// and when a shared connection must ask the user again: its keychain
// keys, its trust fingerprint, and the details the user agrees to. Every
// function is a pure function of a db.Config; reading the keychain or
// ~/.ssh/config is the caller's.
package trust

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"dgopher/internal/db"
)

// KeychainKey is the key a secret of a connection is kept under in the
// system keychain: the connection's ID and where the secret goes. A
// password typed for one host is never sent to another, as when a shared
// project file changes the host of a connection, nor through a proxy,
// with a client certificate, with an Oracle wallet, through jump hosts
// or with a cloud identity it was not typed for.
func KeychainKey(cfg *db.Config, what string) string {
	// A cluster's nodes, the sentinels, a MongoDB deployment's hosts, the
	// client certificate, the Oracle wallet, the jump hosts, the proxy
	// and the identity are where a password goes too.
	// They join only when set, for the keys of the passwords kept before
	// they existed to stay as they were.
	if strings.HasPrefix(what, "ssh-") {
		return keyOf(cfg, what, sshWhere(cfg)+jumpWhere(cfg)+proxyWhere(cfg))
	}
	return keyOf(cfg, what, serverWhere(cfg)+clientCertWhere(cfg)+jumpWhere(cfg)+proxyWhere(cfg)+identityWhere(cfg)+oracleWalletWhere(cfg)+mongoAuthWhere(cfg))
}

// LegacyKeychainKey is the key a secret was kept under before the client
// certificate, the Oracle wallet, MongoDB auth/direct settings, the jump
// hosts, the proxy and the identity joined it: the same as KeychainKey for
// a connection without them.
func LegacyKeychainKey(cfg *db.Config, what string) string {
	if strings.HasPrefix(what, "ssh-") {
		return keyOf(cfg, what, sshWhere(cfg))
	}
	return keyOf(cfg, what, serverWhere(cfg))
}

// SecretNames are what a connection keeps in the keychain, as
// KeychainKey names them.
var SecretNames = []string{"password", "ssh-password", "ssh-passphrase", "sentinel-password", "proxy-password"}

// PasswordInKeychain reports whether cfg's password is the keychain's to
// give, so that one it cannot read leaves the connection without it.
func PasswordInKeychain(cfg *db.Config) bool {
	return PasswordSourceOf(cfg) == SourceKeychain && !cfg.Engine.IsFile()
}

// sshWhere is the SSH host a connection's SSH secrets go to.
func sshWhere(cfg *db.Config) string {
	return fmt.Sprintf("ssh|%s|%d|%s|%s", cfg.SSH.Host, cfg.SSH.Port, cfg.SSH.User, cfg.SSH.KeyPath)
}

// keyOf is the keychain key of a secret of a connection that goes where
// says.
func keyOf(cfg *db.Config, what, where string) string {
	sum := sha256.Sum256([]byte(where))
	return "conn/" + cfg.ID + "/" + hex.EncodeToString(sum[:6]) + "/" + what
}

// serverWhere is the server a connection's password goes to, and its SSH
// tunnel.
func serverWhere(cfg *db.Config) string {
	return addressWhere(cfg) + "|" + tunnelWhere(cfg) + redisWhere(cfg) + mongoWhere(cfg)
}

// addressWhere is the engine, server, user and database of a connection,
// which its keys and its fingerprint both name.
func addressWhere(cfg *db.Config) string {
	return fmt.Sprintf("%s|%s|%d|%s|%s", cfg.Engine, cfg.Host, cfg.Port, cfg.User, cfg.Database)
}

// tunnelWhere is a connection's SSH host, which its keys and its
// fingerprint both name.
func tunnelWhere(cfg *db.Config) string {
	return fmt.Sprintf("%v|%s|%d|%s", cfg.SSH.Enabled, cfg.SSH.Host, cfg.SSH.Port, cfg.SSH.User)
}

// redisWhere is where a Redis connection's passwords go besides its host,
// "" for one server.
func redisWhere(cfg *db.Config) string {
	if cfg.Redis == (db.RedisConfig{}) {
		return ""
	}
	return fmt.Sprintf("|redis|%s|%s|%s|%s", cfg.Redis.Mode, cfg.Redis.Nodes, cfg.Redis.Master, cfg.Redis.SentinelUser)
}

// mongoWhere is where a MongoDB connection's password goes besides its
// host: the DNS SRV record, the other hosts and the replica set; "" for
// one server, and for an engine of another family, whose keys stay as
// they were.
func mongoWhere(cfg *db.Config) string {
	m := cfg.Mongo
	if !cfg.Engine.IsDocument() || !m.SRV && len(m.Hosts) == 0 && m.ReplicaSet == "" {
		return ""
	}
	return fmt.Sprintf("|mongo|%v|%q|%q", m.SRV, strings.Join(m.Hosts, ","), m.ReplicaSet)
}

// mongoAuthWhere is how a MongoDB connection logs in or connects directly,
// "" when unset, which keeps legacy keychain keys and fingerprints of
// connections without them.
func mongoAuthWhere(cfg *db.Config) string {
	if !cfg.Engine.IsDocument() {
		return ""
	}
	m := cfg.Mongo
	if m.AuthMechanism == "" && m.AuthSource == "" && !m.DirectConnection {
		return ""
	}
	return fmt.Sprintf("|auth|%q|%q|%v", m.AuthMechanism, m.AuthSource, m.DirectConnection)
}

// clientCertWhere is the client certificate a connection logs in with,
// "" for none, which keeps the fingerprints of connections without one.
func clientCertWhere(cfg *db.Config) string {
	if cfg.CertFile == "" {
		return ""
	}
	return fmt.Sprintf("|cert|%q|%q", cfg.CertFile, cfg.KeyFile)
}

// oracleWalletWhere is the Oracle wallet a connection loads its TLS
// roots and client certificate from, "" for none, which keeps the
// fingerprints and keychain keys of connections without one.
func oracleWalletWhere(cfg *db.Config) string {
	if cfg.Oracle.Wallet == "" {
		return ""
	}
	return fmt.Sprintf("|oracle-wallet|%q", cfg.Oracle.Wallet)
}

// certPinWhere is the certificate a connection pins, "" for none, which
// keeps the fingerprints of connections without: another pin trusts
// another server.
func certPinWhere(cfg *db.Config) string {
	if cfg.TLSFingerprint == "" {
		return ""
	}
	return "|pin|" + cfg.TLSFingerprint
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

// onConnectWhere is what a connection runs on this computer and on each
// session, "" for nothing, which keeps the fingerprints of connections
// without it.
func onConnectWhere(cfg *db.Config) string {
	o := cfg.OnConnect
	if o == (db.OnConnect{}) {
		return ""
	}
	return fmt.Sprintf("|onconnect|%q|%v|%q|%d|%q|%q", o.Before, o.KeepRunning, o.ReadyAt, o.ReadyWithin, o.After, o.Statements)
}
