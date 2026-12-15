package trust

import (
	"fmt"
	"strconv"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/project"
)

// SharedDestination says where a shared connection would send what.
func SharedDestination(cfg *db.Config, projectName string) string {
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
	if r, ok := db.SQL(cfg.Engine); ok && r.ConnectionFields().NoHost {
		// A hosted service, reached by its name.
		return strings.TrimSpace(cfg.Engine.Label() + " " + cfg.Database)
	}
	where := cfg.Engine.Label() + " at " + cfg.User + "@" + cfg.Host
	if cfg.Port > 0 {
		where += fmt.Sprintf(":%d", cfg.Port)
	}
	if cfg.UsesHTTP() {
		where += " (HTTP)"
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
	if cfg.Engine.IsDocument() {
		m := cfg.Mongo
		if m.SRV {
			where += " via DNS SRV"
		}
		if len(m.Hosts) > 0 {
			where += ", " + strings.Join(m.Hosts, ", ")
		}
		if m.ReplicaSet != "" {
			where += ", replica set " + m.ReplicaSet
		}
	}
	if cfg.Database != "" {
		where += ", database " + cfg.Database
	}
	return where
}
