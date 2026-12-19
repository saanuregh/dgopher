package query

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/safety"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Unsaved reports text of the editor its file does not hold yet: typed
// in the last second, or not written for a conflict.
func (q *Tab) Unsaved() bool { return q.Path != "" && q.FileText() != q.Saved }

func (q *Tab) CloseReason() string {
	q.trackRun()
	switch {
	case q.Mark() != "":
		return q.Mark()
	case q.Running:
		return "A statement is still running. Closing the editor cancels it."
	case q.exports > 0:
		return "An export is reading on this editor's session. Closing the editor stops it."
	case q.chat.Chat != nil:
		return q.chat.CloseReason()
	}
	return ""
}

// TabNote is why the editor keeps no file, "" once it has one.
func (q *Tab) TabNote() string {
	q.trackFile()
	if q.Path != "" {
		return ""
	}
	return q.NoFileWhy
}

// Mark is what closing the editor loses that stays: its text, changes, a
// transaction.
func (q *Tab) Mark() string {
	q.trackFile()
	q.trackResults()
	q.trackRun()
	q.TxVersion()
	if q.Path != "" && q.DiskConflict != "" {
		q.script.State.Version()
		if q.FileText() != q.Saved {
			return q.Name + " " + q.DiskConflict + ". Closing the editor leaves the file as it is on disk, losing the editor's text."
		}
	}
	if q.Path == "" && q.Created != "" {
		q.script.State.Version()
		if q.FileText() != q.Created {
			return q.Name + "'s text is in no file. Closing the editor loses it: save it first to keep it."
		}
	}
	switch {
	case q.pendingCount() > 0:
		return fmt.Sprintf("%s to %s in the results not applied. Closing discards them.", widgets.Count(q.pendingCount(), "change"), q.pendingTable())
	case q.Tx != db.TxNone:
		return "A transaction is open on this editor's session. Closing the editor rolls it back, losing its changes."
	case q.uncommitted > 0:
		return fmt.Sprintf("%d changed rows wait to be committed. Closing the editor rolls them back.", q.uncommitted)
	}
	return ""
}

// Close ends the tab's work: its fields are read here, on the main
// thread, and what may block runs on another goroutine.
func (q *Tab) Close() {
	if q.closed {
		return
	}
	q.closed = true
	q.ac.stopPathListing()
	if q.chat.Chat != nil {
		q.chat.Close()
	}
	q.stopWatch()
	q.Flush(false)
	q.keepParamEdits()
	if q.Created != "" && q.DiskConflict == "" && q.Saved == q.Created && q.FileText() == q.Created {
		// Only what the app wrote goes: someone may have written there since.
		if disk, err := os.ReadFile(q.Path); err == nil && string(disk) == q.Created && q.a.RemoveQueryFile(q.Path) == nil {
			q.a.ScanQueries(q.Conn.Project, true)
		}
	}
	if q.Tx != db.TxNone {
		q.a.Record(&q.Conn.Config, audit.Event{Kind: audit.KindStatement, Database: q.Database, Statement: "ROLLBACK", Detail: "the tab closed with its transaction open"})
	}
	closers := releaseResults(q.allResults())
	cancel, sess, name := q.cancel, q.CloseSession(), q.Name
	done := make(chan struct{})
	q.closeDone = done
	go func() {
		defer close(done)
		defer host.RecoverBackground(q.a.Post, q.a.ShowReport, nil)
		for _, close := range closers {
			close()
		}
		connection.CloseThenCancel(nil, cancel)
		if sess != nil {
			host.CloseSession(q.a, name, sess)
		}
	}()
}

// CloseDone is closed once Close's background session and cursor cleanup
// finishes; nil before Close is called.
func (q *Tab) CloseDone() <-chan struct{} { return q.closeDone }

// pendingCount counts the changes of the results not applied yet.
func (q *Tab) pendingCount() int {
	n := 0
	for _, r := range q.allResults() {
		if r.view != nil {
			n += r.view.PendingCount()
		}
	}
	return n
}

// pendingTable names the table of the first result with changes pending.
func (q *Tab) pendingTable() string {
	all := q.allResults()
	if i := slices.IndexFunc(all, hasPending); i >= 0 {
		return all[i].view.TableName()
	}
	return ""
}

// ifOpen returns a callback that runs fn only while the tab is open.
func (q *Tab) ifOpen(fn func()) func() {
	return func() {
		if !q.closed {
			fn()
		}
	}
}

// postOpen posts fn to the main thread, dropping it if the tab closes first.
func (q *Tab) postOpen(fn func()) { q.a.Post(q.ifOpen(fn)) }

