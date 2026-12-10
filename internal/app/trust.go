package app

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/project"
	"dgopher/internal/settings"
)

// sharedFingerprint identifies a connection by where it sends a
// password, how safely, and how it gets one: a change to any, as in a
// pull of the project, asks again.
func sharedFingerprint(cfg *db.Config, projectDir string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%s|%d|%s|%s|%s|%q|%v|%s|%d|%s|%q|%s|%q|%q%s", projectDir, cfg.ID, cfg.Engine, cfg.Host, cfg.Port,
		cfg.User, cfg.Database, cfg.TLS, cfg.CAFile, cfg.SSH.Enabled, cfg.SSH.Host, cfg.SSH.Port, cfg.SSH.User, cfg.SSH.KeyPath,
		cfg.PasswordEnv, cfg.PasswordCommand, cfg.SSH.PasswordCommand, redisWhere(cfg)+mongoWhere(cfg)+clientCertWhere(cfg)+jumpWhere(cfg)+proxyWhere(cfg)+identityWhere(cfg)+onConnectWhere(cfg))))
	return hex.EncodeToString(sum[:])
}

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
	if fp := sharedFingerprint(&cn.Config, cn.Project.Dir); !slices.Contains(a.settings.TrustedShared, fp) {
		a.settings.TrustedShared = append(a.settings.TrustedShared, fp)
		changed = true
	}
	now := trustSnapshot(&cn.Config)
	key := trustKey(cn)
	if was, ok := a.settings.TrustedDetails[key]; !ok || !slices.Equal(was.Rows, now.Rows) || was.Env != now.Env ||
		was.ReadOnly != now.ReadOnly || was.ManualCommit != now.ManualCommit {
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
func trustKey(cn *connection.Conn) string { return trustKeyOf(cn.Project.Dir, cn.Config.ID) }

func trustKeyOf(projectDir, id string) string { return projectDir + "\x00" + id }

// trustSnapshot is a connection as the user agrees to it, without a
// secret.
func trustSnapshot(cfg *db.Config) settings.TrustedDetail {
	return settings.TrustedDetail{Rows: detailRows(secretDetails(cfg)), Env: cfg.Env, ReadOnly: cfg.ReadOnly, ManualCommit: cfg.ManualCommit(),
		NoRowsToChat: cfg.NoRowsToChat}
}

// detailRows are details as a snapshot keeps them, "Label: value".
func detailRows(details []agreementRow) []string {
	return lists.Map(details, func(d agreementRow) string { return d.Label + ": " + d.Value })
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
	ask = !slices.Contains(a.settings.TrustedShared, sharedFingerprint(cfg, cn.Project.Dir))
	details = secretDetails(cfg)
	was, ok := a.settings.TrustedDetails[trustKey(cn)]
	if !ok {
		return ask, append(details, protectionDetails(cfg, nil)...)
	}
	now := detailRows(details)
	for i, row := range now {
		if !slices.Contains(was.Rows, row) {
			details[i].Changed, ask = true, true
		}
	}
	if slices.ContainsFunc(was.Rows, func(row string) bool { return !slices.Contains(now, row) }) {
		ask = true
	}
	return ask || protectionDropped(was, cfg), append(details, protectionDetails(cfg, &was)...)
}

// protectionDropped reports whether a connection is treated with less
// care than when the user agreed to it: a less careful environment,
// read-only no more, auto-commit where commits were manual, or its rows
// sent to the AI chat where they were kept from it. More care asks
// nothing.
func protectionDropped(was settings.TrustedDetail, cfg *db.Config) bool {
	rank := func(e db.Environment) int { return slices.Index(db.Environments(), db.NormalizeEnvironment(e)) }
	return rank(cfg.Env) < rank(was.Env) || was.ReadOnly && !cfg.ReadOnly || was.ManualCommit && !cfg.ManualCommit() ||
		was.NoRowsToChat && !cfg.NoRowsToChat
}

// secretDetails lists what decides where a connection sends its secrets,
// how safely, and what it runs to get them, a row each: what the user
// agrees to before a shared connection connects. None holds a secret.
func secretDetails(cfg *db.Config) []agreementRow {
	// An SSH host of ~/.ssh/config is agreed to as this computer's file
	// resolves it, so that a changed bastion asks again.
	typedJump := strings.TrimSpace(cfg.SSH.Jump)
	resolved := withAlias(*cfg)
	cfg = &resolved
	var out []agreementRow
	add := func(label, value string) { out = append(out, agreementRow{Label: label, Value: value}) }
	file := cfg.Engine.IsFile()
	if file {
		add("File", serverText(cfg))
	} else {
		add("Server", serverText(cfg))
		add("TLS", tlsText(cfg.TLS))
		add("CA file", cmp.Or(cfg.CAFile, "none: the system's"))
		cert := "none"
		if cfg.CertFile != "" {
			cert = cfg.CertFile + ", key " + cfg.KeyFile
		}
		add("Client certificate", cert)
		proxy := "none"
		if p := cfg.Proxy; p.Kind != "" {
			proxy = strings.ToUpper(p.Kind) + " " + net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
			if p.User != "" {
				proxy = strings.ToUpper(p.Kind) + " " + p.User + "@" + net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
			}
		}
		add("Proxy", proxy)
		ssh := "none"
		if s := cfg.SSH; s.Enabled {
			ssh = s.User + "@" + net.JoinHostPort(s.Host, strconv.Itoa(cmp.Or(s.Port, 22)))
			if s.KeyPath != "" {
				ssh += ", key " + s.KeyPath
			}
			if s.UseAgent {
				ssh += ", the SSH agent"
			}
			if s.Alias != "" {
				ssh = s.Alias + ", from ~/.ssh/config on this computer: " + ssh
			}
		}
		add("SSH", ssh)
		if cfg.SSH.Enabled {
			jumps := cmp.Or(cfg.SSH.Jump, "none")
			if cfg.SSH.Alias != "" && typedJump == "" && cfg.SSH.Jump != "" {
				jumps += ", from ~/.ssh/config"
			}
			add("Jump hosts", jumps)
		}
	}
	switch src := sourceOf(cfg); {
	case src == sourceCommand:
		add("Password", "printed by running "+cfg.PasswordCommand+" on this computer")
	case src == sourceEnv:
		add("Password", "the variable $"+cfg.PasswordEnv+" of this computer")
	case file:
	case src == sourceIdentity:
		add("Password", "none: the identity's token takes its place")
	case src == sourceAsk:
		add("Password", "asked for at each connect")
	default:
		add("Password", "the one kept for it in this computer's keychain, if any")
	}
	// A file may name a command or a variable beside the password's
	// source: they run, or are read, when the source gives nothing.
	if cfg.PasswordCommand != "" && sourceOf(cfg) != sourceCommand {
		add("Password command", "runs "+cfg.PasswordCommand+" on this computer")
	}
	if cfg.PasswordEnv != "" && sourceOf(cfg) != sourceEnv {
		add("Password variable", "$"+cfg.PasswordEnv)
	}
	switch {
	case cfg.SSH.Enabled && cfg.SSH.PasswordCommand != "":
		add("SSH secret", "printed by running "+cfg.SSH.PasswordCommand+" on this computer")
	case cfg.SSH.Enabled && !file:
		add("SSH secret", "the one kept for it in this computer's keychain, if any")
	}
	if cfg.Identity != "" {
		add("Identity", cfg.Identity.Label()+": runs "+commandText(db.IdentityCommand(cfg))+" on this computer, and sends the cloud token it prints")
	}
	if o := cfg.OnConnect; strings.TrimSpace(o.Before) != "" {
		add("Run before", beforeText(o))
		add("Run after", cmp.Or(commandRuns(o.After), "none"))
	} else if strings.TrimSpace(o.After) != "" {
		add("Run after", commandRuns(o.After))
	}
	if s := strings.TrimSpace(cfg.OnConnect.Statements); s != "" {
		add("Statements", s)
	}
	if cfg.Engine.ClearTextPassword() || cfg.ClearTextPassword {
		clear := "no"
		if cfg.ClearTextPassword {
			clear = "yes: the password goes as it is, as LDAP and PAM logins need"
		}
		add("Clear-text password", clear)
	}
	return out
}

// protectionDetails says how carefully the app treats a connection, each
// row marked when it differs from was, when the user agreed to one.
func protectionDetails(cfg *db.Config, was *settings.TrustedDetail) []agreementRow {
	readOnly := "no"
	if cfg.ReadOnly {
		readOnly = "yes: the app refuses writes"
	}
	out := []agreementRow{
		{Label: "Environment", Value: cfg.Env.Label(), Changed: was != nil && db.NormalizeEnvironment(was.Env) != db.NormalizeEnvironment(cfg.Env)},
		{Label: "Read-only", Value: readOnly, Changed: was != nil && was.ReadOnly != cfg.ReadOnly},
	}
	chatRows := "yes: reads the AI chat runs send rows to its agent"
	if cfg.NoRowsToChat {
		chatRows = "no: the AI chat's agent sees the schema, no data"
	}
	out = append(out, agreementRow{Label: "Rows to the AI chat", Value: chatRows, Changed: was != nil && was.NoRowsToChat != cfg.NoRowsToChat})
	if cfg.Engine.Transactions() {
		commit := "automatic: each statement commits"
		if cfg.ManualCommit() {
			commit = "manual: writes wait for Commit"
		}
		out = append(out, agreementRow{Label: "Commit", Value: commit, Changed: was != nil && was.ManualCommit != cfg.ManualCommit()})
	}
	return out
}

// tlsText says how safely a TLS mode sends the password.
func tlsText(m db.TLSMode) string {
	switch m {
	case db.TLSPrefer:
		return "prefer, unverified: TLS if the server offers it, its certificate not checked; else none"
	case db.TLSRequire:
		return "require, unverified: TLS, the server's certificate not checked"
	case db.TLSVerifyFull:
		return "verify-full: TLS, the server's certificate and host name checked"
	}
	return "off: no TLS, the password and the data go as they are"
}

// commandText writes a command's words as a shell would read them back,
// quoting a word with a space, a quote or another such character.
func commandText(argv []string) string {
	words := make([]string, len(argv))
	for i, w := range argv {
		plain := w != "" && !strings.ContainsFunc(w, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:=@,+%", r))
		})
		if plain {
			words[i] = w
		} else {
			words[i] = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
		}
	}
	return strings.Join(words, " ")
}

