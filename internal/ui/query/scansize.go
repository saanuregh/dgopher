package query

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"dgopher/internal/cloudstorage"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/safety"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// CloudScan is how a connection that reads cloud files sizes and signs
// them, as the host gives it.
type CloudScan struct {
	// Estimate sizes the files each URL matches, one answer per URL, off
	// the main thread; it gives up after its own timeout.
	Estimate func(ctx context.Context, urls []string) []ScanSize
	// Signer names what signs a read of url: short, for the footer, and
	// as "Signed by …" says it, "" when nothing signs.
	Signer func(url string) (short, signedBy string)
	// Limit is the total size of the files over which a run asks first.
	Limit int64
}

// ScanSize is what a URL matches: its files and their bytes, or Why
// they were not sized.
type ScanSize struct {
	Files, Bytes int64
	Why          string
}

// scanCheck is what a tab knows of its statements' cloud files.
type scanCheck struct {
	q *Tab
	// asked is set once the tab's question was answered Run: it asks no
	// more.
	asked bool
	// sizing is set while the files are sized before a run.
	sizing bool
	// sizingSince is when the sizing began; stopSizing cancels it, and
	// sizingRun tells a sizing stopped from one begun after it.
	sizingSince time.Time
	stopSizing  context.CancelFunc
	sizingRun   int
	// pass lets the next run through, as the check already ran for it.
	pass bool
	// sizes are the latest sizes, by URL.
	sizes map[string]ScanSize
}

// sizingRefusal is why a run is refused while another's cloud files are
// sized.
const sizingRefusal = "Not run: the size of the cloud files of a run is being read."

// refuseWhileSizing says so and reports true while the cloud files of a
// run are sized, before it starts: the tab is not Running yet, but that
// run will start.
func (q *Tab) refuseWhileSizing() bool {
	if q.scan.sizing {
		q.refuse(sizingRefusal)
	}
	return q.scan.sizing
}

// sizingLabel is what the tab shows doing while a run's cloud files are
// sized.
const sizingLabel = "Sizing cloud files…"

// runButton is the toolbar's Run, labelled label: busy, and not to be
// pressed, while the cloud files of a run are sized; once the sizing
// lasts, a Stop, as for a run, and what is being done.
func (q *Tab) runButton(label string, tip func() string, onRun func()) {
	lasted := widgets.Lasted(func() time.Time {
		q.trackRun()
		if q.scan.sizing {
			return q.scan.sizingSince
		}
		return time.Time{}
	})
	ui.Show(func() bool {
		q.trackRun()
		return q.scan.sizing && lasted.Get()
	}, func() {
		widgets.TimedToolButton(widgets.IconStop, "Stop", "", style.Palette.Danger, q.scan.sizingSince).Key("run").
			Tooltip(func() string {
				keymap.Version()
				return keymap.Hint("Stop sizing the cloud files; the run does not start", keymap.CancelQuery)
			}).OnClick(q.scan.cancel)
		ui.Text(sizingLabel).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
	}, func() {
		sizing := func() bool {
			q.trackRun()
			return q.scan.sizing
		}
		widgets.LeadToolButton(widgets.IconPlay, label, "", style.Palette.Success).Key("run").
			Tooltip(func() string {
				if sizing() {
					return sizingLabel
				}
				return tip()
			}).
			Disabled(sizing).Busy(sizing).
			OnClick(onRun)
	})
}

// check sizes, before a run, the cloud files its statements name, then
// runs then: at once when the total is within the limit or unknown,
// after asking when over it. It returns false, sizing nothing, when the
// run goes on as it is: a connection without cloud access, or no cloud
// URL, as most statements, adds no round trip.
func (sc *scanCheck) check(stmts []safety.Statement, then func()) bool {
	q := sc.q
	if sc.pass {
		sc.pass = false
		return false
	}
	cs := q.a.CloudScan(q.Conn)
	if cs == nil {
		return false
	}
	var urls []string
	for _, s := range stmts {
		for _, u := range cloudstorage.URLsIn(q.Conn.Config.Engine, s.SQL) {
			if !slices.Contains(urls, u) {
				urls = append(urls, u)
			}
		}
	}
	if len(urls) == 0 {
		return false
	}
	if q.refuseWhileSizing() {
		return true
	}
	ctx, stop := context.WithCancel(context.Background())
	sc.sizingRun++
	sc.sizing, sc.sizingSince, sc.stopSizing = true, q.a.Now(), stop
	q.bumpRun()
	id := sc.sizingRun
	cn := q.Conn
	var cl *cell
	if q.nb != nil {
		cl = q.nb.running
	}
	go func() {
		defer host.RecoverBackground(q.a.Post, q.a.ShowReport, func() { sc.end(id) })
		sizes := cs.Estimate(ctx, urls)
		q.a.Post(func() {
			if !sc.end(id) {
				return // stopped
			}
			if q.closed || q.Conn != cn {
				return
			}
			if sc.sizes == nil {
				sc.sizes = map[string]ScanSize{}
			}
			var total int64
			for i, u := range urls {
				sc.sizes[u] = sizes[i]
				total += sizes[i].Bytes
			}
			run := func() {
				// The cell that asked runs, whichever is bound now.
				if !q.resumeCell(cl) {
					return
				}
				sc.pass = true
				then()
			}
			if sc.asked || total <= cs.Limit {
				run()
				return
			}
			askScanSize(q.a, q.Conn, cs, stmts, urls, sizes, total, q.ifOpen(func() {
				sc.asked = true
				run()
			}))
		})
	}()
	return true
}

