package trust

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"

	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/settings"
)

// Fingerprint identifies a connection by where it sends a password, how
// safely, and how it gets one: a change to any, as in a pull of the
// project, asks again.
func Fingerprint(cfg *db.Config, projectDir string) string {
	c := newCanonical()
	c.field(projectDir)
	c.field(cfg.ID)
	c = append(c, addressWhere(cfg)...)
	c.field(string(cfg.TLS))
	c.field(cfg.CAFile)
	c = append(c, tunnelWhere(cfg)...)
	if cfg.SSH.Enabled {
		c.field(cfg.SSH.KeyPath)
		c.boolField(cfg.SSH.UseAgent)
		c.field(cfg.SSH.PasswordCommand)
	}
	c.field(cfg.PasswordEnv)
	c.field(cfg.PasswordCommand)
	c.boolField(cfg.AskPassword)
	c = append(c, redisWhere(cfg)...)
	c = append(c, mongoWhere(cfg)...)
	c = append(c, clientCertWhere(cfg)...)
	c = append(c, certPinWhere(cfg)...)
	c = append(c, jumpWhere(cfg)...)
	c = append(c, proxyWhere(cfg)...)
	c = append(c, identityWhere(cfg)...)
	c = append(c, onConnectWhere(cfg)...)
	c = append(c, oracleWalletWhere(cfg)...)
	c = append(c, mongoAuthWhere(cfg)...)
	sum := sha256.Sum256(c)
	return hex.EncodeToString(sum[:])
}

// V1Fingerprint is the pre-v2 trust fingerprint of cfg, returned only
// when cfg and projectDir are unambiguous under v1 framing and do not
// depend on fields newly protected in v2 (AskPassword, SSH.UseAgent).
func V1Fingerprint(cfg *db.Config, projectDir string) (string, bool) {
	if !v1FingerprintClean(cfg, projectDir) {
		return "", false
	}
	var b v1Builder
	b.raw(projectDir)
	b.sep(cfg.ID)
	b.sep(v1AddressWhere(cfg))
	b.sep(string(cfg.TLS))
	b.sepQuote(cfg.CAFile)
	b.sep(v1TunnelWhere(cfg))
	b.sepQuote(cfg.SSH.KeyPath)
	b.sep(cfg.PasswordEnv)
	b.sepQuote(cfg.PasswordCommand)
	b.sepQuote(cfg.SSH.PasswordCommand)
	b.raw(v1RedisWhere(cfg))
	b.raw(v1MongoWhere(cfg))
	b.raw(v1ClientCertWhere(cfg))
	b.raw(v1CertPinWhere(cfg))
	b.raw(v1JumpWhere(cfg))
	b.raw(v1ProxyWhere(cfg))
	b.raw(v1IdentityWhere(cfg))
	b.raw(v1OnConnectWhere(cfg))
	b.raw(v1OracleWalletWhere(cfg))
	b.raw(v1MongoAuthWhere(cfg))
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), true
}

// DetailsKey is what the details a user agreed to are kept by: the
// project folder and the connection's ID.
func DetailsKey(projectDir, id string) string { return projectDir + "\x00" + id }

// Snapshot is a connection as the user agrees to it, without a secret:
// its secret details (SecretDetails) and the care taken with it.
func Snapshot(cfg *db.Config, details []Row) settings.TrustedDetail {
	return settings.TrustedDetail{Rows: DetailRows(details), Env: cfg.Env, ReadOnly: cfg.ReadOnly, ManualCommit: cfg.ManualCommit(),
		NoRowsToChat: cfg.NoRowsToChat}
}

// DetailRows are details as a snapshot keeps them, "Label: value".
func DetailRows(details []Row) []string {
	return lists.Map(details, func(d Row) string { return d.Label + ": " + d.Value })
}

// ProtectionDropped reports whether a connection is treated with less
// care than when the user agreed to it: a less careful environment,
// read-only no more, auto-commit where commits were manual, or its rows
// sent to the AI chat where they were kept from it. More care asks
// nothing.
func ProtectionDropped(was settings.TrustedDetail, cfg *db.Config) bool {
	rank := func(e db.Environment) int { return slices.Index(db.Environments(), db.NormalizeEnvironment(e)) }
	return rank(cfg.Env) < rank(was.Env) || was.ReadOnly && !cfg.ReadOnly || was.ManualCommit && !cfg.ManualCommit() ||
		was.NoRowsToChat && !cfg.NoRowsToChat
}