// serverText says which server a connection goes to: the engine, the user
// and the address, and the database; a file's path.
func serverText(cfg *db.Config) string {
	if cfg.Engine.IsFile() {
		return cfg.Engine.Label() + " file " + cfg.Database
	}
	where := cfg.Engine.Label() + " at " + cfg.User + "@" + cfg.Host
	if cfg.Port > 0 {
		where += fmt.Sprintf(":%d", cfg.Port)
	}
	switch cfg.Redis.Mode {
	case db.RedisCluster:
		where += " and the nodes of its cluster"
		if cfg.Redis.Nodes != "" {
			where += ", " + cfg.Redis.Nodes + " among them"
		}
	case db.RedisSentinel:
		where = "the Redis master " + cfg.Redis.Master + " that the sentinels at " + cfg.Host + ":" + strconv.Itoa(cfg.Port)
		if cfg.Redis.Nodes != "" {
			where += ", " + cfg.Redis.Nodes
		}
		where += " name"
		if cfg.Redis.SentinelUser != "" {
			where += ", logging in to them as " + cfg.Redis.SentinelUser
		}
	}
	if cfg.Database != "" {
		where += ", database " + cfg.Database
	}
	return where
}

// sharedDestination says where a shared connection would send what.
func sharedDestination(cfg *db.Config, projectName string) string {
	where := serverText(cfg)
	if cfg.SSH.Enabled {
		where += ", through SSH " + cfg.SSH.User + "@" + cfg.SSH.Host
	}
	if cfg.Engine.IsFile() {
		return "The project " + projectName + " (" + project.File + ") asks to open the " + where + ". Open it only if you expect this file."
	}
	if cfg.Proxy.Kind != "" {
		where += ", through the proxy " + cfg.Proxy.Host
	}
	secret := "the password you type or keep for it"
	switch {
	case cfg.Identity != "":
		secret = "a token of your cloud login, printed by running the command " + commandText(db.IdentityCommand(cfg)) + " on this computer"
	case cfg.PasswordCommand != "":
		secret = "the password printed by running the command " + cfg.PasswordCommand + " on this computer"
	case cfg.PasswordEnv != "":
		secret = "the password in $" + cfg.PasswordEnv
	}
	if cfg.ClearTextPassword && cfg.Identity == "" {
		secret += " as clear text"
	}
	if cfg.SSH.Enabled && cfg.SSH.PasswordCommand != "" {
		secret += ", and the SSH secret printed by running the command " + cfg.SSH.PasswordCommand
	}
	return "The project " + projectName + " (" + project.File + ") asks to connect to " + where + ", sending " + secret + ". Connect only if you expect this destination and these commands."
}
