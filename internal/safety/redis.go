package safety

import (
	"fmt"
	"strings"

	"dgopher/internal/db"
)

// ReviewRedis applies the policy to a Redis command.
func ReviewRedis(cfg *db.Config, kv *db.KV, args []string) Verdict {
	if len(args) == 0 {
		return Verdict{}
	}
	if why := db.StatefulCommand(args); why != "" {
		return Verdict{Blocked: why}
	}
	readOnly := kv != nil && kv.IsReadOnly(args...)
	return reviewCommand(cfg, strings.ToUpper(args[0]), !readOnly, db.RiskOf(args))
}

// reviewCommand is the policy for a command of a store without SQL, as
// Redis's and the MongoDB shell's: a read-only connection refuses a
// write, a risky command asks everywhere and wants the connection's name
// typed on production, and any other write asks on production.
func reviewCommand(cfg *db.Config, command string, writes bool, risk string) Verdict {
	v := Verdict{Writes: writes}
	if cfg.ReadOnly && writes {
		v.Blocked = fmt.Sprintf("%s is read-only: %s writes. Edit the connection to allow writes.", cfg.Name, command)
		return v
	}
	if risk != "" {
		v.Confirm = true
		v.Reasons = append(v.Reasons, risk)
		if cfg.Env == db.Production {
			v.TypeName = true
		}
		return v
	}
	if cfg.Env == db.Production && writes {
		v.Confirm = true
		v.Reasons = append(v.Reasons, command+" changes data on production")
	}
	return v
}
