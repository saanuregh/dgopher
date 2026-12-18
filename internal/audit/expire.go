package audit

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"
)

var prunedKindNeedle = []byte(`"` + KindPruned + `"`)

// validPrunedEvent verifies that e is an intact, well-formed KindPruned
// entry using the hashed JSON payload rather than the unhashed SQLite column.
func validPrunedEvent(e Event) bool {
	return e.Kind == KindPruned &&
		e.Rotation != nil &&
		e.Rotation.FromSeq >= 1 &&
		e.Rotation.ThroughSeq >= e.Rotation.FromSeq &&
		e.Rotation.ThroughSeq < e.Seq &&
		isHex64(e.Rotation.ThroughHash) &&
		hashOf(e) == e.Hash
}

func (l *Log) clearLeftoverCache() {
	l.checkedLeftoverHead = ""
	l.checkedLeftoverTail = ""
}

func (l *Log) hasPrunedAnchor(ctx context.Context, throughSeq int64, throughHash string) (bool, error) {
	rows, err := l.db.QueryContext(ctx, "SELECT event FROM audit WHERE kind != '"+KindTraffic+"' AND kind = ?", KindPruned)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return false, err
		}
		var e Event
		if json.Unmarshal([]byte(raw), &e) != nil || !validPrunedEvent(e) {
			continue
		}
		if e.Rotation.ThroughSeq == throughSeq && e.Rotation.ThroughHash == throughHash {
			return true, nil
		}
	}
	return false, rows.Err()
}

// hasPrunedAnchorAll checks live SQLite first, then archives newer than
// throughSeq (newest first), for a verified KindPruned anchoring
// (throughSeq, throughHash).
func (l *Log) hasPrunedAnchorAll(ctx context.Context, throughSeq int64, throughHash string, archives []archiveFile) (bool, error) {
	ok, err := l.hasPrunedAnchor(ctx, throughSeq, throughHash)
	if err != nil || ok {
		return ok, err
	}
	for i := len(archives) - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		a := archives[i]
		if a.toSeq <= throughSeq {
			break
		}
		found := false
		rerr := readArchiveLines(a.path, func(line []byte) (bool, error) {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			if !bytes.Contains(line, prunedKindNeedle) {
				return true, nil
			}
			var e Event
			if json.Unmarshal(line, &e) == nil && validPrunedEvent(e) {
				if e.Rotation.ThroughSeq == throughSeq && e.Rotation.ThroughHash == throughHash {
					found = true
					return false, nil
				}
			}
			return true, nil
		})
		if rerr != nil {
			if errors.Is(rerr, context.Canceled) || errors.Is(rerr, context.DeadlineExceeded) {
				return false, rerr
			}
			continue
		}
		if found {
			return true, nil
		}
	}
	return false, nil
}

// maxPrunedInArchives scans archives newest-first in a single pass for
// verified KindPruned entries whose ThroughSeq reaches at least stopAt.
func maxPrunedInArchives(ctx context.Context, archives []archiveFile, stopAt int64) (int64, error) {
	var maxThrough int64
	for i := len(archives) - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return maxThrough, err
		}
		a := archives[i]
		if a.toSeq <= stopAt {
			break
		}
		rerr := readArchiveLines(a.path, func(line []byte) (bool, error) {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			if !bytes.Contains(line, prunedKindNeedle) {
				return true, nil
			}
			var e Event
			if json.Unmarshal(line, &e) == nil && validPrunedEvent(e) {
				if e.Rotation.ThroughSeq > maxThrough {
					maxThrough = e.Rotation.ThroughSeq
				}
			}
			return true, nil
		})
		if rerr != nil {
			if errors.Is(rerr, context.Canceled) || errors.Is(rerr, context.DeadlineExceeded) {
				return maxThrough, rerr
			}
			continue
		}
		if maxThrough >= stopAt {
			return maxThrough, nil
		}
	}
	return maxThrough, nil
}

// cleanupPrunedLeftovers unlinks any archive on disk whose range was
// already committed as KindPruned (e.g. after a crash or Windows file-lock
// error between tx.Commit and os.Remove), before rotation runs.
func (l *Log) cleanupPrunedLeftovers(ctx context.Context) error {
	archives, err := listArchives(l.archiveDir)
	if err != nil || len(archives) == 0 {
		l.clearLeftoverCache()
		return err
	}
	var firstLiveSeq int64
	if err := l.db.QueryRowContext(ctx, "SELECT seq FROM audit ORDER BY id ASC LIMIT 1").Scan(&firstLiveSeq); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	maxPruned, err := latestPrunedThrough(ctx, l.db)
	if err != nil {
		return err
	}
	// Filter to committed archives (< firstLiveSeq).
	committed := archives[:0]
	for _, a := range archives {
		if a.toSeq >= firstLiveSeq {
			break
		}
		committed = append(committed, a)
	}
	if len(committed) == 0 {
		l.clearLeftoverCache()
		return nil
	}
	tailName := committed[len(committed)-1].name
	// Only scan newer archives for rotated-out KindPruned markers when the
	// committed archive window (head or tail) has changed since our last scan.
	if maxPruned < committed[0].toSeq && len(committed) > 1 &&
		(l.checkedLeftoverHead != committed[0].name || l.checkedLeftoverTail != tailName) {
		archMax, err := maxPrunedInArchives(ctx, committed[1:], committed[0].toSeq)
		if err != nil {
			return err
		}
		if archMax > maxPruned {
			maxPruned = archMax
		}
	}
	for _, a := range committed {
		if a.toSeq <= maxPruned {
			if rerr := l.removeArchive(a.path); rerr != nil {
				return rerr
			}
			continue
		}
		l.checkedLeftoverHead = a.name
		l.checkedLeftoverTail = tailName
		return nil
	}
	l.clearLeftoverCache()
	return nil
}

