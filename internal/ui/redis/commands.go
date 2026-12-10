package redis

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/redact"
	"dgopher/internal/safety"
	"dgopher/internal/ui/widgets"
)

// write runs a command through the safety policy, then reloads the key.
func (r *Tab) write(args []string, then func()) { r.review(args, nil, "", then) }

// writeAsking is write, asking first on every environment, for reason.
func (r *Tab) writeAsking(args []string, reason string, then func()) {
	r.review(args, nil, reason, then)
}

// review runs a command through the safety policy, asking first for ask
// when it is set, then reloads the key; fallback runs instead when the
// server does not know the command.
func (r *Tab) review(args, fallback []string, ask string, then func()) {
	v := safety.ReviewRedis(&r.conn.Config, r.conn.KV(), args)
	// The fallback is reviewed too: it runs under the same answer.
	if fallback != nil {
		switch fv := safety.ReviewRedis(&r.conn.Config, r.conn.KV(), fallback); {
		case fv.Blocked != "":
			fallback = nil
		case fv.Confirm:
			v.Confirm = true
			for _, reason := range fv.Reasons {
				if !slices.Contains(v.Reasons, reason) {
					v.Reasons = append(v.Reasons, reason)
				}
			}
		}
	}
	if ask != "" && v.Blocked == "" {
		v.Confirm = true
		v.Reasons = append([]string{ask}, v.Reasons...)
	}
	if v.Blocked != "" {
		r.a.RecordBlocked(r.conn, v.Blocked, redact.Redis(args))
		r.a.ShowError("Not allowed", v.Blocked)
		return
	}
	run := func() {
		kv, cfg := r.conn.KV(), r.conn.Config
		r.a.Background(func() func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			start := time.Now()
			out, err := kv.Do(ctx, args)
			r.a.RecordRun(cfg, audit.KindCommand, cfg.Database, redact.Redis(args), -1, time.Since(start), err)
			if err != nil && fallback != nil && strings.Contains(strings.ToLower(err.Error()), "unknown command") {
				args = fallback
				start = time.Now()
				out, err = kv.Do(ctx, args)
				r.a.RecordRun(cfg, audit.KindCommand, cfg.Database, redact.Redis(args), -1, time.Since(start), err)
			}
			if err == nil && strings.EqualFold(args[0], "RENAMENX") && out == int64(0) {
				err = fmt.Errorf("a key named %s already exists: nothing was renamed", args[2])
			}
			return func() {
				if err != nil {
					r.a.ShowReport(widgets.ErrorReportOf(strings.ToUpper(args[0])+" failed", err))
					return
				}
				if then != nil {
					then()
				}
			}
		})
	}
	if v.Confirm {
		r.a.AskConfirm(r.conn, v, "Run "+strings.ToUpper(args[0])+" on "+r.conn.Config.Name+"?", "Run", redact.Redis(args), run)
		return
	}
	run()
}
