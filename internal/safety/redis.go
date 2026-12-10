package safety

import (
	"fmt"
	"strings"

	"dgopher/internal/db"
)

// ReviewRedis applies the policy to a Redis command.
func ReviewRedis(cfg *db.Config, kv *db.KV, args []string) Verdict {
	var v Verdict
	if len(args) == 0 {
		return v
	}
	name := strings.ToUpper(args[0])
	if why := db.StatefulCommand(args); why != "" {
		v.Blocked = why
		return v
	}
	readOnly := kv != nil && kv.IsReadOnly(args...)
	if !readOnly {
		v.Writes = true
	}
	if cfg.ReadOnly && !readOnly {
		v.Blocked = fmt.Sprintf("%s is read-only: %s writes. Edit the connection to allow writes.", cfg.Name, name)
		return v
	}
	if risk := db.RiskOf(args); risk != "" {
		v.Confirm = true
		v.Reasons = append(v.Reasons, risk)
		if cfg.Env == db.Production {
			v.TypeName = true
		}
		return v
	}
	if cfg.Env == db.Production && !readOnly {
		v.Confirm = true
		v.Reasons = append(v.Reasons, name+" changes data on production")
	}
	return v
}
