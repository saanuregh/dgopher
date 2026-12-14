package trust

import (
	"cmp"
	"net"
	"strconv"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/settings"
)

// Row is a row of what the agreement asks the user to agree to.
type Row struct {
	Label, Value string
	// Changed marks a row that differs from what the user agreed to last.
	Changed bool
}

// SecretDetails lists what decides where a connection sends its secrets,
// how safely, and what it runs to get them, a row each: what the user
// agrees to before a shared connection connects. None holds a secret.
// typed is the connection as saved, resolved the same with its SSH host
// resolved by this computer's ~/.ssh/config: an SSH host of that file is
// agreed to as it resolves, so that a changed bastion asks again.
func SecretDetails(typed, resolved *db.Config) []Row {
	typedJump := strings.TrimSpace(typed.SSH.Jump)
	cfg := resolved
	var out []Row
	add := func(label, value string) { out = append(out, Row{Label: label, Value: value}) }
	file := cfg.Engine.IsFile()
	if file {
		add("File", serverText(cfg))
	} else {
		add("Server", serverText(cfg))
		if cfg.TLSFingerprint != "" {
			add("TLS", "pinned: TLS, the server's certificate checked against the pin, not its host name")
			add("Pinned certificate", "SHA-256 "+cfg.TLSFingerprint)
		} else {
			add("TLS", tlsText(cfg.TLSInEffect()))
		}
		add("CA file", cmp.Or(cfg.CAFile, "none: the system's"))
		cert := "none"
		if cfg.CertFile != "" {
			cert = cfg.CertFile + ", key " + cfg.KeyFile
		}
		add("Client certificate", cert)
		if cfg.Oracle.Wallet != "" {
			add("Oracle wallet", cfg.Oracle.Wallet)
		}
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
	switch src := PasswordSourceOf(cfg); {
	case src == SourceCommand:
		add("Password", "printed by running "+cfg.PasswordCommand+" on this computer")
	case src == SourceEnv:
		add("Password", "the variable $"+cfg.PasswordEnv+" of this computer")
	case file:
	case src == SourceIdentity:
		add("Password", "none: the identity's token takes its place")
	case src == SourceAsk:
		add("Password", "asked for at each connect")
	default:
		add("Password", "the one kept for it in this computer's keychain, if any")
	}
	// A file may name a command or a variable beside the password's
	// source: they run, or are read, when the source gives nothing.
	if cfg.PasswordCommand != "" && PasswordSourceOf(cfg) != SourceCommand {
		add("Password command", "runs "+cfg.PasswordCommand+" on this computer")
	}
	if cfg.PasswordEnv != "" && PasswordSourceOf(cfg) != SourceEnv {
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
	if cfg.Engine.IsDocument() {
		m := cfg.Mongo
		if m.AuthMechanism != "" {
			val := m.AuthMechanism
			switch strings.ToUpper(m.AuthMechanism) {
			case "PLAIN":
				val = "PLAIN: sends the password as clear text, as LDAP logins need"
			case "MONGODB-AWS":
				val = "MONGODB-AWS: uses local AWS credentials from this computer"
			}
			add("Auth mechanism", val)
		}
		if m.AuthSource != "" {
			add("Auth source", m.AuthSource)
		}
		if m.DirectConnection {
			add("Direct connection", "yes: connects directly to this server alone")
		}
	}
	return out
}

// ProtectionDetails says how carefully the app treats a connection, each
// row marked when it differs from was, when the user agreed to one.
func ProtectionDetails(cfg *db.Config, was *settings.TrustedDetail) []Row {
	readOnly := "no"
	if cfg.ReadOnly {
		readOnly = "yes: the app refuses writes"
	}
	out := []Row{
		{Label: "Environment", Value: cfg.Env.Label(), Changed: was != nil && db.NormalizeEnvironment(was.Env) != db.NormalizeEnvironment(cfg.Env)},
		{Label: "Read-only", Value: readOnly, Changed: was != nil && was.ReadOnly != cfg.ReadOnly},
	}
	chatRows := "yes: reads the AI chat runs send rows to its agent"
	if cfg.NoRowsToChat {
		chatRows = "no: the AI chat's agent sees the schema, no data"
	}
	out = append(out, Row{Label: "Rows to the AI chat", Value: chatRows, Changed: was != nil && was.NoRowsToChat != cfg.NoRowsToChat})
	if cfg.Engine.Transactions() {
		commit := "automatic: each statement commits"
		if cfg.ManualCommit() {
			commit = "manual: writes wait for Commit"
		}
		out = append(out, Row{Label: "Commit", Value: commit, Changed: was != nil && was.ManualCommit != cfg.ManualCommit()})
	}
	return out
}

// commandRuns says that line runs on this computer, "" for no command.
func commandRuns(line string) string {
	if line = strings.TrimSpace(line); line == "" {
		return ""
	}
	return "runs " + line + " on this computer"
}

// beforeText says what the Run before command of o does, as the
// agreement lists it.
func beforeText(o db.OnConnect) string {
	text := commandRuns(o.Before)
	switch {
	case !o.KeepRunning:
		return text + ", waited for until it ends"
	case o.ReadyAt != "":
		return text + ", kept running; ready when " + o.ReadyAt + " opens"
	}
	return text + ", kept running"
}
