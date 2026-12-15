// Package trust holds the rules for where a connection's secrets may go
// and when a shared connection must ask the user again: its keychain
// keys, its trust fingerprint, and the details the user agrees to. Every
// function is a pure function of a db.Config; reading the keychain or
// ~/.ssh/config is the caller's.
package trust

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"

	"dgopher/internal/db"
)

const canonicalHeader = "v2\x00"

// canonical builds an unambiguous, length-prefixed encoding of trust
// fields ("<len>:<bytes>;") so no field value can collide across
// boundaries.
type canonical []byte

func newCanonical() canonical {
	return canonical(canonicalHeader)
}

func (c *canonical) field(s string) {
	*c = strconv.AppendInt(*c, int64(len(s)), 10)
	*c = append(*c, ':')
	*c = append(*c, s...)
	*c = append(*c, ';')
}

func (c *canonical) intField(n int) {
	c.field(strconv.Itoa(n))
}

func (c *canonical) boolField(b bool) {
	if b {
		c.field("1")
	} else {
		c.field("0")
	}
}

func (c *canonical) sliceField(xs []string) {
	*c = strconv.AppendInt(*c, int64(len(xs)), 10)
	*c = append(*c, ':')
	for _, x := range xs {
		c.field(x)
	}
	*c = append(*c, ';')
}

// KeychainKey is the key a secret of a connection is kept under in the
// system keychain: the connection's ID and a 128-bit hash of the
// length-prefixed destination it goes to. A password typed for one host
// is never sent to another, as when a shared project file changes the
// host of a connection, nor through a proxy, with a client certificate,
// with an Oracle wallet, through jump hosts, over another protocol or
// with a cloud identity it was not typed for.
func KeychainKey(cfg *db.Config, what string) string {
	if strings.HasPrefix(what, "ssh-") {
		return keyOf(cfg, what, canonicalHeader+sshWhere(cfg)+jumpWhere(cfg)+proxyWhere(cfg), 16)
	}
	return keyOf(cfg, what, canonicalHeader+serverWhere(cfg)+clientCertWhere(cfg)+jumpWhere(cfg)+proxyWhere(cfg)+identityWhere(cfg)+oracleWalletWhere(cfg)+mongoAuthWhere(cfg), 16)
}

// V1KeychainKey is the 48-bit pre-v2 keychain key of cfg, returned only
// when cfg is unambiguous under v1 framing (no delimiter collisions, no
// disabled SSH or non-KV Redis leftovers, and no ClickHouse protocol
// overriding the port). Callers use it to promote clean v1 keychain
// items to KeychainKey once; dirty configs return ("", false) so a
// spoofed v1 key is never migrated.
func V1KeychainKey(cfg *db.Config, what string) (string, bool) {
	if !v1KeyClean(cfg) {
		return "", false
	}
	if strings.HasPrefix(what, "ssh-") {
		return keyOf(cfg, what, v1SSHWhere(cfg)+v1JumpWhere(cfg)+v1ProxyWhere(cfg), 6), true
	}
	return keyOf(cfg, what, v1ServerWhere(cfg)+v1ClientCertWhere(cfg)+v1JumpWhere(cfg)+v1ProxyWhere(cfg)+v1IdentityWhere(cfg)+v1OracleWalletWhere(cfg)+v1MongoAuthWhere(cfg), 6), true
}

// BaseKeychainKey is the v2 keychain key of cfg without the proxy, client
// certificate, Oracle wallet, MongoDB auth/direct settings, jump hosts, or
// cloud identity: it matches KeychainKey for a direct connection without them,
// so callers can detect when a pull added one of those routes and ask for the
// password again.
func BaseKeychainKey(cfg *db.Config, what string) string {
	if strings.HasPrefix(what, "ssh-") {
		return keyOf(cfg, what, canonicalHeader+sshWhere(cfg), 16)
	}
	return keyOf(cfg, what, canonicalHeader+serverWhere(cfg), 16)
}

// LegacyKeychainKey is the key a secret was kept under before the client
// certificate, the Oracle wallet, MongoDB auth/direct settings, the jump
// hosts, the proxy and the identity joined it: the same as V1KeychainKey
// for a clean connection without them.
func LegacyKeychainKey(cfg *db.Config, what string) string {
	if strings.HasPrefix(what, "ssh-") {
		return keyOf(cfg, what, v1SSHWhere(cfg), 6)
	}
	return keyOf(cfg, what, v1ServerWhere(cfg), 6)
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
	var c canonical
	c.field("ssh")
	c.field(cfg.SSH.Host)
	c.intField(cfg.SSH.Port)
	c.field(cfg.SSH.User)
	c.field(cfg.SSH.KeyPath)
	return string(c)
}

