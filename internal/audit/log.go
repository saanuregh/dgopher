package audit

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const writeBusyRetryWait = 15 * time.Second

func isSQLiteBusy(err error) bool {
	var se *sqlite.Error
	return errors.As(err, &se) && se.Code()&0xff == sqlite3.SQLITE_BUSY
}

// beginWriteTx opens a write transaction, retrying transient SQLITE_BUSY
// beyond SQLite's per-statement busy_timeout when multiple windows contend on
// the same state file on slow disks.
func (l *Log) beginWriteTx(ctx context.Context) (*sql.Tx, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	deadline := time.Now().Add(writeBusyRetryWait)
	for {
		tx, err := l.db.BeginTx(ctx, nil)
		if err == nil || !isSQLiteBusy(err) || time.Now().After(deadline) {
			return tx, err
		}
		timer := time.NewTimer(20 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// ErrClosed is returned when an operation is attempted on a closed audit Log.
var ErrClosed = errors.New("audit log is closed")

// Open opens the log kept in a state file.
func Open(db *sql.DB, opts ...Option) (*Log, error) {
	ctx, cancel := context.WithCancel(context.Background())
	l := &Log{
		db:         db,
		user:       currentUser(),
		maxRows:    rotateMax,
		keepRows:   rotateKeep,
		checkEvery: maintainCheckEvery,
		now:        time.Now,
		ctx:        ctx,
		cancel:     cancel,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(l)
		}
	}
	l.scheduleMaintain()
	return l, nil
}

// Close cancels background maintenance, waits for in-flight background
// work to finish, drains concurrent callers, and flushes pending traffic
// before the database closes.
func (l *Log) Close() error {
	if l == nil {
		return nil
	}
	l.closeOnce.Do(func() {
		l.mu.Lock()
		l.closed = true
		if l.timer != nil {
			l.timer.Stop()
			l.timer = nil
		}
		l.cancel()
		l.mu.Unlock()

		l.wg.Wait()

		l.closeMu.Lock()
		defer l.closeMu.Unlock()
		l.write.Lock()
		defer l.write.Unlock()
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer closeCancel()
		l.closeErr = l.flushLocked(closeCtx, false)
		l.dbClosed = true
	})
	return l.closeErr
}

func (l *Log) readCtx() context.Context {
	if l.ctx != nil {
		return l.ctx
	}
	return context.Background()
}

// Record appends an event after the traffic waiting, in one transaction
// that reads the last entry first: windows sharing the file keep one
// chain. It returns the entry's number.
func (l *Log) Record(e Event) (int64, error) {
	if l == nil {
		return 0, nil
	}
	l.closeMu.RLock()
	defer l.closeMu.RUnlock()
	if l.dbClosed {
		return 0, ErrClosed
	}
	l.write.Lock()
	defer l.write.Unlock()
	traffic, dropped := l.takeTraffic()
	ctx := l.readCtx()
	seq, err := l.append(ctx, append(withDropped(traffic, dropped), e))
	if err != nil && len(traffic)+dropped > 0 {
		// The entry is not lost with the traffic: it is written alone,
		// and the traffic counted as not kept — unless the whole database
		// is busy or closing, where retrying immediately only doubles the wait.
		l.countDropped(len(traffic) + dropped)
		if !isSQLiteBusy(err) && !errors.Is(err, context.Canceled) {
			seq, err = l.append(ctx, []Event{e})
		}
	}
	return seq, err
}

// waiting is traffic not written yet: its entry is made as it is written,
// so that redacting it does not hold up what sent it.
type waiting struct {
	at    time.Time
	entry func() Event
}

// Traffic keeps a statement or command as it went to a server, made into
// an entry by entry when it is written, soon, with what else was sent.
func (l *Log) Traffic(entry func() Event) {
	if l == nil {
		return
	}
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	if len(l.pending) < trafficMax {
		l.pending = append(l.pending, waiting{l.now(), entry})
	} else {
		l.dropped++
	}
	write := len(l.pending) >= trafficBatch && !l.writing
	if write {
		l.writing = true
		l.wg.Add(1)
	} else if l.timer == nil {
		l.timer = time.AfterFunc(trafficDelay, func() {
			l.mu.Lock()
			if l.closed {
				l.mu.Unlock()
				return
			}
			l.wg.Add(1)
			l.mu.Unlock()
			defer l.wg.Done()
			_ = l.flushPending(true)
		})
	}
	l.mu.Unlock()
	if write {
		go func() {
			defer l.wg.Done()
			_ = l.flushPending(true)
		}()
	}
}

// Flush writes the traffic waiting.
func (l *Log) Flush() error {
	if l == nil {
		return nil
	}
	l.closeMu.RLock()
	defer l.closeMu.RUnlock()
	if l.dbClosed {
		return ErrClosed
	}
	return l.flushPending(true)
}

func (l *Log) flushPending(allowMaintain bool) error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	idle := len(l.pending) == 0 && l.dropped == 0
	l.mu.Unlock()
	if idle {
		return nil
	}
	l.write.Lock()
	defer l.write.Unlock()
	return l.flushLocked(l.readCtx(), allowMaintain)
}

func (l *Log) flushLocked(ctx context.Context, allowMaintain bool) error {
	traffic, dropped := l.takeTraffic()
	if len(traffic)+dropped == 0 {
		return nil
	}
	_, err := l.appendLocked(ctx, withDropped(traffic, dropped), allowMaintain)
	if err != nil {
		l.countDropped(len(traffic) + dropped)
	}
	return err
}

// takeTraffic makes the entries of the traffic waiting, and says how much
// before it was not kept.
func (l *Log) takeTraffic() ([]Event, int) {
	l.mu.Lock()
	pending, dropped := l.pending, l.dropped
	l.pending, l.dropped, l.writing = nil, 0, false
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
	l.mu.Unlock()
	events := make([]Event, 0, len(pending)+1)
	for _, w := range pending {
		e := w.entry()
		e.Kind, e.Time = KindTraffic, w.at
		events = append(events, e)
	}
	return events, dropped
}

// withDropped adds to traffic an entry saying how much was not kept.
func withDropped(traffic []Event, dropped int) []Event {
	if dropped == 0 {
		return traffic
	}
	return append(traffic, Event{Kind: KindTraffic, Time: time.Now(),
		Detail: fmt.Sprintf("%d statements and commands sent were not recorded: more waited to be written than the log keeps, or writing them failed", dropped)})
}

// countDropped counts traffic that could not be written, for the next
// write to say so.
func (l *Log) countDropped(n int) {
	l.mu.Lock()
	l.dropped += n
	l.mu.Unlock()
}

// append writes events after the last entry, in one transaction, and
// returns the number of the last.
func (l *Log) append(ctx context.Context, events []Event) (int64, error) {
	return l.appendLocked(ctx, events, true)
}

func (l *Log) appendLocked(ctx context.Context, events []Event, allowMaintain bool) (int64, error) {
	tx, err := l.beginWriteTx(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	seq, prev, err := lastRow(tx)
	if err != nil {
		return 0, err
	}
	for _, e := range events {
		e = l.chain(e, seq, prev)
		if err := insert(tx, e); err != nil {
			return 0, err
		}
		seq, prev = e.Seq, e.Hash
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if allowMaintain && l.maintenanceEnabled() {
		l.appends += len(events)
		if l.checkEvery > 0 && l.appends >= l.checkEvery {
			l.appends = 0
			l.scheduleMaintain()
		}
	}
	return seq, nil
}

// Head returns the last entry's number and hash: written down elsewhere,
// as in a ticket or a chat, they anchor the log, so that a later rewrite
// of it, whole or of its end, shows.
func (l *Log) Head() (int64, string, error) {
	if l == nil {
		return 0, "", nil
	}
	l.closeMu.RLock()
	defer l.closeMu.RUnlock()
	if l.dbClosed {
		return 0, "", ErrClosed
	}
	if err := l.flushPending(true); err != nil {
		return 0, "", fmt.Errorf("reading the audit head: %w", err)
	}
	seq, hash, err := lastRowContext(l.readCtx(), l.db)
	if err != nil {
		return 0, "", fmt.Errorf("reading the audit head: %w", err)
	}
	return seq, hash, nil
}

func currentUser() string {
	name := ""
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	if h, err := os.Hostname(); err == nil {
		name += "@" + h
	}
	return name
}

// chain numbers an event after the one of seq and hash prev, and seals it.
func (l *Log) chain(e Event, seq int64, prev string) Event {
	e.Seq, e.Prev = seq+1, prev
	if e.Time.IsZero() {
		now := l.now
		if now == nil {
			now = time.Now
		}
		e.Time = now()
	}
	e.Time = e.Time.UTC().Truncate(time.Millisecond)
	e.User = l.user
	e.Hash = hashOf(e)
	return e
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func lastRow(q querier) (int64, string, error) {
	return lastRowContext(context.Background(), q)
}

func lastRowContext(ctx context.Context, q querier) (int64, string, error) {
	var seq int64
	var hash, raw string
	err := q.QueryRowContext(ctx, "SELECT seq, hash, event FROM audit ORDER BY id DESC LIMIT 1").Scan(&seq, &hash, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil
	}
	if err != nil {
		return 0, "", err
	}
	var e Event
	if err := json.Unmarshal([]byte(raw), &e); err != nil {
		return 0, "", fmt.Errorf("the last audit entry is not valid JSON: %w", err)
	}
	if seq != e.Seq || hash != e.Hash {
		return 0, "", errors.New("the last audit entry's columns do not match its signed data")
	}
	return seq, hash, nil
}

func insert(tx *sql.Tx, e Event) error {
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO audit (seq, time, kind, hash, event) VALUES (?, ?, ?, ?, ?)",
		e.Seq, e.Time.UTC().Format(time.RFC3339Nano), e.Kind, e.Hash, string(data))
	return err
}

// Read returns the newest events first, at most limit (all for 0), with
// the traffic or without it. When traffic is false and live rows have
// fewer than limit entries, it backfills newest-first from up to 5 recent
// committed archives.
func (l *Log) Read(limit int, traffic bool) ([]Event, error) {
	if l == nil {
		return nil, nil
	}
	l.closeMu.RLock()
	defer l.closeMu.RUnlock()
	if l.dbClosed {
		return nil, ErrClosed
	}
	sqlLimit := limit
	if sqlLimit <= 0 {
		sqlLimit = -1
	}
	if err := l.flushPending(true); err != nil {
		return nil, err
	}
	ctx := l.readCtx()
	snap, err := l.openReadSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	defer snap.close()

	// As the index of what is not traffic (package state) reads it.
	query := "SELECT event FROM audit WHERE kind != '" + KindTraffic + "' ORDER BY id DESC LIMIT ?"
	if traffic {
		query = "SELECT event FROM audit ORDER BY id DESC LIMIT ?"
	}
	rows, err := snap.conn.QueryContext(ctx, query, sqlLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return out, err
		}
		var e Event
		if json.Unmarshal([]byte(data), &e) == nil {
			out = append(out, e)
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}

	if !traffic && l.archiveDir != "" && snap.hasLive && (limit <= 0 || len(out) < limit) {
		all, err := listArchives(l.archiveDir)
		if err == nil && len(all) > 0 {
			archives := filterCommittedArchives(all, snap.firstLiveSeq, snap.maxPrunedThrough)
			start := max(0, len(archives)-readBackfillArchives)
			for i := len(archives) - 1; i >= start; i-- {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				var batch []Event
				rerr := l.readArchive(archives[i].path, func(line []byte) (bool, error) {
					if err := ctx.Err(); err != nil {
						return false, err
					}
					var e Event
					if json.Unmarshal(line, &e) == nil && e.Kind != KindTraffic {
						batch = append(batch, e)
					}
					return true, nil
				})
				if rerr != nil {
					if errors.Is(rerr, context.Canceled) || errors.Is(rerr, context.DeadlineExceeded) {
						return nil, rerr
					}
					continue
				}
				slices.Reverse(batch)
				for _, e := range batch {
					out = append(out, e)
					if limit > 0 && len(out) >= limit {
						return out, nil
					}
				}
			}
		}
	}
	return out, nil
}

// ImportFiles copies the log an older version kept in files of dir, its
// rotated files then audit.jsonl, into the state file, entries as they
// were: a chain broken in the files stays broken. A damaged end of the
// last file, as a write cut short leaves, is left out, and an entry says
// so. It returns the files read, which the caller sets aside once the
// import is committed, and the rows it wrote.
func ImportFiles(tx *sql.Tx, dir string) (files []string, imported int, err error) {
	if files, err = rotated(dir); err != nil {
		return nil, 0, err
	}
	if _, err := os.Lstat(filepath.Join(dir, FileName)); err == nil {
		files = append(files, filepath.Join(dir, FileName))
	}
	var last Event
	for i, path := range files {
		info, err := os.Lstat(path)
		if err != nil {
			return nil, 0, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, 0, fmt.Errorf("refusing to import symlink %s", filepath.Base(path))
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, 0, err
		}
		for line, off := 1, 0; off < len(data); line++ {
			end := bytes.IndexByte(data[off:], '\n')
			complete := end >= 0
			if !complete {
				end = len(data) - off
			}
			var e Event
			if err := json.Unmarshal(data[off:off+end], &e); err != nil {
				if i == len(files)-1 {
					// A write cut short: what follows the last whole entry.
					l := Log{user: currentUser()}
					e := l.chain(Event{Kind: KindRecovered, Detail: fmt.Sprintf("%d damaged bytes after entry %d of %s were left out of the import; the file is kept as %s.migrated",
						len(data)-off, last.Seq, filepath.Base(path), filepath.Base(path))}, last.Seq, last.Hash)
					if err := insert(tx, e); err != nil {
						return nil, 0, err
					}
					imported++
					break
				}
				return nil, 0, fmt.Errorf("%s, line %d: the entry is not valid JSON; move the file aside to open the project", filepath.Base(path), line)
			}
			if err := insert(tx, e); err != nil {
				return nil, 0, err
			}
			last = e
			imported++
			off += end + 1
		}
	}
	return files, imported, nil
}
