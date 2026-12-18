package audit

import (
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

var (
	reclaimFullMinBytes int64 = 32 << 20
	reclaimIncMinBytes  int64 = 8 << 20
)

// Maintain runs prefix rotation, optional age-based retention expiry,
// orphan temp cleanup, and best-effort SQLite space reclamation.
func (l *Log) Maintain(ctx context.Context) error {
	if l == nil {
		return nil
	}
	l.closeMu.RLock()
	defer l.closeMu.RUnlock()
	if l.dbClosed {
		return ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if l.ctx != nil && ctx != l.ctx {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		stop := context.AfterFunc(l.ctx, cancel)
		defer func() {
			stop()
			cancel()
		}()
	}
	return l.maintain(ctx)
}

func (l *Log) maintain(ctx context.Context) error {
	if l == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	l.maintainMu.Lock()
	defer l.maintainMu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}
	if l.archiveDir != "" {
		cleanupOrphanTemps(l.archiveDir, l.now())
		if err := l.cleanupPrunedLeftovers(ctx); err != nil {
			return err
		}
	}

	deletedRows := false
	// Phase 1: rotate excess live rows in bounded batches.
	if l.archiveDir != "" {
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			rotated, err := l.rotateOnce(ctx)
			if err != nil {
				return err
			}
			if !rotated {
				break
			}
			deletedRows = true
		}
	}

	// Phase 2: optional age-based expiry.
	if days := int(l.retentionDays.Load()); days > 0 {
		cutoff := l.now().UTC().Add(-time.Duration(days) * 24 * time.Hour)
		if _, err := l.expireArchives(ctx, days, cutoff); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		liveDeleted, err := l.expireLive(ctx, days, cutoff)
		if err != nil {
			return err
		}
		if liveDeleted {
			deletedRows = true
		}
	}

	// Phase 3: best-effort SQLite disk space reclamation outside any tx.
	if deletedRows && ctx.Err() == nil {
		l.reclaimSpace(ctx)
	}
	return nil
}

// SetRetentionDays updates the age retention window in days (0 keeps
// archives forever) and schedules a maintenance pass when days > 0.
func (l *Log) SetRetentionDays(days int) {
	if l == nil {
		return
	}
	days = max(0, days)
	l.retentionDays.Store(int64(days))
	if days > 0 {
		l.scheduleMaintain()
	}
}

func (l *Log) maintenanceEnabled() bool {
	return l.archiveDir != "" || l.retentionDays.Load() > 0
}

// scheduleMaintain runs Maintain in the background. If a pass is already
// running, it marks maintainAgain so another pass runs right after it
// finishes (preventing SetRetentionDays or append triggers from being lost).
func (l *Log) scheduleMaintain() {
	if l == nil || !l.maintenanceEnabled() {
		return
	}
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	if l.maintaining {
		l.maintainAgain = true
		l.mu.Unlock()
		return
	}
	l.maintaining = true
	l.maintainAgain = false
	l.wg.Add(1)
	l.mu.Unlock()
	go func() {
		defer l.wg.Done()
		for {
			_ = l.maintain(l.ctx)
			l.mu.Lock()
			if l.closed || !l.maintainAgain {
				l.maintaining = false
				l.maintainAgain = false
				l.mu.Unlock()
				return
			}
			l.maintainAgain = false
			l.mu.Unlock()
		}
	}()
}

type rotationBatch struct {
	firstID int64
	lastID  int64
	seg     segCheck
	tmpPath string
}

