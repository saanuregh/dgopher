package dataview

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/export"
	"dgopher/internal/project"
	"dgopher/internal/safety"
	"dgopher/internal/settings"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
)

// exportPage is how many rows an export reads at a time.
const exportPage = 5000

// rerunReason says why an export cannot run its statement again for
// every row: only a read safety.CheckRead lets run unasked.
func rerunReason(src ExportSource) string {
	if strings.TrimSpace(src.SQL) == "" {
		return "There is no statement to run again."
	}
	err := safety.CheckRead(&src.Conn.Config, src.SQL)
	if err == nil {
		return ""
	}
	var r *safety.ReadRefusal
	if !errors.As(err, &r) {
		return err.Error()
	}
	switch r.Kind {
	case safety.NotOneStatement:
		return "It holds more than one statement: it is not run again for an export."
	case safety.NotARead:
		return r.Analysis.Verb + " changes the database: it is not run again for an export."
	case safety.PolicyBlocks:
		return r.Verdict.Blocked
	default:
		return "It needs your confirmation first: it is not run again for an export."
	}
}

// expandPattern names an export's file from its pattern.
func expandPattern(pattern, table, connection string, now time.Time) string {
	clean := func(s string) string {
		return strings.Map(func(r rune) rune {
			if strings.ContainsRune(project.ForbiddenInFileNames, r) || r < ' ' {
				return '_'
			}
			return r
		}, s)
	}
	name := strings.NewReplacer("${table}", table, "${connection}", connection,
		"${timestamp}", now.Format("20060102-150405"), "${date}", now.Format("2006-01-02")).Replace(pattern)
	return clean(name)
}

