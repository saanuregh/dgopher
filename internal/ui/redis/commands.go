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
	shown := redact.Redis(args)
	refused := func(why string) { r.a.ShowError("Not allowed", why) }
	run := func() {
		kv, cfg := r.conn.KV(), r.conn.Config
		if kv == nil {
			r.a.ShowError("Not connected", cfg.Name+" is not connected.")
			return
		}
		if r.refuseIfBlocked(safety.ReviewRedis(&cfg, kv, args), shown, refused) {
			return
		}
		fb := fallback
		if fb != nil && safety.ReviewRedis(&cfg, kv, fb).Blocked != "" {
			fb = nil
		}
		r.runAudited(30*time.Second, false, func(ctx context.Context, record func(string, time.Time, error)) func() {
			cmd := args
			start := time.Now()
			out, err := kv.Do(ctx, cmd)
			record(redact.Redis(cmd), start, err)
			if err != nil && fb != nil && strings.Contains(strings.ToLower(err.Error()), "unknown command") {
				cmd = fb
				start = time.Now()
				out, err = kv.Do(ctx, cmd)
				record(redact.Redis(cmd), start, err)
			}
			if err == nil && strings.EqualFold(cmd[0], "RENAMENX") && out == int64(0) {
				err = fmt.Errorf("a key named %s already exists: nothing was renamed", cmd[2])
			}
			if strings.EqualFold(cmd[0], "SET") && len(cmd) > 3 {
				switch {
				case err == nil && out == nil && hasCommandFlag(cmd[3:], "XX"):
					err = fmt.Errorf("the key %s was deleted: reload it", cmd[1])
				case err == nil && out == nil && hasCommandFlag(cmd[3:], "NX"):
					err = fmt.Errorf("a key named %s already exists: nothing was created", cmd[1])
				case err != nil && strings.Contains(strings.ToUpper(err.Error()), "WRONGTYPE"):
					err = fmt.Errorf("the key %s is no longer a string: reload it (%w)", cmd[1], err)
				}
			}
			return func() {
				if err != nil {
					r.a.ShowReport(widgets.ErrorReportOf(strings.ToUpper(cmd[0])+" failed", err))
					return
				}
				if then != nil {
					then()
				}
			}
		})
	}
	r.guardedRun(guardedCommand{
		verdict: v,
		logged:  shown,
		refused: refused,
		title:   "Run " + strings.ToUpper(args[0]) + " on " + r.conn.Config.Name + "?",
		action:  "Run",
		preview: shown,
		run:     run,
	})
}

func hasCommandFlag(opts []string, flag string) bool {
	for _, opt := range opts {
		if strings.EqualFold(opt, flag) {
			return true
		}
	}
	return false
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

// refuseIfBlocked records and reports a blocked verdict, returning true
// when the command cannot proceed.
func (r *Tab) refuseIfBlocked(v safety.Verdict, logged string, refused func(string)) bool {
	if v.Blocked == "" {
		return false
	}
	r.a.RecordBlocked(r.conn, v.Blocked, logged)
	refused(v.Blocked)
	return true
}

// guardedRun records and reports a refused command; otherwise it runs the
// command, once the user agrees when the verdict asks for it.
func (r *Tab) guardedRun(g guardedCommand) {
	if r.refuseIfBlocked(g.verdict, g.logged, g.refused) {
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
