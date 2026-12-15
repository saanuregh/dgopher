package audit

import (
	"bufio"
	"cmp"
	"compress/gzip"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	archivePrefix        = "audit-"
	archiveSuffix        = ".jsonl.gz"
	orphanTempAge        = time.Hour
	readBackfillArchives = 5
)

// Bounds on reading a gzipped archive so a crafted or corrupted archive
// cannot exhaust memory. Variables for tests.
var (
	maxArchiveBytes     int64 = 256 << 20
	maxArchiveLineBytes       = 4 << 20
)

// archiveFile describes one compressed archive segment in .dgopher/audit/.
type archiveFile struct {
	path    string
	name    string
	fromSeq int64
	toSeq   int64
}

// parseArchiveName parses "audit-<from>-<to>.jsonl.gz".
func parseArchiveName(name string) (from, to int64, ok bool) {
	if !strings.HasPrefix(name, archivePrefix) || !strings.HasSuffix(name, archiveSuffix) {
		return 0, 0, false
	}
	mid := name[len(archivePrefix) : len(name)-len(archiveSuffix)]
	a, b, found := strings.Cut(mid, "-")
	if !found || len(a) == 0 || len(b) == 0 || !allDigits(a) || !allDigits(b) {
		return 0, 0, false
	}
	from, err1 := strconv.ParseInt(a, 10, 64)
	to, err2 := strconv.ParseInt(b, 10, 64)
	if err1 != nil || err2 != nil || from < 1 || to < from {
		return 0, 0, false
	}
	return from, to, true
}

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func archiveFileName(from, to int64) string {
	return fmt.Sprintf("%s%012d-%012d%s", archivePrefix, from, to, archiveSuffix)
}

// statArchiveDir rejects a symlink or non-directory at dir; a missing
// directory returns os.ErrNotExist.
func statArchiveDir(dir string) (fs.FileInfo, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if info.Mode().Type() != fs.ModeDir {
		return nil, fmt.Errorf("%s is a symbolic link or not a directory", dir)
	}
	return info, nil
}

// ensureArchiveDir creates dir with private permissions, refusing symlinks.
func ensureArchiveDir(dir string) error {
	info, err := statArchiveDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		info, err = statArchiveDir(dir)
	}
	if err != nil {
		return err
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// refuseNonRegular rejects symlinks and non-regular files, returning
// os.ErrNotExist unwrapped when the file does not exist.
func refuseNonRegular(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("refusing non-regular audit archive %s", filepath.Base(path))
	}
	return nil
}

// isCommittedArchive reports whether a is committed before firstLiveSeq
// and has not already been pruned through maxPrunedThrough.
func isCommittedArchive(a archiveFile, firstLiveSeq, maxPrunedThrough int64) bool {
	return a.toSeq < firstLiveSeq && a.toSeq > maxPrunedThrough
}

