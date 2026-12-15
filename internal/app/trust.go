package app

import (
	"slices"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/settings"
	"dgopher/internal/trust"
)

// trusted reports whether a connection may connect without asking: the
// user agreed to it as it is (trustCheck).
func (a *App) trusted(cn *connection.Conn) bool {
	ask, _ := a.trustCheck(cn)
	return !ask
}

// trust records that the user agreed to the connection as it is: its
// fingerprint, and the details a later prompt compares with.
func (a *App) trust(cn *connection.Conn) {
	changed := false
	if fp := trust.Fingerprint(&cn.Config, cn.Project.Dir); !slices.Contains(a.settings.TrustedShared, fp) {
		a.settings.TrustedShared = append(a.settings.TrustedShared, fp)
		changed = true
	}
	if v1, ok := trust.V1Fingerprint(&cn.Config, cn.Project.Dir); ok && slices.Contains(a.settings.TrustedShared, v1) {
		a.settings.TrustedShared = slices.DeleteFunc(a.settings.TrustedShared, func(s string) bool { return s == v1 })
		changed = true
	}
	now := trust.Snapshot(&cn.Config, secretDetails(&cn.Config))
	key := trustKey(cn)
	if was, ok := a.settings.TrustedDetails[key]; !ok || !slices.Equal(was.Rows, now.Rows) || was.Env != now.Env ||
		was.ReadOnly != now.ReadOnly || was.ManualCommit != now.ManualCommit || was.NoRowsToChat != now.NoRowsToChat {
		if a.settings.TrustedDetails == nil {
			a.settings.TrustedDetails = map[string]settings.TrustedDetail{}
		}
		a.settings.TrustedDetails[key] = now
		changed = true
	}
	if changed {
		a.SaveSettings()
	}
}

// trustKey is what the details a user agreed to are kept by: the project
// folder and the connection's ID.
func trustKey(cn *connection.Conn) string { return trust.DetailsKey(cn.Project.Dir, cn.Config.ID) }

// removeTrustedFingerprints removes cfg's v2 and (when clean) v1 fingerprints
// from TrustedShared, reporting whether any entry was removed.
func (a *App) removeTrustedFingerprints(cfg *db.Config, projectDir string) bool {
	fp := trust.Fingerprint(cfg, projectDir)
	v1, v1OK := trust.V1Fingerprint(cfg, projectDir)
	before := len(a.settings.TrustedShared)
	a.settings.TrustedShared = slices.DeleteFunc(a.settings.TrustedShared, func(s string) bool {
		return s == fp || (v1OK && s == v1)
	})
	return len(a.settings.TrustedShared) != before
}

// trustCheck compares a connection with what the user last agreed to:
// whether to ask before it connects, and the details to show, those that
// changed since marked. It asks when its fingerprint is new, when where
// its secrets go or how safely changed, or when the care taken with it
// dropped. A connection trusted before the details were kept has none to
// compare with: it asks only for a new fingerprint, and trust keeps the
// values it has as the baseline.
func (a *App) trustCheck(cn *connection.Conn) (ask bool, details []agreementRow) {
	cfg := &cn.Config
	trusted := slices.Contains(a.settings.TrustedShared, trust.Fingerprint(cfg, cn.Project.Dir))
	if !trusted {
		if v1, ok := trust.V1Fingerprint(cfg, cn.Project.Dir); ok {
			trusted = slices.Contains(a.settings.TrustedShared, v1)
		}
	}
	ask = !trusted
	details = secretDetails(cfg)
	was, ok := a.settings.TrustedDetails[trustKey(cn)]
	if !ok {
		return ask, append(details, trust.ProtectionDetails(cfg, nil)...)
	}
	now := trust.DetailRows(details)
	for i, row := range now {
		if !slices.Contains(was.Rows, row) {
			details[i].Changed, ask = true, true
		}
	}
	if slices.ContainsFunc(was.Rows, func(row string) bool { return !slices.Contains(now, row) }) {
		ask = true
	}
	return ask || trust.ProtectionDropped(was, cfg), append(details, trust.ProtectionDetails(cfg, &was)...)
}

// secretDetails are the details the user agrees to before cfg connects
// (trust.SecretDetails), its SSH host resolved by ~/.ssh/config.
func secretDetails(cfg *db.Config) []agreementRow {
	resolved := withAlias(*cfg)
	return trust.SecretDetails(cfg, &resolved)
}
