package audit

import (
	"bufio"
	"compress/flate"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"sync"
	"time"
)

// segCheck validates the hash chain, sequence contiguity, and rotation
// invariants of one contiguous segment (an archive file or live SQLite).
type segCheck struct {
	entries   int
	firstSeq  int64
	firstPrev string
	lastSeq   int64
	lastHash  string
	lastTime  time.Time
	maxTime   time.Time

	firstRotatedSeq     int64
	firstRotatedThrough int64
	maxRotatedThrough   int64
	firstPrunedSeq      int64
	firstPrunedThrough  int64
	maxPrunedThrough    int64
	prunedAnchors       map[int64]string

	broken int64
	reason string
}

func (c *segCheck) fail(seq int64, reason string) bool {
	c.broken, c.reason = seq, reason
	return false
}

func (c *segCheck) next(data []byte) bool {
	var e Event
	if err := json.Unmarshal(data, &e); err != nil {
		return c.fail(c.lastSeq+1, "the entry is not valid JSON")
	}
	return c.nextEvent(e)
}

func (c *segCheck) nextRow(seq int64, timeStr, kind, hash string, data []byte) bool {
	var e Event
	if err := json.Unmarshal(data, &e); err != nil {
		return c.fail(c.lastSeq+1, "the entry is not valid JSON")
	}
	if !c.nextEvent(e) {
		return false
	}
	if seq != e.Seq || timeStr != e.Time.UTC().Format(time.RFC3339Nano) || kind != e.Kind || hash != e.Hash {
		c.entries--
		return c.fail(e.Seq, "the entry's stored columns do not match its signed data")
	}
	return true
}

func (c *segCheck) nextEvent(e Event) bool {
	if e.Seq < 1 {
		return c.fail(c.lastSeq+1, "the entry has an invalid sequence number")
	}
	if hashOf(e) != e.Hash {
		return c.fail(e.Seq, "the entry was changed after it was written")
	}
	if c.entries == 0 {
		c.firstSeq = e.Seq
		c.firstPrev = e.Prev
	} else {
		if e.Prev != c.lastHash {
			return c.fail(e.Seq, "an entry before this one was removed, changed or inserted")
		}
		if e.Seq != c.lastSeq+1 {
			return c.fail(e.Seq, fmt.Sprintf("entries %d to %d are missing", c.lastSeq+1, e.Seq-1))
		}
	}
	if e.Kind == KindRotated || e.Kind == KindPruned {
		if errReason := c.checkRotation(e); errReason != "" {
			return c.fail(e.Seq, errReason)
		}
	}
	c.lastSeq, c.lastHash, c.lastTime = e.Seq, e.Hash, e.Time
	if c.entries == 0 || e.Time.After(c.maxTime) {
		c.maxTime = e.Time
	}
	c.entries++
	return true
}

func (c *segCheck) checkRotation(e Event) string {
	r := e.Rotation
	if r == nil {
		return "the rotation entry is missing its metadata"
	}
	if r.FromSeq < 1 || r.ThroughSeq < r.FromSeq || r.ThroughSeq >= e.Seq {
		return "the rotation entry has an invalid sequence range"
	}
	if !isHex64(r.ThroughHash) {
		return "the rotation entry has an invalid hash"
	}
	if e.Kind == KindRotated {
		if c.maxRotatedThrough > 0 && r.ThroughSeq <= c.maxRotatedThrough {
			return "the rotated sequence numbers are not strictly increasing"
		}
		if c.firstRotatedThrough == 0 {
			c.firstRotatedSeq = e.Seq
			c.firstRotatedThrough = r.ThroughSeq
		}
		c.maxRotatedThrough = r.ThroughSeq
		return ""
	}
	if c.maxPrunedThrough > 0 && r.ThroughSeq <= c.maxPrunedThrough {
		return "the pruned sequence numbers are not strictly increasing"
	}
	if c.firstPrunedThrough == 0 {
		c.firstPrunedSeq = e.Seq
		c.firstPrunedThrough = r.ThroughSeq
	}
	c.maxPrunedThrough = r.ThroughSeq
	if c.prunedAnchors == nil {
		c.prunedAnchors = map[int64]string{}
	}
	c.prunedAnchors[r.ThroughSeq] = r.ThroughHash
	return ""
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	var dst [32]byte
	_, err := hex.Decode(dst[:], []byte(s))
	return err == nil
}

