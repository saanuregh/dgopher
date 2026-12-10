package query

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"dgopher/internal/cloudstorage"
	"dgopher/internal/keymap"
	"dgopher/internal/safety"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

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
// lasts, a Stop, as for a run, and what is being done. It reports
// whether Run was pressed.
func (q *Tab) runButton(c *ui.Context, label, tip string) bool {
	if q.scan.sizing && widgets.Lasted(c, q.scan.sizingSince) {
		b := widgets.TimedToolButton(c.Key("run"), widgets.IconStop, "Stop", keymap.Hint("Stop sizing the cloud files; the run does not start", keymap.CancelQuery), c.Theme().Danger, q.scan.sizingSince)
		if b.Clicked() {
			q.cancelSizing()
		}
		ui.Text(c, sizingLabel).FontSize(widgets.TextSmall).TextColor(widgets.PaletteOf(c).Muted)
		return false
	}
	if q.scan.sizing {
		tip = sizingLabel
	}
	b := widgets.LeadToolButton(c.Key("run"), widgets.IconPlay, label, tip, c.Theme().Success)
	if q.scan.sizing {
		b.Disabled(true).Busy(true)
	}
	return b.Clicked()
}

// checkScanSize sizes, before a run, the cloud files its statements
// name, then runs then: at once when the total is within the limit or
// unknown, after asking when over it. It returns false, sizing nothing,
// when the run goes on as it is: a connection without cloud access, or
// no cloud URL, as most statements, adds no round trip.
func (q *Tab) checkScanSize(stmts []safety.Statement, then func()) bool {
	if q.scan.pass {
		q.scan.pass = false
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
	q.scan.sizingRun++
	q.scan.sizing, q.scan.sizingSince, q.scan.stopSizing = true, time.Now(), stop
	id := q.scan.sizingRun
	cn := q.Conn
	var cl *cell
	if q.nb != nil {
		cl = q.nb.running
	}
	go func() {
		defer host.RecoverBackground(q.a.Post, q.a.ShowReport, func() { q.endSizing(id) })
		sizes := cs.Estimate(ctx, urls)
		q.a.Post(func() {
			if !q.endSizing(id) {
				return // stopped
			}
			if q.closed || q.Conn != cn {
				return
			}
			if q.scan.sizes == nil {
				q.scan.sizes = map[string]ScanSize{}
			}
			var total int64
			for i, u := range urls {
				q.scan.sizes[u] = sizes[i]
				total += sizes[i].Bytes
			}
			run := func() {
				// The cell that asked runs, whichever is bound now.
				if !q.resumeCell(cl) {
					return
				}
				q.scan.pass = true
				then()
			}
			if q.scan.asked || total <= cs.Limit {
				run()
				return
			}
			q.askScanSize(cs, stmts, urls, sizes, total, func() {
				q.scan.asked = true
				run()
			})
		})
	}()
	return true
}

// endSizing ends sizing id, reporting false when it was stopped, or
// another began since.
func (q *Tab) endSizing(id int) bool {
	if id != q.scan.sizingRun || !q.scan.sizing {
		return false
	}
	q.scan.stopSizing()
	q.scan.sizing, q.scan.stopSizing = false, nil
	return true
}

// cancelSizing stops the sizing going on: its run does not start, and in
// a notebook the cells after it do not run.
func (q *Tab) cancelSizing() {
	if !q.endSizing(q.scan.sizingRun) {
		return
	}
	if nb := q.nb; nb != nil {
		nb.queue, nb.running = nil, nil
	}
	q.chartSkipped()
}

// askScanSize asks before a run reads total bytes of cloud files.
func (q *Tab) askScanSize(cs *CloudScan, stmts []safety.Statement, urls []string, sizes []ScanSize, total int64, run func()) {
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
	r := q.a.AskConfirm(q.Conn, safety.Verdict{Reasons: lines}, title, "Run", statementsPreview(stmts), run)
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

// cloudNote draws, in a result's footer, what its statement read from
// the cloud: the scheme, the files counted and the signer, and whether
// the size went unchecked; nil for a statement that names no cloud URL.
func (q *Tab) cloudNote(sql string) func(c *ui.Context) {
	cs := q.a.CloudScan(q.Conn)
	if cs == nil {
		return nil
	}
	urls := cloudstorage.URLsIn(q.Conn.Config.Engine, sql)
	if len(urls) == 0 {
		return nil
	}
	parts := []string{cloudstorage.Scheme(urls[0])}
	var files int64
	var why []string
	counted := true
	for _, u := range urls {
		s, ok := q.scan.sizes[u]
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
	return func(c *ui.Context) {
		pal := widgets.PaletteOf(c)
		muted := func(s string) ui.Element {
			return ui.Text(c, s).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine()
		}
		// A rule parts it from the grid's buttons, which follow.
		ui.Row(c).Gap(4).Shrink(1).MinWidth(0).PaddingEnd(8).BorderWidth(0, 1, 0, 0).BorderColor(c.Theme().Border).Children(func() {
			if tip == "" {
				muted(text).Shrink(1)
				return
			}
			muted(text + " · size not checked").Shrink(1).Tooltip(tip)
		})
	}
}
