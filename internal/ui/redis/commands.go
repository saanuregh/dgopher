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
	run := func() {
		kv := r.conn.KV()
		r.runAudited(30*time.Second, false, func(ctx context.Context, record func(string, time.Time, error)) func() {
			start := time.Now()
			out, err := kv.Do(ctx, args)
			record(redact.Redis(args), start, err)
			if err != nil && fallback != nil && strings.Contains(strings.ToLower(err.Error()), "unknown command") {
				args = fallback
				start = time.Now()
				out, err = kv.Do(ctx, args)
				record(redact.Redis(args), start, err)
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
	shown := redact.Redis(args)
	r.guardedRun(guardedCommand{
		verdict: v,
		logged:  shown,
		refused: func(why string) { r.a.ShowError("Not allowed", why) },
		title:   "Run " + strings.ToUpper(args[0]) + " on " + r.conn.Config.Name + "?",
		action:  "Run",
		preview: shown,
		run:     run,
	})
}

// guardedCommand is a command the safety policy has reviewed, with what
// its call site shows when the policy refuses it or asks first.
type guardedCommand struct {
	verdict safety.Verdict
	// logged is the command's redacted text, recorded when it is refused.
	logged  string
	refused func(why string)
	title   string
	action  string
	preview string
	run     func()
}

// guardedRun records and reports a refused command; otherwise it runs the
// command, once the user agrees when the verdict asks for it.
func (r *Tab) guardedRun(g guardedCommand) {
	if g.verdict.Blocked != "" {
		r.a.RecordBlocked(r.conn, g.verdict.Blocked, g.logged)
		g.refused(g.verdict.Blocked)
		return
	}
	if g.verdict.Confirm {
		r.a.AskConfirm(r.conn, g.verdict, g.title, g.action, g.preview, g.run)
		return
	}
	g.run()
}

// runAudited does work in the background under a timeout; work calls
// record with the redacted text of each command it sends, which goes to
// the audit log, and to the query history too when typed.
func (r *Tab) runAudited(timeout time.Duration, typed bool, work func(ctx context.Context, record func(logged string, began time.Time, err error)) func()) {
	cfg := r.conn.Config
	record := func(logged string, began time.Time, err error) {
		if typed {
			r.a.RecordTyped(cfg, audit.TypedRun{Kind: audit.KindCommand, Database: cfg.Database, Sent: logged, Rows: -1, Took: time.Since(began), Err: err, History: true})
			return
		}
		r.a.RecordRun(cfg, audit.KindCommand, cfg.Database, logged, -1, time.Since(began), err)
	}
	r.a.Background(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		return work(ctx, record)
	})
}