// runExport writes the rows, off the main thread, and audits it: of the
// source, or of each table chosen, one file each.
func runExport(a Host, x *exportState) {
	srcs := x.chosen()
	f, toClip := export.Format(x.format.Peek()), x.clipboard.Peek()
	if why := x.fileNameProblem(srcs); why != "" {
		x.err.Set(why)
		return
	}
	paths, ok := x.exportPaths(srcs, toClip)
	if !ok {
		return
	}
	x.savePrefs(a)
	cfg, all := x.src.Conn.Config, x.all.Peek()
	var sess *db.Session
	release := func() {}
	if all && x.src.OnSession != nil {
		s, done, why := x.src.OnSession()
		if why != "" {
			x.err.Set("Not exported: " + why)
			return
		}
		if s != nil {
			sess, release = s, done
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	x.cancel = cancel
	x.err.Set("")
	x.running.Set(true)
	x.dismiss.Used()
	x.written.Store(0)
	x.current.Store(0)
	started := time.Now()
	limit := 0
	if all && x.limited.Peek() {
		limit = int(x.limit.Peek())
	}
	pool, opt := x.src.Conn.DB(), x.options()
	var read [][]any
	if !all {
		read = x.src.RowsRead()
	}
	name := x.src.Name
	if len(srcs) > 1 {
		name = fmt.Sprintf("%d tables", len(srcs))
	}
	stop := ": stopping it removes the file it is writing."
	if toClip {
		stop = ": stopping it copies nothing."
	}
	job := "Exporting " + name + " of " + cfg.Name + stop
	stopped := func() {
		x.running.Set(false)
		x.err.Set("The export stopped on an internal error.")
	}
	host.RunJob(a, x.src.Conn, job, cancel, stopped, func() func() {
		defer cancel()
		defer release()
		var clip strings.Builder
		var stopped []string // the sources the limit stopped, with rows left
		var err error
		for i, src := range srcs {
			x.current.Store(int64(i))
			o := opt
			if x.tables != nil {
				o.Schema, o.Table = src.Schema, src.Name
			}
			var n int64
			var limited bool
			n, limited, err = exportOne(ctx, pool, sess, src, all, read, f, o, paths[i], &clip, limit, &x.written)
			ev := exportEvent(src, f, paths[i], toClip, all, sess != nil, n)
			if limited {
				stopped = append(stopped, src.Name)
				ev.Detail += ", stopped at its limit of " + strconv.Itoa(limit) + " rows"
			}
			if err != nil {
				ev.Err = err
				if len(srcs) > 1 {
					err = fmt.Errorf("%s: %w", src.Name, err)
				}
			}
			a.Record(&cfg, ev)
			if err != nil {
				break
			}
		}
		n := x.written.Load()
		return func() {
			x.running.Set(false)
			if err != nil {
				x.err.Set("The export stopped: " + err.Error())
				a.Notify(host.Notice{Started: started, Title: "Export failed", Body: name + " · " + host.NoticeError(err.Error())})
				return
			}
			x.finished(a, exportResult{started: started, name: name, rows: n, tables: len(srcs), stopped: stopped, limit: limit,
				format: f, clip: clip.String(), toClip: toClip, last: paths[len(paths)-1]})
		}
	})
}

// exportPaths are the files the sources are written to, none for the
// clipboard. It is not ok, with x.err saying why, when a folder is missing
// or a file exists.
func (x *exportState) exportPaths(srcs []ExportSource, toClip bool) ([]string, bool) {
	paths := make([]string, len(srcs))
	for i, src := range srcs {
		if toClip {
			continue
		}
		paths[i] = x.pathOf(src.Name)
		// Parquet and DuckDB files open only once every row is read.
		if dir := filepath.Dir(paths[i]); !folderExists(dir) {
			x.err.Set(dir + " does not exist: choose a folder that does")
			return nil, false
		}
		if _, err := os.Stat(paths[i]); err == nil {
			x.err.Set(paths[i] + " exists already: change the file name")
			return nil, false
		}
	}
	return paths, true
}

// savePrefs keeps the dialog's choices for the next export.
func (x *exportState) savePrefs(a Host) {
	limited := x.limited.Peek()
	prefs := settings.ExportPrefs{
		Format: x.format.Peek(), Folder: x.folder.Peek(), Pattern: x.pattern.Peek(),
		OpenFolder: x.openFolder.Peek(), Unlimited: !limited, FormulaGuard: x.guard.Peek(),
	}
	if limited {
		prefs.RowLimit = int(x.limit.Peek())
	}
	a.Settings().Export = prefs
	a.SaveSettings()
}

// exportEvent is the audit event of the export of a source of n rows.
func exportEvent(src ExportSource, f export.Format, path string, toClip, all, onSession bool, n int64) audit.Event {
	ev := audit.Event{Kind: audit.KindExport, Statement: src.SQL, Rows: n, Detail: f.Label() + " to " + path}
	if toClip {
		ev.Detail = f.Label() + " to the clipboard"
	}
	switch {
	case !all:
		ev.Detail += ", the rows read"
	case onSession:
		ev.Detail += ", run again on the editor's session"
	}
	return ev
}

// exportResult is what an export that did not fail wrote.
type exportResult struct {
	started time.Time
	name    string
	rows    int64
	tables  int
	stopped []string // the sources the limit stopped, with rows left
	limit   int
	format  export.Format
	clip    string
	toClip  bool
	last    string // the last file written
}

// finished closes the dialog and says what the export wrote.
func (x *exportState) finished(a Host, r exportResult) {
	n, limit, stopped, name, f, srcs := r.rows, r.limit, r.stopped, r.name, r.format, r.tables
	note := ""
	switch {
	case len(stopped) == 1 && srcs == 1:
		note = fmt.Sprintf(": the limit of %d rows stopped it, with rows left", limit)
	case len(stopped) > 0:
		note = fmt.Sprintf(": the limit of %d rows stopped %s, with rows left", limit, strings.Join(stopped, ", "))
	}
	a.Notify(host.Notice{Started: r.started, Title: "Export finished", Body: fmt.Sprintf("%s of %s%s", widgets.Count(n, "row"), name, note)})
	x.dismiss.AllowClose()
	x.open.Set(false)
	if r.toClip {
		a.WriteClipboard(r.clip)
		a.Toast(fmt.Sprintf("Copied %s as %s%s", widgets.Count(n, "row"), f.Label(), note), "", nil)
		return
	}
	what := "Exported " + widgets.Count(n, "row") + note
	if srcs > 1 {
		what = fmt.Sprintf("Exported %s of %d tables%s", widgets.Count(n, "row"), srcs, note)
	}
	a.Toast(what, "Show in Folder", func() { mygo.Shell.ShowItemInFolder(r.last) })
	if x.openFolder.Peek() {
		mygo.Shell.ShowItemInFolder(r.last)
	}
}

// exportOne writes the rows of a source to a file at path, or to clip
// when path is "", counting them in written as it goes. It stops after
// limit rows when limit is set, and says whether rows were left. A file
// it fails to finish is removed.
func exportOne(ctx context.Context, pool *db.DB, sess *db.Session, src ExportSource, all bool, read [][]any, f export.Format, opt export.Options,
	path string, clip *strings.Builder, limit int, written *atomic.Int64) (n int64, limited bool, err error) {
	cols, next, done, cut, err := exportRows(ctx, pool, sess, src, all, read)
	if err != nil {
		return 0, false, err
	}
	defer done()
	ecols := make([]export.Column, len(cols))
	names := make([]string, len(cols))
	for i, c := range cols {
		ecols[i], names[i] = export.Column{Name: c.Name, DatabaseType: c.Type}, c.Name
	}
	var w export.RowWriter
	if path == "" {
		w, err = export.NewWriter(clip, f, names, opt)
	} else {
		w, err = export.NewFileWriter(path, f, ecols, opt)
	}
	if err != nil {
		return 0, false, err
	}
	fail := func(err error) (int64, bool, error) {
		w.Close()
		if path != "" {
			os.Remove(path)
		}
		return n, false, err
	}
	for {
		page := exportPage
		if limit > 0 {
			// One row past the limit says whether rows remain.
			page = min(page, limit-int(n)+1)
		}
		rows, err := next(page)
		if limit > 0 && int(n)+len(rows) > limit {
			rows, limited = rows[:limit-int(n)], true
		}
		if err == nil {
			for _, r := range rows {
				if err = w.Write(r); err != nil {
					break
				}
			}
		}
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			return fail(err)
		}
		n += int64(len(rows))
		written.Add(int64(len(rows)))
		if limited {
			return n, true, w.Close()
		}
		if len(rows) == 0 && cut() {
			return fail(fmt.Errorf("this database keeps one connection, whose rows are read ahead up to %d: run the query with LIMIT and OFFSET in parts, or, on DuckDB, COPY (…) TO 'file'", db.MaxRows))
		}
		if len(rows) == 0 {
			return n, false, w.Close()
		}
	}
}

// exportRows gives an export its rows, at most n at a time, from the
// statement run again, on a lent session or one of its own, or from the
// rows read; an empty page ends them.
func exportRows(ctx context.Context, pool *db.DB, lent *db.Session, src ExportSource, all bool, read [][]any) ([]db.ColumnInfo, func(n int) ([][]any, error), func(), func() bool, error) {
	if !all {
		sent := false
		return src.Cols, func(int) ([][]any, error) {
			if sent {
				return nil, nil
			}
			sent = true
			return read, nil
		}, func() {}, func() bool { return false }, nil
	}
	sess := lent
	if sess == nil {
		var err error
		if sess, err = connection.OpenSession(ctx, pool, src.Database); err != nil {
			return nil, nil, nil, nil, err
		}
	} else {
		// A lent session's statement is never cancelled: that would abort
		// its transaction, or on MySQL end its connection. Closing the
		// rows stops it, once they are read to their end.
		ctx = context.Background()
	}
	c, err := sess.Query(ctx, src.SQL, src.Args...)
	if err != nil {
		if lent == nil {
			sess.Close()
		}
		return nil, nil, nil, nil, err
	}
	return c.Columns, c.Fetch, func() {
		c.Close()
		if lent == nil {
			sess.Close()
		}
	}, c.Truncated, nil
}

func folderExists(dir string) bool {
	info, err := os.Stat(dir)
	return err == nil && info.IsDir()
}
