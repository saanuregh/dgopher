package app

import (
	"cmp"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"dgopher/internal/db"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// hopMore is the second line of h as the last test left it: what the Run
// before command will do until it runs, what it waits for while it
// starts, and what it did once it passed.
func (f *connForm) hopMore(h routeHop, state hopState) string {
	if h.stage != db.StageCommand {
		return h.more
	}
	o := f.cfg.OnConnect
	switch state {
	case hopRunning:
		if o.KeepRunning && o.ReadyAt != "" {
			within := cmp.Or(o.ReadyWithin, db.DefaultReadyWithin)
			waited := 0
			if at, ok := f.testStarted[db.StageCommand]; ok {
				waited = int(time.Since(at) / time.Second)
			}
			return "waiting for " + o.ReadyAt + " · " + strconv.Itoa(min(waited, within)) + " of " + strconv.Itoa(within) + " s"
		}
		return "starting"
	case hopPassed:
		switch {
		case f.testReused:
			return "already running for the open connection"
		case !o.KeepRunning:
			return "ended, status 0"
		case o.ReadyAt != "":
			return "running · " + o.ReadyAt + " open"
		}
		return "running"
	}
	return h.more
}

// runAfterHop draws the Run after command under the route, past a dashed
// rule, as its own hop: it is not on the way in, but a test runs it once
// it has closed what it opened, and it can fail.
func runAfterHop(c *ui.Context, f *connForm, cfg *db.Config) {
	if !cfg.RunsAfter() {
		return
	}
	after := strings.TrimSpace(cfg.OnConnect.After)
	pal := widgets.PaletteOf(c)
	shown := f.testAfter
	h := routeHop{title: "Run after", detail: after, mono: true}
	if f.testAfterSkipped && f.passed() {
		h.more = "not run: the connection is still open"
	}
	ui.Column(c).Margin(2, 0, 0, 0).PaddingY(8).Gap(6).BorderWidth(1, 0, 0, 0).BorderStyle(ui.BorderDashed).BorderColor(c.Theme().Border).Children(func() {
		ui.Text(c, "After disconnecting").FontSize(widgets.TextMeta).FontWeight(700).TextColor(pal.Muted)
		var below func()
		if shown.state == hopFailed && f.testAfterErr != nil {
			below = func() { failureBlock(c, f, f.testAfterErr, failureHint(f.testAfterErr)) }
		}
		hopView(c, h, shown, "", ui.Color{}, true, hopTitleRoom, below)
	})
}

// statementFailed reads which statement on connect err is the failure
// of, as db.StatementError says it: the error the form keeps is redacted,
// and keeps only its text.
var statementFailed = regexp.MustCompile(`statement (\d+) of (\d+) failed`)

// failedStatement is the number of the statement on connect err is the
// failure of, and how many there are; 0 when it is not one's.
func failedStatement(err error) (n, of int) {
	if err == nil {
		return 0, 0
	}
	if _, stage := failureOf(err); stage != db.StageStatements {
		return 0, 0
	}
	m := statementFailed.FindStringSubmatch(err.Error())
	if m == nil {
		return 0, 0
	}
	n, _ = strconv.Atoi(m[1])
	of, _ = strconv.Atoi(m[2])
	return n, of
}

// statementRange is where the nth statement on connect starts and ends in
// text, in runes, as a text input selects them; ok is false when there
// is none.
func statementRange(e db.Engine, text string, n int) (start, end int, ok bool) {
	r, found := db.SQL(e)
	if !found {
		return 0, 0, false
	}
	stmts := sqltext.SplitWith(text, r.LexDialect(), sqltext.SplitOptions{Mode: sqltext.SemicolonOnly})
	if n < 1 || n > len(stmts) {
		return 0, 0, false
	}
	s := stmts[n-1]
	return utf8.RuneCountInString(text[:s.Start]), utf8.RuneCountInString(text[:s.End]), true
}