// keyOf is the keychain key of a secret of a connection that goes where
// says, using hashBytes of its SHA-256 digest (16 for v2, 6 for v1).
func keyOf(cfg *db.Config, what, where string, hashBytes int) string {
	sum := sha256.Sum256([]byte(where))
	return "conn/" + cfg.ID + "/" + hex.EncodeToString(sum[:hashBytes]) + "/" + what
}

// serverWhere is the server a connection's password goes to, and its SSH
// tunnel.
func serverWhere(cfg *db.Config) string {
	return addressWhere(cfg) + tunnelWhere(cfg) + redisWhere(cfg) + mongoWhere(cfg)
}

// addressWhere is the engine, server, user, database and HTTP transport
// flag of a connection, which its keys and its fingerprint both name.
func addressWhere(cfg *db.Config) string {
	var c canonical
	c.field("addr")
	c.field(string(cfg.Engine))
	c.field(cfg.Host)
	c.intField(cfg.Port)
	c.field(cfg.User)
	c.field(cfg.Database)
	c.boolField(cfg.UsesHTTP())
	return string(c)
}

// tunnelWhere is a connection's SSH host, which its keys and its
// fingerprint both name. Disabled SSH ignores stale SSH fields.
func tunnelWhere(cfg *db.Config) string {
	var c canonical
	if !cfg.SSH.Enabled {
		c.boolField(false)
		return string(c)
	}
	c.boolField(true)
	c.field(cfg.SSH.Host)
	c.intField(cfg.SSH.Port)
	c.field(cfg.SSH.User)
	return string(c)
}

// redisWhere is where a Redis connection's passwords go besides its host,
// "" for one server or a non-key-value engine.
func redisWhere(cfg *db.Config) string {
	r := cfg.Redis
	if !cfg.Engine.IsKeyValue() || (r.Mode == "" && r.Nodes == "" && r.Master == "" && r.SentinelUser == "") {
		return ""
	}
	var c canonical
	c.field("redis")
	c.field(string(r.Mode))
	c.field(r.Nodes)
	c.field(r.Master)
	c.field(r.SentinelUser)
	return string(c)
}

// mongoWhere is where a MongoDB connection's password goes besides its
// host: the DNS SRV record, the other hosts and the replica set; "" for
// one server or a non-document engine.
func mongoWhere(cfg *db.Config) string {
	m := cfg.Mongo
	if !cfg.Engine.IsDocument() || !m.SRV && len(m.Hosts) == 0 && m.ReplicaSet == "" {
		return ""
	}
	var c canonical
	c.field("mongo")
	c.boolField(m.SRV)
	c.sliceField(m.Hosts)
	c.field(m.ReplicaSet)
	return string(c)
}

// mongoAuthWhere is how a MongoDB connection logs in or connects directly,
// "" when unset or for a non-document engine.
func mongoAuthWhere(cfg *db.Config) string {
	if !cfg.Engine.IsDocument() {
		return ""
	}
	m := cfg.Mongo
	if m.AuthMechanism == "" && m.AuthSource == "" && !m.DirectConnection {
		return ""
	}
	var c canonical
	c.field("auth")
	c.field(m.AuthMechanism)
	c.field(m.AuthSource)
	c.boolField(m.DirectConnection)
	return string(c)
}

// clientCertWhere is the client certificate a connection logs in with,
// "" for none.
func clientCertWhere(cfg *db.Config) string {
	if cfg.CertFile == "" {
		return ""
	}
	var c canonical
	c.field("cert")
	c.field(cfg.CertFile)
	c.field(cfg.KeyFile)
	return string(c)
}

// oracleWalletWhere is the Oracle wallet a connection loads its TLS
// roots and client certificate from, "" for none.
func oracleWalletWhere(cfg *db.Config) string {
	if cfg.Oracle.Wallet == "" {
		return ""
	}
	var c canonical
	c.field("oracle-wallet")
	c.field(cfg.Oracle.Wallet)
	return string(c)
}

// certPinWhere is the certificate a connection pins, "" for none:
// another pin trusts another server.
func certPinWhere(cfg *db.Config) string {
	if cfg.TLSFingerprint == "" {
		return ""
	}
	var c canonical
	c.field("pin")
	c.field(cfg.TLSFingerprint)
	return string(c)
}

// jumpWhere is the SSH servers a connection goes through before its SSH
// host, "" for none.
func jumpWhere(cfg *db.Config) string {
	if !cfg.SSH.Enabled || cfg.SSH.Jump == "" {
		return ""
	}
	var c canonical
	c.field("jump")
	c.field(cfg.SSH.Jump)
	return string(c)
}