func isArchiveCorruptErr(err error) bool {
	if errors.Is(err, gzip.ErrHeader) || errors.Is(err, gzip.ErrChecksum) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		return true
	}
	var corrupt flate.CorruptInputError
	var internal flate.InternalError
	return errors.As(err, &corrupt) || errors.As(err, &internal)
}

func (l *Log) verifyArchiveFile(a archiveFile) (segCheck, error) {
	l.archiveMu.RLock()
	defer l.archiveMu.RUnlock()
	return verifyArchiveFile(a)
}

// verifyArchiveFile reads and chain-verifies a single gzipped archive file.
// Damaged gzip streams are reported in seg.broken/seg.reason; OS errors
// such as os.ErrNotExist or symlink refusals are returned as err.
func verifyArchiveFile(a archiveFile) (segCheck, error) {
	var seg segCheck
	err := readArchiveLines(a.path, func(line []byte) (bool, error) {
		return seg.next(line), nil
	})
	if err != nil {
		if isArchiveCorruptErr(err) {
			seg.fail(a.fromSeq, fmt.Sprintf("archive %s is damaged: %v", a.name, err))
			return seg, nil
		}
		return seg, err
	}
	if seg.broken != 0 {
		return seg, nil
	}
	if seg.entries == 0 {
		seg.fail(a.fromSeq, fmt.Sprintf("archive %s is empty", a.name))
		return seg, nil
	}
	if seg.firstSeq != a.fromSeq || seg.lastSeq != a.toSeq {
		seg.fail(seg.firstSeq, fmt.Sprintf("archive %s holds entries %d to %d instead of %d to %d", a.name, seg.firstSeq, seg.lastSeq, a.fromSeq, a.toSeq))
	}
	return seg, nil
}

// readSnapshot holds a SQLite WAL read snapshot on a dedicated connection
// without acquiring a write lock (avoiding _txlock=immediate blocking).
type readSnapshot struct {
	conn             *sql.Conn
	hasLive          bool
	firstLiveSeq     int64
	maxPrunedThrough int64
}

func (l *Log) openReadSnapshot(ctx context.Context) (*readSnapshot, error) {
	conn, err := l.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := conn.ExecContext(ctx, "BEGIN DEFERRED"); err != nil {
		conn.Close()
		return nil, err
	}
	snap := &readSnapshot{conn: conn}
	// First SELECT acquires the WAL read mark on conn.
	var seq int64
	err = conn.QueryRowContext(ctx, "SELECT seq FROM audit ORDER BY id ASC LIMIT 1").Scan(&seq)
	if err == nil {
		snap.hasLive = true
		snap.firstLiveSeq = seq
	} else if !errors.Is(err, sql.ErrNoRows) {
		snap.close()
		return nil, err
	}
	if snap.hasLive {
		maxPruned, err := latestPrunedThrough(ctx, conn)
		if err != nil {
			snap.close()
			return nil, err
		}
		snap.maxPrunedThrough = maxPruned
	}
	return snap, nil
}

func (s *readSnapshot) close() {
	if s == nil || s.conn == nil {
		return
	}
	_, _ = s.conn.ExecContext(context.Background(), "ROLLBACK")
	_ = s.conn.Close()
	s.conn = nil
}

// filterCommittedArchives selects archive files committed before this
// snapshot's live range and not already pruned by retention.
func filterCommittedArchives(all []archiveFile, firstLiveSeq, maxPrunedThrough int64) []archiveFile {
	var out []archiveFile
	for _, a := range all {
		if isCommittedArchive(a, firstLiveSeq, maxPrunedThrough) {
			out = append(out, a)
		}
	}
	return out
}

const snapshotRetryMax = 5

// Verify checks the whole log across retained archive files and live
// SQLite, in the order written: that every entry's hash holds, that each
// names the one before it, and that the first remaining entry is either
// entry 1 or anchored by a KindPruned boundary.
func (l *Log) Verify() (Verification, error) {
	if l == nil {
		return Verification{}, nil
	}
	l.closeMu.RLock()
	defer l.closeMu.RUnlock()
	if l.dbClosed {
		return Verification{}, ErrClosed
	}
	if err := l.flushPending(true); err != nil {
		return Verification{}, err
	}
	ctx := l.readCtx()
	var err error
	for range snapshotRetryMax {
		var v Verification
		var retry bool
		v, retry, err = l.verifyOnce(ctx)
		if !retry {
			return v, err
		}
	}
	if err != nil {
		return Verification{}, err
	}
	return Verification{}, errors.New("the audit log was rotated or pruned concurrently during verification; try again")
}