// writeRotationArchive reads, chain-verifies, and writes the candidate live
// prefix up to cutoffID into a synced temp gzip archive outside any write lock.
func (l *Log) writeRotationArchive(ctx context.Context, cutoffID int64) (rotationBatch, bool, error) {
	// Validate the prefix origin before opening the full-batch cursor so we
	// never nest SQLite queries or archive reads under an open rows handle.
	var firstRaw string
	if err := l.db.QueryRowContext(ctx, "SELECT event FROM audit WHERE id <= ? ORDER BY id ASC LIMIT 1", cutoffID).Scan(&firstRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return rotationBatch{}, false, nil
		}
		return rotationBatch{}, false, err
	}
	var firstEvent Event
	if json.Unmarshal([]byte(firstRaw), &firstEvent) != nil {
		return rotationBatch{}, false, nil
	}
	ok, err := l.prefixOriginValid(ctx, firstEvent.Seq, firstEvent.Prev)
	if err != nil || !ok {
		return rotationBatch{}, false, err
	}

	rows, err := l.db.QueryContext(ctx, "SELECT id, event FROM audit WHERE id <= ? ORDER BY id ASC", cutoffID)
	if err != nil {
		return rotationBatch{}, false, err
	}
	defer rows.Close()

	var (
		b       rotationBatch
		tmpFile *os.File
		gz      *gzip.Writer
		keep    bool
	)
	defer func() {
		if keep {
			return
		}
		if gz != nil {
			_ = gz.Close()
		}
		if tmpFile != nil {
			_ = tmpFile.Close()
		}
		if b.tmpPath != "" {
			_ = os.Remove(b.tmpPath)
		}
	}()

	for rows.Next() {
		var id int64
		var raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return rotationBatch{}, false, err
		}
		if !b.seg.next([]byte(raw)) {
			// Never archive a broken or tampered chain.
			return rotationBatch{}, false, nil
		}
		if b.seg.entries == 1 {
			if b.seg.firstSeq != firstEvent.Seq || b.seg.firstPrev != firstEvent.Prev {
				// Prefix changed concurrently before the full cursor opened.
				return rotationBatch{}, false, nil
			}
			b.firstID = id
			tmpFile, b.tmpPath, err = createArchiveTemp(l.archiveDir, b.seg.firstSeq)
			if err != nil {
				return rotationBatch{}, false, err
			}
			gz = gzip.NewWriter(tmpFile)
		}
		b.lastID = id
		if _, err := gz.Write([]byte(raw)); err != nil {
			return rotationBatch{}, false, err
		}
		if _, err := gz.Write([]byte{'\n'}); err != nil {
			return rotationBatch{}, false, err
		}
	}
	if err := rows.Err(); err != nil {
		return rotationBatch{}, false, err
	}
	if b.seg.entries == 0 {
		return rotationBatch{}, false, nil
	}
	if err := gz.Close(); err != nil {
		gz = nil
		return rotationBatch{}, false, err
	}
	gz = nil
	if err := tmpFile.Sync(); err != nil {
		return rotationBatch{}, false, err
	}
	if err := tmpFile.Close(); err != nil {
		tmpFile = nil
		return rotationBatch{}, false, err
	}
	tmpFile = nil
	keep = true
	return b, true, nil
}