// proxyWhere is the proxy a connection goes through, "" for none.
func proxyWhere(cfg *db.Config) string {
	if cfg.Proxy.Kind == "" {
		return ""
	}
	p := cfg.Proxy
	var c canonical
	c.field("proxy")
	c.field(p.Kind)
	c.field(p.Host)
	c.intField(p.Port)
	c.field(p.User)
	return string(c)
}

// identityWhere is the cloud identity a connection logs in with, and
// whether it sends its password as clear text, "" for neither.
func identityWhere(cfg *db.Config) string {
	if cfg.Identity == "" && !cfg.ClearTextPassword {
		return ""
	}
	var c canonical
	c.field("identity")
	c.field(string(cfg.Identity))
	c.field(cfg.IdentityRegion)
	c.field(cfg.IdentityProfile)
	c.boolField(cfg.ClearTextPassword)
	return string(c)
}

// onConnectWhere is what a connection runs on this computer and on each
// session, "" for nothing.
func onConnectWhere(cfg *db.Config) string {
	o := cfg.OnConnect
	if o == (db.OnConnect{}) {
		return ""
	}
	var c canonical
	c.field("onconnect")
	c.field(o.Before)
	c.boolField(o.KeepRunning)
	c.field(o.ReadyAt)
	c.intField(o.ReadyWithin)
	c.field(o.After)
	c.field(o.Statements)
	return string(c)
}

// Pre-v2 framing helpers kept verbatim for LegacyKeychainKey, V1KeychainKey
// and V1Fingerprint.

type v1Builder []byte

func (b *v1Builder) raw(s string) { *b = append(*b, s...) }

func (b *v1Builder) sep(s string) {
	*b = append(*b, '|')
	*b = append(*b, s...)
}

func (b *v1Builder) sepInt(n int) {
	*b = append(*b, '|')
	*b = strconv.AppendInt(*b, int64(n), 10)
}

func (b *v1Builder) sepBool(v bool) {
	if v {
		*b = append(*b, "|true"...)
	} else {
		*b = append(*b, "|false"...)
	}
}

func (b *v1Builder) sepQuote(s string) {
	*b = append(*b, '|')
	q := strconv.Quote(s)
	*b = append(*b, q...)
}

func v1SSHWhere(cfg *db.Config) string {
	var b v1Builder
	b.raw("ssh")
	b.sep(cfg.SSH.Host)
	b.sepInt(cfg.SSH.Port)
	b.sep(cfg.SSH.User)
	b.sep(cfg.SSH.KeyPath)
	return string(b)
}

func v1ServerWhere(cfg *db.Config) string {
	return v1AddressWhere(cfg) + "|" + v1TunnelWhere(cfg) + v1RedisWhere(cfg) + v1MongoWhere(cfg)
}

func v1AddressWhere(cfg *db.Config) string {
	var b v1Builder
	b.raw(string(cfg.Engine))
	b.sep(cfg.Host)
	b.sepInt(cfg.Port)
	b.sep(cfg.User)
	b.sep(cfg.Database)
	return string(b)
}

func v1TunnelWhere(cfg *db.Config) string {
	var b v1Builder
	if cfg.SSH.Enabled {
		b.raw("true")
	} else {
		b.raw("false")
	}
	b.sep(cfg.SSH.Host)
	b.sepInt(cfg.SSH.Port)
	b.sep(cfg.SSH.User)
	return string(b)
}

func v1RedisWhere(cfg *db.Config) string {
	if cfg.Redis == (db.RedisConfig{}) {
		return ""
	}
	var b v1Builder
	b.sep("redis")
	b.sep(string(cfg.Redis.Mode))
	b.sep(cfg.Redis.Nodes)
	b.sep(cfg.Redis.Master)
	b.sep(cfg.Redis.SentinelUser)
	return string(b)
}

func v1MongoWhere(cfg *db.Config) string {
	m := cfg.Mongo
	if !cfg.Engine.IsDocument() || !m.SRV && len(m.Hosts) == 0 && m.ReplicaSet == "" {
		return ""
	}
	var b v1Builder
	b.sep("mongo")
	b.sepBool(m.SRV)
	b.sepQuote(strings.Join(m.Hosts, ","))
	b.sepQuote(m.ReplicaSet)
	return string(b)
}

func v1MongoAuthWhere(cfg *db.Config) string {
	if !cfg.Engine.IsDocument() {
		return ""
	}
	m := cfg.Mongo
	if m.AuthMechanism == "" && m.AuthSource == "" && !m.DirectConnection {
		return ""
	}
	var b v1Builder
	b.sep("auth")
	b.sepQuote(m.AuthMechanism)
	b.sepQuote(m.AuthSource)
	b.sepBool(m.DirectConnection)
	return string(b)
}

func v1ClientCertWhere(cfg *db.Config) string {
	if cfg.CertFile == "" {
		return ""
	}
	var b v1Builder
	b.sep("cert")
	b.sepQuote(cfg.CertFile)
	b.sepQuote(cfg.KeyFile)
	return string(b)
}