// listArchives returns the archive files in dir sorted oldest first.
func listArchives(dir string) ([]archiveFile, error) {
	if dir == "" {
		return nil, nil
	}
	if _, err := statArchiveDir(dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []archiveFile
	for _, de := range entries {
		from, to, ok := parseArchiveName(de.Name())
		if !ok {
			continue
		}
		out = append(out, archiveFile{
			path:    filepath.Join(dir, de.Name()),
			name:    de.Name(),
			fromSeq: from,
			toSeq:   to,
		})
	}
	slices.SortFunc(out, func(a, b archiveFile) int {
		return cmp.Or(cmp.Compare(a.fromSeq, b.fromSeq), cmp.Compare(a.toSeq, b.toSeq))
	})
	return out, nil
}

// limitedArchiveReader caps total decompressed bytes read from a gzip
// stream and returns a descriptive error if the stream produces more.
type limitedArchiveReader struct {
	r     io.Reader
	left  int64
	limit int64
	name  string
}

func (l *limitedArchiveReader) Read(p []byte) (int, error) {
	if l.left <= 0 {
		var probe [1]byte
		n, err := l.r.Read(probe[:])
		if n > 0 {
			return 0, fmt.Errorf("archive %s exceeds the %d-byte decompressed size limit", l.name, l.limit)
		}
		return 0, err
	}
	if int64(len(p)) > l.left {
		p = p[:l.left]
	}
	n, err := l.r.Read(p)
	l.left -= int64(n)
	return n, err
}

// readBoundedLine reads one line from br without exceeding maxLine bytes
// (excluding trailing \r/\n).
func readBoundedLine(br *bufio.Reader, maxLine int, name string) (line []byte, eof bool, err error) {
	tooLong := func() error {
		return fmt.Errorf("archive %s contains a line exceeding the %d-byte limit", name, maxLine)
	}
	var full []byte
	for {
		frag, rerr := br.ReadSlice('\n')
		if rerr == bufio.ErrBufferFull {
			if len(full)+len(frag) > maxLine+2 {
				return nil, false, tooLong()
			}
			full = append(full, frag...)
			continue
		}
		if rerr != nil && rerr != io.EOF {
			return nil, false, rerr
		}
		raw := frag
		if full != nil {
			if len(full)+len(frag) > maxLine+2 {
				return nil, false, tooLong()
			}
			raw = append(full, frag...)
		} else if rerr == io.EOF && len(frag) == 0 {
			return nil, true, nil
		}
		trimmed := trimLineEnd(raw)
		if len(trimmed) > maxLine {
			return nil, false, tooLong()
		}
		return trimmed, rerr == io.EOF, nil
	}
}

// readArchiveLines streams each JSON line from a gzipped archive, capped at
// maxArchiveBytes total decompressed bytes and maxArchiveLineBytes per line.
// Returning cont=false stops early.
func (l *Log) readArchive(path string, fn func(line []byte) (cont bool, err error)) error {
	l.archiveMu.RLock()
	defer l.archiveMu.RUnlock()
	return readArchiveLines(path, fn)
}

func (l *Log) removeArchive(path string) error {
	l.archiveMu.Lock()
	defer l.archiveMu.Unlock()
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func readArchiveLines(path string, fn func(line []byte) (cont bool, err error)) error {
	if err := refuseNonRegular(path); err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	name := filepath.Base(path)
	limitBytes := maxArchiveBytes
	limitLine := maxArchiveLineBytes
	lr := &limitedArchiveReader{r: gz, left: limitBytes, limit: limitBytes, name: name}
	bufSize := min(64*1024, max(16, limitLine+2))
	br := bufio.NewReaderSize(lr, bufSize)
	for {
		line, eof, rerr := readBoundedLine(br, limitLine, name)
		if rerr != nil {
			return rerr
		}
		if eof && line == nil {
			break
		}
		cont, ferr := fn(line)
		if ferr != nil {
			return ferr
		}
		if !cont {
			return nil
		}
		if eof {
			break
		}
	}
	return gz.Close()
}

func trimLineEnd(b []byte) []byte {
	if len(b) > 0 && b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
	}
	if len(b) > 0 && b[len(b)-1] == '\r' {
		b = b[:len(b)-1]
	}
	return b
}

// syncDir fsyncs a directory after an atomic rename on platforms that
// support it.
func syncDir(dir string) {
	if runtime.GOOS == "windows" {
		return
	}
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}

func cleanupOrphanTemps(dir string, now time.Time) {
	if dir == "" {
		return
	}
	if _, err := statArchiveDir(dir); err != nil {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, de := range entries {
		name := de.Name()
		if !strings.HasPrefix(name, "."+archivePrefix) || !strings.Contains(name, ".tmp-") {
			continue
		}
		p := filepath.Join(dir, name)
		info, err := os.Lstat(p)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if now.Sub(info.ModTime()) > orphanTempAge {
			_ = os.Remove(p)
		}
	}
}

func createArchiveTemp(dir string, firstSeq int64) (*os.File, string, error) {
	var b [6]byte
	_, _ = rand.Read(b[:])
	name := fmt.Sprintf(".%s%012d.tmp-%d-%s", archivePrefix, firstSeq, os.Getpid(), hex.EncodeToString(b[:]))
	path := filepath.Join(dir, name)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, "", err
	}
	if runtime.GOOS != "windows" {
		if err := f.Chmod(0o600); err != nil {
			_ = f.Close()
			_ = os.Remove(path)
			return nil, "", err
		}
	}
	return f, path, nil
}
