package trust

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"

	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/settings"
)

// Fingerprint identifies a connection by where it sends a password, how
// safely, and how it gets one: a change to any, as in a pull of the
// project, asks again.
func Fingerprint(cfg *db.Config, projectDir string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%s|%q|%s|%q|%s|%q|%q%s", projectDir, cfg.ID, addressWhere(cfg), cfg.TLS, cfg.CAFile,
		tunnelWhere(cfg), cfg.SSH.KeyPath, cfg.PasswordEnv, cfg.PasswordCommand, cfg.SSH.PasswordCommand,
		redisWhere(cfg)+mongoWhere(cfg)+clientCertWhere(cfg)+certPinWhere(cfg)+jumpWhere(cfg)+proxyWhere(cfg)+identityWhere(cfg)+onConnectWhere(cfg)+oracleWalletWhere(cfg)+mongoAuthWhere(cfg))))
	return hex.EncodeToString(sum[:])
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