// end ends sizing id, reporting false when it was stopped, or another
// began since.
func (sc *scanCheck) end(id int) bool {
	if id != sc.sizingRun || !sc.sizing {
		return false
	}
	sc.stopSizing()
	sc.sizing, sc.stopSizing = false, nil
	sc.q.bumpRun()
	return true
}

// cancel stops the sizing going on: its run does not start, and in a
// notebook the cells after it do not run.
func (sc *scanCheck) cancel() {
	if !sc.end(sc.sizingRun) {
		return
	}
	if nb := sc.q.nb; nb != nil {
		nb.queue, nb.running = nil, nil
	}
	sc.q.chartSkipped()
}

// askScanSize asks before a run reads total bytes of cloud files.
func askScanSize(a Host, cn *connection.Conn, cs *CloudScan, stmts []safety.Statement, urls []string, sizes []ScanSize, total int64, run func()) {
	var lines []string
	for i, u := range urls {
		if sizes[i].Why == "" {
			lines = append(lines, fmt.Sprintf("%s matches %s, %s in total.", u, widgets.GroupedCount(sizes[i].Files, "file"), widgets.HumanBytes(sizes[i].Bytes)))
		}
	}
	if len(lines) > 3 {
		lines = append(lines[:2], fmt.Sprintf("And %d more URLs.", len(lines)-2))
	}
	note := "Parquet often reads only the columns it needs, so less may be read. Your provider may charge for data moved."
	if by := signedBy(cs, urls); by != "" {
		note += " Signed by " + by + "."
	}
	title := "Run on " + widgets.HumanBytes(total) + " of cloud files?"
	r := a.AskConfirm(cn, safety.Verdict{Reasons: lines}, title, "Run", statementsPreview(stmts), run)
	r.Notes, r.Harmless, r.NoBand = []string{note}, true, true
}

// signedBy names what signs the URLs' reads, each once.
func signedBy(cs *CloudScan, urls []string) string {
	var names []string
	for _, u := range urls {
		if _, by := cs.Signer(u); by != "" && !slices.Contains(names, by) {
			names = append(names, by)
		}
	}
	return strings.Join(names, ", ")
}

// statementsPreview is the statements as a question shows them, with the
// values bound to their parameters.
func statementsPreview(stmts []safety.Statement) string {
	sqls := make([]string, len(stmts))
	for i, s := range stmts {
		sqls[i] = s.SQL
	}
	preview := strings.Join(sqls, ";\n\n") + ";"
	for _, s := range stmts {
		if s.Shown != "" {
			preview += "\n-- " + s.Shown
		}
	}
	return preview
}

// note draws, in a result's footer, what its statement read from the
// cloud: the scheme, the files counted and the signer, and whether the
// size went unchecked; nil for a statement that names no cloud URL.
func (sc *scanCheck) note(cs *CloudScan, engine db.Engine, sql string) func() {
	if cs == nil {
		return nil
	}
	urls := cloudstorage.URLsIn(engine, sql)
	if len(urls) == 0 {
		return nil
	}
	parts := []string{cloudstorage.Scheme(urls[0])}
	var files int64
	var why []string
	counted := true
	for _, u := range urls {
		s, ok := sc.sizes[u]
		switch {
		case !ok:
			counted = false
			why = append(why, u+": not sized before the run")
		case s.Why != "":
			counted = false
			why = append(why, u+": "+s.Why)
		default:
			files += s.Files
		}
	}
	if counted {
		parts = append(parts, widgets.GroupedCount(files, "file"))
	}
	var signers []string
	for _, u := range urls {
		if short, _ := cs.Signer(u); short != "" && !slices.Contains(signers, short) {
			signers = append(signers, short)
		}
	}
	if len(signers) > 0 {
		parts = append(parts, strings.Join(signers, ", "))
	}
	text := strings.Join(parts, " · ")
	tip := strings.Join(why, "\n")
	return func() {
		muted := func(s string) ui.Element {
			return ui.Text(s).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true))
		}
		// A rule parts it from the grid's buttons, which follow.
		ui.Row().Style(style.Gap(4), style.Shrink(1), style.MinWidth(0), style.PaddingEnd(8), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 1, 0, 0)).Children(func() {
			if tip == "" {
				muted(text).Style(style.Shrink(1))
				return
			}
			muted(text + " · size not checked").Style(style.Shrink(1)).Tooltip(tip)
		})
	}
}
