package dashboard

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/params"
	"dgopher/internal/safety"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/chart"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"
)

const (
	// maxRows is how many rows a panel reads of its result.
	maxRows = 5000
	// runTimeout is how long a panel's query may run on a connection
	// without a statement timeout.
	runTimeout = time.Minute
)

// prepared is a panel's statement, bound and reviewed, ready to run.
type prepared struct {
	sql   string
	args  []any
	typed string // the panel's statement as written, when ${var} values changed it
	shown string // the parameters' values
}

// prepare binds a panel's parameters and puts its statement through the
// safety policy: a dashboard runs one read, which the policy lets run
// without asking.
func prepare(cn *connection.Conn, sql string, values map[string]params.Input) (prepared, error) {
	cfg := cn.Config
	d := db.LexDialect(cfg.Engine)
	stmts := sqltext.SplitWith(sql, d, sqltext.SplitOptions{Mode: sqltext.SemicolonOnly})
	if len(stmts) != 1 {
		return prepared{}, fmt.Errorf("a panel runs one statement, and its query holds %d", len(stmts))
	}
	bound, args, shown, err := params.Bind(stmts[0].Text, cfg.Engine, d, values)
	if err != nil {
		return prepared{}, err
	}
	if len(sqltext.SplitWith(bound, d, sqltext.SplitOptions{Mode: sqltext.SemicolonOnly})) != 1 {
		return prepared{}, errors.New("a ${…} value adds a statement to the panel's query: it is not run")
	}
	if err := safety.CheckRead(&cfg, bound); err != nil {
		return prepared{}, panelRefusal(err, "its query")
	}
	p := prepared{sql: bound, args: args, shown: shown}
	if bound != stmts[0].Text {
		p.typed = stmts[0].Text
	}
	return p, nil
}

// CheckRead says why a statement cannot be a panel's: a panel runs one
// statement that reads. What the connection's policy says of it is
// checked when the panel runs, with its values bound.
func CheckRead(cn *connection.Conn, sql string) error {
	d := db.LexDialect(cn.Config.Engine)
	stmts := sqltext.SplitWith(sql, d, sqltext.SplitOptions{Mode: sqltext.SemicolonOnly})
	if len(stmts) != 1 {
		return fmt.Errorf("a panel runs one statement, and this holds %d", len(stmts))
	}
	err := safety.CheckRead(&cn.Config, stmts[0].Text)
	var r *safety.ReadRefusal
	if errors.As(err, &r) && (r.Kind == safety.PolicyBlocks || r.Kind == safety.NeedsConfirmation) {
		return nil
	}
	return panelRefusal(err, "this")
}

// panelRefusal words safety.CheckRead's refusal for a panel; holder names
// the text counted when it holds more than one statement.
func panelRefusal(err error, holder string) error {
	var r *safety.ReadRefusal
	if !errors.As(err, &r) {
		return err
	}
	switch r.Kind {
	case safety.NotOneStatement:
		return fmt.Errorf("a panel runs one statement, and %s holds %d", holder, r.Statements)
	case safety.NotARead, safety.DangerousRead:
		return fmt.Errorf("a dashboard runs reads only, and %s is not one", verbOf(r.Analysis))
	case safety.PolicyBlocks:
		return errors.New(r.Verdict.Blocked)
	default:
		return errors.New("this query needs your confirmation first, which a dashboard cannot ask: run it in an editor")
	}
}

func verbOf(a sqltext.Analysis) string {
	if a.Verb == "" {
		return "a statement the app cannot classify"
	}
	return a.Verb
}

// panelTimeout is how long a panel's query may run: the connection's
// statement timeout, else runTimeout.
func panelTimeout(cfg db.Config) time.Duration {
	if d := time.Duration(cfg.StatementTimeout) * time.Second; d > 0 {
		return d
	}
	return runTimeout
}

// run runs a panel's statement on a session of its own, in a read-only
// transaction where the engine has one, and reads up to maxRows of its
// result.
func run(ctx context.Context, pool *db.DB, cfg db.Config, database string, p prepared) (src *chart.Source, err error) {
	ctx, cancel := context.WithTimeout(ctx, panelTimeout(cfg))
	defer cancel()
	defer func() {
		// The driver's error need not say the timeout ended it.
		if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) && !errors.Is(err, context.DeadlineExceeded) {
			err = fmt.Errorf("%w: %w", err, context.DeadlineExceeded)
		}
	}()
	cursor, release, err := connection.ReadQuery(ctx, pool, cfg, database, p.sql, p.args...)
	if err != nil {
		return nil, err
	}
	defer release()
	rows, err := cursor.Fetch(maxRows)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		rows = [][]any{}
	}
	return &chart.Source{Cols: cursor.Columns, Rows: rows}, nil
}

// audited records a panel's run as an editor's is recorded.
func audited(h Host, cfg db.Config, database string, p prepared, src *chart.Source, took time.Duration, err error) {
	rows := int64(-1)
	if src != nil {
		rows = int64(len(src.Rows))
	}
	h.RecordTyped(cfg, audit.TypedRun{Kind: audit.KindStatement, Database: database, Sent: p.sql, Typed: p.typed, Params: p.shown, Rows: rows, Took: took, Err: err})
}