// snapshotStale reports whether concurrent pruning or rotation changed the
// live audit boundary after snap was opened. Querying latestPrunedThrough
// before firstLiveSeq closes the ABA window where a newly committed
// KindPruned is itself rotated out of live SQLite before the check.
func (l *Log) snapshotStale(ctx context.Context, snap *readSnapshot) (bool, error) {
	if l.archiveDir == "" {
		return false, nil
	}
	curPruned, err := latestPrunedThrough(ctx, l.db)
	if err != nil {
		return false, err
	}
	if curPruned != snap.maxPrunedThrough {
		return true, nil
	}
	var curFirstLiveSeq int64
	err = l.db.QueryRowContext(ctx, "SELECT seq FROM audit ORDER BY id ASC LIMIT 1").Scan(&curFirstLiveSeq)
	curHasLive := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	return curHasLive != snap.hasLive || curFirstLiveSeq != snap.firstLiveSeq, nil
}

func (l *Log) verifyOnce(ctx context.Context) (v Verification, retry bool, err error) {
	snap, err := l.openReadSnapshot(ctx)
	if err != nil {
		return Verification{}, false, err
	}
	defer snap.close()

	allArchives, err := listArchives(l.archiveDir)
	if err != nil {
		return Verification{}, false, err
	}
	if stale, err := l.snapshotStale(ctx, snap); err != nil {
		return Verification{}, false, err
	} else if stale {
		return Verification{}, true, nil
	}
	if !snap.hasLive {
		if len(allArchives) > 0 {
			return Verification{
				Broken: allArchives[0].fromSeq,
				Reason: "the live audit log is empty while archived segments remain",
			}, false, nil
		}
		return Verification{}, false, nil
	}

	archives := filterCommittedArchives(allArchives, snap.firstLiveSeq, snap.maxPrunedThrough)

	// Verify archive segments in parallel (bounded by GOMAXPROCS).
	archSegs := make([]segCheck, len(archives))
	archErrs := make([]error, len(archives))
	if len(archives) > 0 {
		workers := min(len(archives), max(1, runtime.GOMAXPROCS(0)))
		jobs := make(chan int, len(archives))
		for i := range archives {
			jobs <- i
		}
		close(jobs)
		var wg sync.WaitGroup
		wg.Add(workers)
		for range workers {
			go func() {
				defer wg.Done()
				for i := range jobs {
					if err := ctx.Err(); err != nil {
						archErrs[i] = err
						continue
					}
					archSegs[i], archErrs[i] = l.verifyArchiveFile(archives[i])
				}
			}()
		}
		wg.Wait()
		for _, aerr := range archErrs {
			if aerr != nil {
				if errors.Is(aerr, os.ErrNotExist) {
					return Verification{}, true, aerr
				}
				return Verification{}, false, aerr
			}
		}
	}

	// Verify live SQLite rows on the pinned WAL read snapshot.
	rows, err := snap.conn.QueryContext(ctx, "SELECT seq, time, kind, hash, event FROM audit ORDER BY id")
	if err != nil {
		return Verification{}, false, err
	}
	defer rows.Close()
	var liveSeg segCheck
	for rows.Next() {
		var seq int64
		var timeStr, kind, hash, raw string
		if err := rows.Scan(&seq, &timeStr, &kind, &hash, &raw); err != nil {
			return Verification{}, false, err
		}
		if !liveSeg.nextRow(seq, timeStr, kind, hash, []byte(raw)) {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return Verification{}, false, err
	}

	segs := make([]segCheck, 0, len(archSegs)+1)
	segs = append(segs, archSegs...)
	segs = append(segs, liveSeg)
	return stitchSegments(segs, len(archives)), false, nil
}

// stitchSegments validates segment breaks, cross-segment linkage,
// per-kind ThroughSeq monotonicity, and chain origin.
func stitchSegments(segs []segCheck, archiveCount int) Verification {
	if len(segs) == 0 {
		return Verification{}
	}
	var (
		totalEntries      int
		archivedEntries   int
		maxRotatedThrough int64
		maxPrunedThrough  int64
		prunedAnchors     = map[int64]string{}
	)
	for i, s := range segs {
		if s.broken != 0 {
			return Verification{Entries: totalEntries + s.entries, Broken: s.broken, Reason: s.reason}
		}
		if s.entries == 0 {
			continue
		}
		if i > 0 {
			prev := segs[i-1]
			if s.firstPrev != prev.lastHash {
				return Verification{
					Entries: totalEntries,
					Broken:  s.firstSeq,
					Reason:  "an entry before this one was removed, changed or inserted",
				}
			}
			if s.firstSeq != prev.lastSeq+1 {
				return Verification{
					Entries: totalEntries,
					Broken:  s.firstSeq,
					Reason:  fmt.Sprintf("entries %d to %d are missing", prev.lastSeq+1, s.firstSeq-1),
				}
			}
		}
		if s.firstRotatedThrough > 0 {
			if maxRotatedThrough > 0 && s.firstRotatedThrough <= maxRotatedThrough {
				return Verification{
					Entries: totalEntries,
					Broken:  s.firstRotatedSeq,
					Reason:  "the rotated sequence numbers are not strictly increasing",
				}
			}
			maxRotatedThrough = s.maxRotatedThrough
		}
		if s.firstPrunedThrough > 0 {
			if maxPrunedThrough > 0 && s.firstPrunedThrough <= maxPrunedThrough {
				return Verification{
					Entries: totalEntries,
					Broken:  s.firstPrunedSeq,
					Reason:  "the pruned sequence numbers are not strictly increasing",
				}
			}
			maxPrunedThrough = s.maxPrunedThrough
		}
		for k, v := range s.prunedAnchors {
			prunedAnchors[k] = v
		}
		totalEntries += s.entries
		if i < archiveCount {
			archivedEntries += s.entries
		}
	}
	if totalEntries == 0 {
		return Verification{}
	}

	first := segs[0]
	for _, s := range segs {
		if s.entries > 0 {
			first = s
			break
		}
	}
	if first.firstSeq == 1 && first.firstPrev == "" {
		return Verification{
			Entries:      totalEntries,
			Archived:     archivedEntries,
			ArchiveFiles: archiveCount,
			FirstSeq:     1,
		}
	}
	if first.firstSeq > 1 && prunedAnchors[first.firstSeq-1] != "" && prunedAnchors[first.firstSeq-1] == first.firstPrev {
		return Verification{
			Entries:       totalEntries,
			Archived:      archivedEntries,
			ArchiveFiles:  archiveCount,
			FirstSeq:      first.firstSeq,
			PrunedThrough: first.firstSeq - 1,
		}
	}
	return Verification{
		Entries: totalEntries,
		Broken:  first.firstSeq,
		Reason:  fmt.Sprintf("the log starts at entry %d: the entries before it were removed", first.firstSeq),
	}
}

// Export writes the whole retained log (committed archives oldest-first,
// then live SQLite rows), one JSON entry per line.
func (l *Log) Export(w io.Writer) error {
	if l == nil {
		return nil
	}
	l.closeMu.RLock()
	defer l.closeMu.RUnlock()
	if l.dbClosed {
		return ErrClosed
	}
	if err := l.flushPending(true); err != nil {
		return err
	}
	ctx := l.readCtx()
	var err error
	for range snapshotRetryMax {
		var retry bool
		retry, err = l.exportOnce(ctx, w)
		if !retry {
			return err
		}
	}
	if err != nil {
		return err
	}
	return errors.New("the audit log was rotated or pruned concurrently during export; try again")
}

func (l *Log) exportOnce(ctx context.Context, w io.Writer) (retry bool, err error) {
	snap, err := l.openReadSnapshot(ctx)
	if err != nil {
		return false, err
	}
	defer snap.close()

	if !snap.hasLive {
		return false, nil
	}
	allArchives, err := listArchives(l.archiveDir)
	if err != nil {
		return false, err
	}
	if stale, err := l.snapshotStale(ctx, snap); err != nil {
		return false, err
	} else if stale {
		return true, nil
	}
	archives := filterCommittedArchives(allArchives, snap.firstLiveSeq, snap.maxPrunedThrough)

	bw := bufio.NewWriter(w)
	wroteAny := false
	for _, a := range archives {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		err := l.readArchive(a.path, func(line []byte) (bool, error) {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			if _, werr := bw.Write(line); werr != nil {
				return false, werr
			}
			if werr := bw.WriteByte('\n'); werr != nil {
				return false, werr
			}
			wroteAny = true
			return true, nil
		})
		if err != nil {
			if errors.Is(err, os.ErrNotExist) && !wroteAny {
				return true, err
			}
			return false, err
		}
	}

	rows, err := snap.conn.QueryContext(ctx, "SELECT event FROM audit ORDER BY id")
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return false, err
		}
		if _, err := bw.WriteString(data); err != nil {
			return false, err
		}
		if err := bw.WriteByte('\n'); err != nil {
			return false, err
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	return false, bw.Flush()
}