// expireArchives removes the oldest contiguous prefix of committed
// archives whose actual maximum event timestamp is strictly before cutoff.
func (l *Log) expireArchives(ctx context.Context, days int, cutoff time.Time) (bool, error) {
	if l.archiveDir == "" {
		return false, nil
	}
	archives, err := listArchives(l.archiveDir)
	if err != nil || len(archives) == 0 {
		return false, err
	}
	var firstLiveSeq int64
	if err := l.db.QueryRowContext(ctx, "SELECT seq FROM audit ORDER BY id ASC LIMIT 1").Scan(&firstLiveSeq); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}

	changed := false
	for i, a := range archives {
		if err := ctx.Err(); err != nil {
			return changed, err
		}
		if a.toSeq >= firstLiveSeq {
			break // uncommitted pre-commit overlap
		}
		newer := archives[i+1:]
		// Fast O(1) indexed check for live KindPruned covering a.toSeq
		// (rotated-out KindPruned leftovers were already unlinked by
		// cleanupPrunedLeftovers at the start of Maintain).
		if covered, err := latestPrunedThrough(ctx, l.db); err != nil {
			return changed, err
		} else if covered >= a.toSeq {
			if rerr := l.removeArchive(a.path); rerr != nil {
				return changed, rerr
			}
			l.clearLeftoverCache()
			changed = true
			continue
		}
		seg, err := verifyArchiveFile(a)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return changed, err
		}
		if seg.broken != 0 {
			// Never silently delete a tampered or corrupted archive.
			return changed, nil
		}
		if !seg.maxTime.Before(cutoff) {
			break // preserve contiguous retention suffix
		}
		// Never launder an unauthorized deletion of an earlier archive:
		// this archive must start at entry 1 or be anchored by a verified
		// KindPruned (inside this archive, in live SQLite, or in a newer archive).
		if seg.firstSeq == 1 {
			if seg.firstPrev != "" {
				return changed, nil
			}
		} else {
			if !isHex64(seg.firstPrev) {
				return changed, nil
			}
			anchor, ok := seg.prunedAnchors[seg.firstSeq-1]
			if !ok || anchor != seg.firstPrev {
				anchored, err := l.hasPrunedAnchorAll(ctx, seg.firstSeq-1, seg.firstPrev, newer)
				if err != nil || !anchored {
					return changed, err
				}
			}
		}

		pruned, err := l.pruneOneArchive(ctx, a, seg, days)
		if pruned {
			l.clearLeftoverCache()
			changed = true
		}
		if err != nil {
			return changed, err
		}
	}
	return changed, nil
}

func (l *Log) pruneOneArchive(ctx context.Context, a archiveFile, seg segCheck, days int) (bool, error) {
	committed, err := l.commitPruneArchive(ctx, a, seg, days)
	if err != nil || !committed {
		return false, err
	}
	if err := l.removeArchive(a.path); err != nil {
		return true, err
	}
	return true, nil
}