// stoppedText says what stopped a panel's run that err ended, as the
// cause its run's context was cancelled with, or its timeout; "" for a
// run that failed by itself.
func stoppedText(ctx context.Context, err error, timeout time.Duration) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "Timed out after " + widgets.ShortDuration(timeout)
	case errors.Is(err, context.Canceled) || ctx.Err() != nil:
		if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
			return "Stopped: " + cause.Error()
		}
		return "Stopped"
	}
	return ""
}

// whyNotSaveAndRun says why an edited panel cannot run yet, "" when it
// can.
func whyNotSaveAndRun(sql string, cn *connection.Conn) string {
	switch {
	case strings.TrimSpace(sql) == "":
		return "Write the panel's query first"
	case cn == nil:
		return "Choose the panel's connection first"
	}
	return ""
}

// applyParams keeps the parameters as typed, and runs the panels again.
func (t *Tab) applyParams() {
	t.values = map[string]params.Input{}
	for _, f := range t.fields {
		t.values[f.key] = params.Input{Value: f.value.Peek(), Kind: f.kind.Peek()}
	}
	t.saveValues()
	t.refreshAll(true)
}

// refreshAll runs every panel again, but those running. Asked for, it
// connects again the connections that failed, which an automatic refresh
// leaves as they are: a prompt for a password each minute is no help.
func (t *Tab) refreshAll(asked bool) {
	t.lastRun.Set(t.h.Now())
	for i := range t.d.Panels {
		if !t.panels[i].running.Peek() {
			t.runPanel(i, asked)
		}
	}
}

// runPanel runs a panel's query, connecting first when it must: when its
// connection never tried, or when asked.
func (t *Tab) runPanel(i int, asked bool) {
	if t.closed || t.panels[i].isNew {
		return // a panel added runs once its query is written
	}
	p, s := t.d.Panels[i], t.panels[i]
	cn := t.conn(p)
	if cn == nil {
		s.err.Set(fmt.Sprintf("The project has no connection %q.", p.Connection))
		return
	}
	if cn.DB() == nil {
		// Its state shows while it connects, or why it did not; it runs
		// once connected, or at the next refresh.
		if cn.Status == connection.StatusIdle || asked && cn.Status == connection.StatusFailed {
			// The panel says why it did not connect; a refresh the user
			// asked for also raises it.
			connect := t.h.ConnectInline
			if asked {
				connect = t.h.Connect
			}
			connect(cn, func() {
				if at := slices.Index(t.panels, s); at >= 0 {
					t.runPanel(at, false)
				}
			})
		}
		return
	}
	prep, err := prepare(cn, p.SQL, t.values)
	if err != nil {
		s.err.Set(err.Error())
		s.src.Set(nil)
		return
	}
	if s.cancel != nil {
		s.cancel(errQueryChanged)
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	s.cancel = cancel
	s.running.Set(true)
	s.err.Set("")
	s.runs++
	run0, pool, cfg, database := s.runs, cn.DB(), cn.Config, p.Database
	host.BackgroundResetOnPanic(t.h, func() {
		if run0 == s.runs {
			s.cancel = nil
			s.running.Set(false)
		}
	}, func() func() {
		defer cancel(nil)
		start := time.Now()
		src, err := run(ctx, pool, cfg, database, prep)
		took := time.Since(start)
		audited(t.h, cfg, database, prep, src, took, err)
		// A stopped run says what stopped it, rather than the driver's
		// cancellation, which the audit log keeps.
		var shown string
		if err != nil {
			shown = cmp.Or(stoppedText(ctx, err, panelTimeout(cfg)), err.Error())
		}
		return func() {
			if run0 != s.runs {
				return
			}
			s.cancel, s.at, s.took = nil, t.h.Now(), took
			s.running.Set(false)
			if err != nil {
				s.err.Set(widgets.Sentence(shown))
				s.src.Set(nil)
				return
			}
			if at := slices.Index(t.panels, s); at >= 0 && t.d.Panels[at].Chart != nil {
				s.chart.Use(*t.d.Panels[at].Chart, src)
			} else {
				s.chart.Refresh(src)
			}
			s.shown = s.chart.Settings(src)
			s.src.Set(src)
		}
	})
}

// connState says how a panel's connection stands while it is not open:
// connecting, or why it failed; "" when it is open.
func (t *Tab) connState(p Panel) (connecting bool, failed string) {
	cn := t.conn(p)
	if cn == nil || cn.DB() != nil {
		return false, ""
	}
	switch cn.Status {
	case connection.StatusConnecting:
		return true, ""
	case connection.StatusFailed:
		return false, "Could not connect to " + cn.Config.Name + ": " + cn.Err
	}
	return false, ""
}

// refreshLabel is how the refresh's select shows an interval.
func refreshLabel(secs int) string {
	switch {
	case secs == 0:
		return "Auto-refresh: Off"
	case secs < 3600:
		return fmt.Sprintf("Auto-refresh: %d min", secs/60)
	}
	return "Auto-refresh: 1 hour"
}