// requestCloseResult settles pending edits on r and closes it while the tab stays open.
func (q *Tab) requestCloseResult(r *result) {
	q.postOpen(func() { q.settlePending([]*result{r}, func() { q.closeResult(r) }) })
}

// hasPending says a result has changes not applied yet.
func hasPending(r *result) bool { return r.view != nil && r.view.PendingCount() > 0 }

// settlePending asks, result by result, what becomes of the changes
// pending in results, then runs then: after they are applied or
// discarded, never when the user cancels.
func (q *Tab) settlePending(results []*result, then func()) {
	if q.closed {
		return
	}
	if i := slices.IndexFunc(results, hasPending); i >= 0 {
		rest := results[i+1:]
		results[i].view.CheckPending(func() { q.settlePending(rest, then) }, nil)
		return
	}
	then()
}

// save applies the changes pending in results, reviewed one result after
// the other, then saves the file, as DBeaver's ⌘S does in an editor.
func (q *Tab) save() {
	if q.closed {
		return
	}
	all := q.allResults()
	if i := slices.IndexFunc(all, hasPending); i >= 0 {
		all[i].view.Review(q.save)
		return
	}
	q.a.SaveSQLFile(q, false)
}

// Moved follows the editor's file, renamed or moved to path, which it
// saves to from then on. Filed away, it is kept even holding only what
// the app first wrote (Created).
func (q *Tab) Moved(path string) {
	q.Path, q.Name, q.Created = path, filepath.Base(path), ""
	q.bumpFile()
}

// SavedTo records that the editor's text was written to path, clearing any
// conflict and notifying reactive views and file watchers.
func (q *Tab) SavedTo(path, text string) {
	q.Path, q.Saved, q.Name = path, text, filepath.Base(path)
	q.Created, q.DiskConflict = "", ""
	q.setDiskReadable(true)
}

// NotifyFileChange notifies reactive readers after an external update to the
// tab's file metadata (Path, Saved, DiskConflict, NoFileWhy, or Name).
func (q *Tab) NotifyFileChange() { q.bumpFile() }

// Flush writes the editor's text to its file. Unless force is set, it
// first checks that the file is still as the editor last read or wrote
// it: a file changed by someone else, as by a git pull, is not
// overwritten, and the editor shows why.
func (q *Tab) Flush(force bool) {
	text := q.FileText()
	if q.Path == "" || text == q.Saved || q.DiskConflict != "" && !force {
		return
	}
	if !force {
		disk, err := os.ReadFile(q.Path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			q.setDiskConflict("was deleted on disk", false)
			return
		case err != nil:
			q.setDiskConflict("could not be read: "+err.Error(), false)
			return
		case string(disk) != q.Saved:
			q.setDiskConflict("changed on disk", true)
			return
		}
	}
	if err := os.WriteFile(q.Path, []byte(text), 0o644); err != nil {
		q.setDiskConflict("could not be saved: "+err.Error(), !errors.Is(err, fs.ErrNotExist))
		return
	}
	q.Saved, q.DiskConflict = text, ""
	q.setDiskReadable(true)
}

// setDiskReadable caches Path's readability for the current DiskConflict and
// invalidates any earlier background stat.
func (q *Tab) setDiskReadable(readable bool) {
	q.diskReadable = readable
	q.diskCheckPath = q.Path
	q.diskCheckConflict = q.DiskConflict
	q.diskCheckAt = q.a.Now()
	q.diskChecking = false
	q.diskCheckGen++
	q.bumpFile()
}

// setDiskConflict records a file conflict and whether Path is currently
// readable.
func (q *Tab) setDiskConflict(reason string, readable bool) {
	q.DiskConflict = reason
	q.setDiskReadable(readable)
}

// readConflictFile and conflictFileReadable read or check readability of a
// conflicted file; replaced in tests to verify conflictBar does not hit the
// disk on every frame.
var (
	readConflictFile     = os.ReadFile
	conflictFileReadable = fileReadable
)

func fileReadable(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	info, err := f.Stat()
	_ = f.Close()
	return err == nil && !info.IsDir()
}