func (l *Log) commitPruneArchive(ctx context.Context, a archiveFile, seg segCheck, days int) (bool, error) {
	l.write.Lock()
	defer l.write.Unlock()

	tx, err := l.beginWriteTx(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	// Multi-window idempotency inside BEGIN IMMEDIATE: if another window
	// just committed KindPruned covering a.toSeq, rollback and unlink only.
	if latestThrough, err := latestPrunedThrough(ctx, tx); err != nil {
		return false, err
	} else if latestThrough >= a.toSeq {
		return true, nil
	}
	if _, err := os.Lstat(a.path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	headSeq, headHash, err := lastRow(tx)
	if err != nil {
		return false, err
	}
	e := l.chain(Event{
		Kind:   KindPruned,
		Detail: fmt.Sprintf("Removed entries %d to %d (%d entries, %s) older than %d days", seg.firstSeq, seg.lastSeq, seg.entries, a.name, days),
		Rotation: &Rotation{
			FromSeq:     seg.firstSeq,
			ThroughSeq:  seg.lastSeq,
			ThroughHash: seg.lastHash,
			ThroughTime: seg.maxTime.UTC().Truncate(time.Millisecond),
			File:        a.name,
		},
	}, headSeq, headHash)
	if err := insert(tx, e); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func latestPrunedThrough(ctx context.Context, q querier) (int64, error) {
	var raw string
	err := q.QueryRowContext(ctx, "SELECT event FROM audit WHERE kind != '"+KindTraffic+"' AND kind = ? ORDER BY id DESC LIMIT 1", KindPruned).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var e Event
	if json.Unmarshal([]byte(raw), &e) != nil || !validPrunedEvent(e) {
		return 0, nil
	}
	return e.Rotation.ThroughSeq, nil
}

type expiredLiveBatch struct {
	firstID   int64
	lastID    int64
	firstKind string
	seg       segCheck
}

func (l *Log) scanExpiredLive(ctx context.Context, cutoff time.Time) (expiredLiveBatch, bool, error) {
	rows, err := l.db.QueryContext(ctx, "SELECT id, event FROM audit ORDER BY id ASC")
	if err != nil {
		return expiredLiveBatch{}, false, err
	}
	defer rows.Close()

	var b expiredLiveBatch
	for rows.Next() {
		var id int64
		var raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return expiredLiveBatch{}, false, err
		}
		var e Event
		if json.Unmarshal([]byte(raw), &e) != nil {
			return expiredLiveBatch{}, false, nil // corrupt: abort expiry
		}
		if !e.Time.Before(cutoff) {
			break
		}
		if !b.seg.nextEvent(e) {
			return expiredLiveBatch{}, false, nil // corrupt: abort expiry
		}
		if b.seg.entries == 1 {
			b.firstID = id
			b.firstKind = e.Kind
		}
		b.lastID = id
	}
	if err := rows.Err(); err != nil {
		return expiredLiveBatch{}, false, err
	}
	return b, b.seg.entries > 0, nil
}

// expireLive trims the oldest live SQLite rows older than cutoff when no
// committed archives remain, appending KindPruned before deleting so seq
// never resets to 1.
func (l *Log) expireLive(ctx context.Context, days int, cutoff time.Time) (bool, error) {
	var firstLiveSeq int64
	if err := l.db.QueryRowContext(ctx, "SELECT seq FROM audit ORDER BY id ASC LIMIT 1").Scan(&firstLiveSeq); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	maxPruned, err := latestPrunedThrough(ctx, l.db)
	if err != nil {
		return false, err
	}
	if hasCommittedArchives, err := l.hasCommittedArchives(firstLiveSeq, maxPruned); err != nil || hasCommittedArchives {
		return false, err
	}

	b, ok, err := l.scanExpiredLive(ctx, cutoff)
	if err != nil || !ok {
		return false, err
	}
	// Lone-marker guard: never replace a lone KindPruned row with another.
	if b.seg.entries == 1 && b.firstKind == KindPruned {
		return false, nil
	}
	// Verify prefix start is legitimately anchored before pruning.
	if b.seg.firstSeq == 1 {
		if b.seg.firstPrev != "" {
			return false, nil
		}
	} else {
		ok, err := l.hasPrunedAnchor(ctx, b.seg.firstSeq-1, b.seg.firstPrev)
		if err != nil || !ok {
			return false, err
		}
	}

	l.write.Lock()
	defer l.write.Unlock()

	tx, err := l.beginWriteTx(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var curFirstID, curFirstSeq int64
	if err := tx.QueryRow("SELECT id, seq FROM audit ORDER BY id ASC LIMIT 1").Scan(&curFirstID, &curFirstSeq); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	if curFirstID != b.firstID || curFirstSeq != b.seg.firstSeq {
		return false, nil
	}
	txMaxPruned, err := latestPrunedThrough(context.Background(), tx)
	if err != nil {
		return false, err
	}
	if hasCommittedArchives, err := l.hasCommittedArchives(curFirstSeq, txMaxPruned); err != nil || hasCommittedArchives {
		return false, err
	}

	headSeq, headHash, err := lastRow(tx)
	if err != nil {
		return false, err
	}
	// Append KindPruned BEFORE deleting so seq never resets to 1 even if
	// every prior live entry expired.
	e := l.chain(Event{
		Kind:   KindPruned,
		Detail: fmt.Sprintf("Removed entries %d to %d (%d entries) older than %d days", b.seg.firstSeq, b.seg.lastSeq, b.seg.entries, days),
		Rotation: &Rotation{
			FromSeq:     b.seg.firstSeq,
			ThroughSeq:  b.seg.lastSeq,
			ThroughHash: b.seg.lastHash,
			ThroughTime: b.seg.maxTime.UTC().Truncate(time.Millisecond),
		},
	}, headSeq, headHash)
	if err := insert(tx, e); err != nil {
		return false, err
	}
	if _, err := tx.Exec("DELETE FROM audit WHERE id <= ?", b.lastID); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (l *Log) hasCommittedArchives(firstLiveSeq, maxPrunedThrough int64) (bool, error) {
	archives, err := listArchives(l.archiveDir)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(archives, func(a archiveFile) bool {
		return isCommittedArchive(a, firstLiveSeq, maxPrunedThrough)
	}), nil
}
