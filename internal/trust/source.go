package trust

import "dgopher/internal/db"

// PasswordSource is where a connection's password comes from. The values
// are in the order the connection form lists them, which indexes its
// labels by them.
type PasswordSource int

const (
	SourceKeychain PasswordSource = iota
	SourceEnv
	SourceCommand
	SourceAsk
	SourceIdentity // last: offered for an engine that takes a cloud identity's token
)

// PasswordSourceOf is where cfg's password comes from.
func PasswordSourceOf(cfg *db.Config) PasswordSource {
	switch {
	case cfg.Identity != "":
		return SourceIdentity
	case cfg.AskPassword:
		return SourceAsk
	case cfg.PasswordCommand != "":
		return SourceCommand
	case cfg.PasswordEnv != "":
		return SourceEnv
	}
	return SourceKeychain
}