// refreshDiskReadable keeps diskReadable up to date off the main thread, at
// most once a second or when Path or DiskConflict changes.
func (q *Tab) refreshDiskReadable() {
	if q.Path == "" {
		q.diskReadable = false
		return
	}
	now := q.a.Now()
	if q.diskCheckPath != q.Path || q.diskCheckConflict != q.DiskConflict {
		q.diskReadable = q.DiskConflict != "was deleted on disk"
		q.diskCheckPath = q.Path
		q.diskCheckConflict = q.DiskConflict
		q.diskCheckAt = time.Time{}
		q.diskChecking = false
		q.diskCheckGen++
	}
	if q.diskChecking || (!q.diskCheckAt.IsZero() && now.Sub(q.diskCheckAt) < time.Second) {
		return
	}
	q.diskChecking = true
	q.diskCheckAt = now
	q.diskCheckGen++
	gen, path, conflict, checkReadable := q.diskCheckGen, q.Path, q.DiskConflict, conflictFileReadable
	host.BackgroundResetOnPanic(q.a, func() {
		if gen == q.diskCheckGen {
			q.diskChecking = false
		}
	}, func() func() {
		readable := checkReadable(path)
		return func() {
			if gen != q.diskCheckGen {
				return
			}
			q.diskChecking = false
			if q.closed || q.Path != path || q.DiskConflict != conflict {
				return
			}
			if q.diskReadable != readable {
				q.diskReadable = readable
				q.bumpFile()
			}
		}
	})
}

// reloadFromDisk reads the editor's file once after the user chooses Reload.
func (q *Tab) reloadFromDisk() {
	disk, err := readConflictFile(q.Path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		q.setDiskConflict("was deleted on disk", false)
	case err != nil:
		q.setDiskConflict("could not be read: "+err.Error(), false)
	default:
		q.setFileText(string(disk))
		q.Saved, q.Typed, q.DiskConflict = string(disk), string(disk), ""
		q.setDiskReadable(true)
	}
}

// conflictBar says why the file is not saved, and offers the ways out.
func (q *Tab) conflictBar() {
	c := ui.Current()
	var stopPoll func()
	stop := func() {
		if stopPoll != nil {
			stopPoll()
			stopPoll = nil
		}
	}
	var poll func()
	poll = func() {
		stopPoll = nil
		if q.closed || q.DiskConflict == "" {
			return
		}
		q.refreshDiskReadable()
		stopPoll = c.After(time.Second, poll)
	}
	ui.Watch(q.fileVer.Get, func(_, _ uint64) {
		if q.DiskConflict != "" {
			q.refreshDiskReadable()
			if stopPoll == nil {
				stopPoll = c.After(time.Second, poll)
			}
		} else {
			stop()
		}
	})
	ui.OnCleanup(stop)

	widgets.AppearBar(widgets.NoticeBar(s.Palette.Warning, func() {
		ui.Text(func() string {
			q.trackFile()
			return filepath.Base(q.Path) + " " + q.DiskConflict + ": the editor's text is not saved."
		}).Style(s.Grow(1), s.Shrink(1), s.SingleLine(true)).Tooltip(func() string {
			q.trackFile()
			return q.Path
		})
		ui.Show(func() bool {
			q.trackFile()
			return q.diskReadable
		}, func() {
			ui.Button("Reload").Tooltip("Replace the editor's text with the file's").OnClick(func() {
				q.reloadFromDisk()
			})
		})
		ui.Button("Keep Mine").Tooltip("Write the editor's text over the file").OnClick(func() {
			q.keepMine()
		})
	}).Key("conflict-bar"))
}

// keepMine writes the editor's text over its file: at once inside the
// project, and once confirmed, with the full path and a symlink's
// target, outside it, since a cloned workspace may have named that file.
func (q *Tab) keepMine() {
	if q.Conn.Project != nil && project.Contains(q.Conn.Project.Dir, q.Path) {
		q.Flush(true)
		return
	}
	v := safety.Verdict{Confirm: true, Reasons: []string{"The file is outside the project folder."}}
	if target, err := os.Readlink(q.Path); err == nil {
		v.Reasons = []string{"The file is a symlink to " + target + ", which is missing or outside the project folder: the text is written there."}
	}
	q.a.AskConfirm(q.Conn, v, "Write over "+filepath.Base(q.Path)+"?", "Write", q.Path, q.ifOpen(func() { q.Flush(true) }))
}

// headerBar says that the file names another connection than the
// editor's, so it runs nothing, and offers the way out.
func (q *Tab) headerBar(id string, exists bool) {
	col := s.Palette.Warning
	msg := fmt.Sprintf("This file names the connection %s, not this editor's %s: it runs nothing here.", id, q.Conn.Config.Name)
	if !exists {
		col = s.Palette.Danger
		msg = fmt.Sprintf("This file names the connection %s, which is not a SQL connection of %s: fix its first lines to run it.", id, q.Conn.Project.Name)
	}
	widgets.AppearBar(widgets.NoticeBar(col, func() {
		ui.Text(msg).Style(s.Grow(1), s.Shrink(1))
		if exists {
			widgets.OnClick(ui.Button("Switch to "+id), q.busyWhy, func() {
				q.a.SwitchConnection(q, id)
			})
		}
	}).Key("header-bar"))
}
