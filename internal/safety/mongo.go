package safety

import (
	"dgopher/internal/db"
	"dgopher/internal/mongosh"
)

// ReviewMongo applies the policy to a MongoDB shell statement, as
// ReviewRedis does to a Redis command: a read-only connection refuses
// writes, a risky statement asks everywhere and wants the connection's
// name typed on production, and any other write asks on production.
func ReviewMongo(cfg *db.Config, op mongosh.Op) Verdict {
	c := mongosh.Classify(op)
	return reviewCommand(cfg, c.Command, c.Writes, c.Risk)
}
