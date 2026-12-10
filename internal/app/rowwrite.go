package app

import (
	"context"
	"errors"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/safety"
)

// writeStopLoss is what stopping db.WriteRows loses, as a job's title says:
// its one transaction, or the table it made, goes, except the rows written
// so far into a ClickHouse table that was there.
func writeStopLoss(e db.Engine, creates bool) string {
	if !e.Transactions() && !creates {
		return "stopping it keeps the rows written so far."
	}
	return "stopping it rolls it back, and nothing of it stays."
}

// dropBlocked is why the policy refuses the DROP TABLE statements a
// failed write runs (db.DropCreatedTable), "" when it allows them.
func dropBlocked(cfg *db.Config, drops []string) string {
	if len(drops) == 0 {
		return ""
	}
	// Its ask is not added: each DROP removes only a table this run creates, and the preview the user confirms shows it.
	return safety.ReviewSQL(cfg, safety.Analyze(cfg, drops)).Blocked
}

// dropNotice is the line of a write's preview that names the DROP TABLE
// a failure runs.
func dropNotice(drop string) string {
	return "If this fails, a table it created is dropped: " + drop
}

// writeRows runs db.WriteRows on a session of its own of a database of
// pool, recording in the audit log each statement it runs but the
// INSERTs, which the caller's entry counts.
func writeRows(ctx context.Context, a *App, pool *db.DB, cfg db.Config, database string, plan db.WritePlan, src db.RowSource) (int64, error) {
	if pool == nil {
		return 0, errors.New("not connected")
	}
	d, err := pool.Database(ctx, database)
	if err != nil {
		return 0, err
	}
	sess, err := d.Session(ctx)
	if err != nil {
		return 0, err
	}
	defer sess.Close()
	return db.WriteRows(ctx, sess, plan, src, func(sql string, took time.Duration, err error) {
		a.RecordRun(cfg, audit.KindStatement, database, sql, -1, took, err)
	})
}
