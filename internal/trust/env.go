package trust

import (
	"fmt"
	"strings"

	"dgopher/internal/db"
)

// projectEnvPrefix is what the environment variables named by a project
// file must start with: a cloned repository may not have the app send
// GITHUB_TOKEN, or any other variable, to a host of its choice.
const projectEnvPrefix = "DGOPHER_"

// EnvAllowed says why a connection may not read its password from its
// environment variable, "" when it may.
func EnvAllowed(cfg *db.Config) string {
	if cfg.PasswordEnv == "" || strings.HasPrefix(cfg.PasswordEnv, projectEnvPrefix) {
		return ""
	}
	return fmt.Sprintf("A connection may only read its password from a variable whose name starts with %s, not %s.", projectEnvPrefix, cfg.PasswordEnv)
}