func v1OracleWalletWhere(cfg *db.Config) string {
	if cfg.Oracle.Wallet == "" {
		return ""
	}
	var b v1Builder
	b.sep("oracle-wallet")
	b.sepQuote(cfg.Oracle.Wallet)
	return string(b)
}

func v1CertPinWhere(cfg *db.Config) string {
	if cfg.TLSFingerprint == "" {
		return ""
	}
	return "|pin|" + cfg.TLSFingerprint
}

func v1JumpWhere(cfg *db.Config) string {
	if !cfg.SSH.Enabled || cfg.SSH.Jump == "" {
		return ""
	}
	var b v1Builder
	b.sep("jump")
	b.sepQuote(cfg.SSH.Jump)
	return string(b)
}

func v1ProxyWhere(cfg *db.Config) string {
	if cfg.Proxy.Kind == "" {
		return ""
	}
	p := cfg.Proxy
	var b v1Builder
	b.sep("proxy")
	b.sep(p.Kind)
	b.sep(p.Host)
	b.sepInt(p.Port)
	b.sep(p.User)
	return string(b)
}

func v1IdentityWhere(cfg *db.Config) string {
	if cfg.Identity == "" && !cfg.ClearTextPassword {
		return ""
	}
	var b v1Builder
	b.sep("identity")
	b.sep(string(cfg.Identity))
	b.sep(cfg.IdentityRegion)
	b.sep(cfg.IdentityProfile)
	b.sepBool(cfg.ClearTextPassword)
	return string(b)
}

func v1OnConnectWhere(cfg *db.Config) string {
	o := cfg.OnConnect
	if o == (db.OnConnect{}) {
		return ""
	}
	var b v1Builder
	b.sep("onconnect")
	b.sepQuote(o.Before)
	b.sepBool(o.KeepRunning)
	b.sepQuote(o.ReadyAt)
	b.sepInt(o.ReadyWithin)
	b.sepQuote(o.After)
	b.sepQuote(o.Statements)
	return string(b)
}

func hasPipe(xs ...string) bool {
	for _, s := range xs {
		if strings.ContainsRune(s, '|') {
			return true
		}
	}
	return false
}

func hasDisabledSSHLeftovers(cfg *db.Config) bool {
	if cfg.SSH.Enabled {
		return false
	}
	s := cfg.SSH
	return s.Host != "" || s.Port != 0 || s.User != "" || s.KeyPath != "" || s.Jump != "" || s.UseAgent || s.PasswordCommand != ""
}

// v1KeyClean reports whether cfg has an unambiguous v1 keychain key that
// is safe to promote to v2.
func v1KeyClean(cfg *db.Config) bool {
	if hasDisabledSSHLeftovers(cfg) || cfg.ProtocolDiffersFromPort() {
		return false
	}
	r := cfg.Redis
	if !cfg.Engine.IsKeyValue() && (r.Mode != "" || r.Nodes != "" || r.Master != "" || r.SentinelUser != "") {
		return false
	}
	if hasPipe(
		cfg.ID, string(cfg.Engine), cfg.Host, cfg.User, cfg.Database,
		cfg.SSH.Host, cfg.SSH.User, cfg.SSH.KeyPath, cfg.SSH.Jump,
		string(r.Mode), r.Nodes, r.Master, r.SentinelUser,
		cfg.CertFile, cfg.KeyFile, cfg.Oracle.Wallet,
		cfg.Proxy.Kind, cfg.Proxy.Host, cfg.Proxy.User,
		string(cfg.Identity), cfg.IdentityRegion, cfg.IdentityProfile,
	) {
		return false
	}
	if cfg.Engine.IsDocument() {
		m := cfg.Mongo
		if hasPipe(m.ReplicaSet, m.AuthMechanism, m.AuthSource) {
			return false
		}
		for _, h := range m.Hosts {
			if strings.ContainsAny(h, "|,") {
				return false
			}
		}
	}
	return true
}

// v1FingerprintClean reports whether cfg and projectDir have an
// unambiguous v1 trust fingerprint that does not depend on fields newly
// covered in v2 (AskPassword, SSH.UseAgent).
func v1FingerprintClean(cfg *db.Config, projectDir string) bool {
	if !v1KeyClean(cfg) || cfg.AskPassword || (cfg.SSH.Enabled && cfg.SSH.UseAgent) {
		return false
	}
	if hasPipe(
		projectDir, string(cfg.TLS), cfg.CAFile, cfg.TLSFingerprint,
		cfg.PasswordEnv, cfg.PasswordCommand, cfg.SSH.PasswordCommand,
	) {
		return false
	}
	return true
}