// rotateOnce moves the oldest batch of live rows into a gzipped archive
// when live rows exceed l.maxRows. Returns rotated=true if a batch moved.
func (l *Log) rotateOnce(ctx context.Context) (bool, error) {
	var minID, maxID sql.NullInt64
	if err := l.db.QueryRowContext(ctx, "SELECT MIN(id), MAX(id) FROM audit").Scan(&minID, &maxID); err != nil {
		return false, err
	}
	if !minID.Valid || !maxID.Valid || maxID.Int64-minID.Int64+1 <= int64(l.maxRows) {
		return false, nil
	}
	// Exact count check: does a row exist past l.maxRows newest rows?
	var probe int64
	if err := l.db.QueryRowContext(ctx, "SELECT id FROM audit ORDER BY id DESC LIMIT 1 OFFSET ?", l.maxRows).Scan(&probe); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	if l.maxRows < 2 {
		return false, nil
	}
	batchSize := max(2, l.maxRows-l.keepRows)
	var cutoffID int64
	if err := l.db.QueryRowContext(ctx, "SELECT id FROM audit ORDER BY id ASC LIMIT 1 OFFSET ?", batchSize-1).Scan(&cutoffID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}

	if err := ensureArchiveDir(l.archiveDir); err != nil {
		return false, err
	}

	// Phase 1 (outside SQLite write lock): read, chain-verify, and write to temp gz.
	b, ok, err := l.writeRotationArchive(ctx, cutoffID)
	if err != nil || !ok {
		return false, err
	}

	// Phase 2 (inside BEGIN IMMEDIATE): verify prefix unchanged, rename,
	// append KindRotated, delete rotated rows, commit.
	finalName := archiveFileName(b.seg.firstSeq, b.seg.lastSeq)
	finalPath := filepath.Join(l.archiveDir, finalName)

	l.write.Lock()
	defer l.write.Unlock()

	removePath := b.tmpPath
	defer func() {
		if removePath != "" {
			_ = os.Remove(removePath)
		}
	}()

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
		// Another window already rotated or pruned this prefix.
		return false, nil
	}
	if err := refuseNonRegular(finalPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := os.Rename(b.tmpPath, finalPath); err != nil {
		return false, err
	}
	removePath = finalPath
	syncDir(l.archiveDir)

	headSeq, headHash, err := lastRow(tx)
	if err != nil {
		return false, err
	}
	e := l.chain(Event{
		Kind:   KindRotated,
		Detail: fmt.Sprintf("Archived entries %d to %d (%d entries) to %s", b.seg.firstSeq, b.seg.lastSeq, b.seg.entries, finalName),
		Rotation: &Rotation{
			FromSeq:     b.seg.firstSeq,
			ThroughSeq:  b.seg.lastSeq,
			ThroughHash: b.seg.lastHash,
			ThroughTime: b.seg.lastTime.UTC().Truncate(time.Millisecond),
			File:        finalName,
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
	removePath = ""
	// Set mtime only on the committed final file so cleanupOrphanTemps in
	// another window can never mistake an active .tmp- file for an orphan.
	_ = os.Chtimes(finalPath, b.seg.lastTime, b.seg.lastTime)
	return true, nil
}

// prefixOriginValid checks that a live prefix starting at (firstSeq,
// firstPrev) is legitimately anchored: entry 1 with empty prev, the
// preceding archive's last entry, or a KindPruned boundary in live SQLite
// or a committed archive.
func (l *Log) prefixOriginValid(ctx context.Context, firstSeq int64, firstPrev string) (bool, error) {
	if firstSeq == 1 {
		return firstPrev == "", nil
	}
	if firstSeq < 1 {
		return false, nil
	}
	archives, err := listArchives(l.archiveDir)
	if err != nil {
		return false, err
	}
	// Check newest archive ending at firstSeq-1 first.
	for i := len(archives) - 1; i >= 0; i-- {
		a := archives[i]
		if a.toSeq != firstSeq-1 {
			continue
		}
		seg, err := verifyArchiveFile(a)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				break
			}
			return false, err
		}
		if seg.broken == 0 && seg.lastSeq == firstSeq-1 && seg.lastHash == firstPrev {
			return true, nil
		}
		// Fall through to check whether a KindPruned boundary already
		// anchored firstSeq-1 (e.g. a damaged post-commit leftover archive).
		break
	}
	return l.hasPrunedAnchorAll(ctx, firstSeq-1, firstPrev, archives)
}

// reclaimSpace best-effort reclaims freed SQLite pages outside any
// transaction, ignoring SQLITE_BUSY and transient errors.
func (l *Log) reclaimSpace(ctx context.Context) {
	conn, err := l.db.Conn(ctx)
	if err != nil {
		return
	}
	defer conn.Close()

	var pageSize, pageCount, freelistCount, autoVacuum int64
	if conn.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize) != nil ||
		conn.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pageCount) != nil ||
		conn.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&freelistCount) != nil ||
		conn.QueryRowContext(ctx, "PRAGMA auto_vacuum").Scan(&autoVacuum) != nil {
		return
	}
	freedBytes := freelistCount * pageSize
	if autoVacuum != 2 {
		if freedBytes >= reclaimFullMinBytes && freelistCount*2 > pageCount {
			if _, err := conn.ExecContext(ctx, "PRAGMA auto_vacuum = INCREMENTAL"); err == nil {
				if _, err := conn.ExecContext(ctx, "VACUUM"); err == nil {
					_, _ = conn.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
				}
			}
		}
		return
	}
	if freedBytes >= reclaimIncMinBytes {
		_, _ = conn.ExecContext(ctx, "PRAGMA incremental_vacuum(1024)")
		_, _ = conn.ExecContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)")
	}
}
