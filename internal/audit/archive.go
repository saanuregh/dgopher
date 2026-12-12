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

// readArchiveLines streams each JSON line from a gzipped archive using
// bufio.Reader (no 64 KB scanner cap). Returning cont=false stops early.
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
	br := bufio.NewReaderSize(gz, 64*1024)
	for {
		line, rerr := br.ReadBytes('\n')
		if rerr != nil && rerr != io.EOF {
			return rerr
		}
		if rerr == io.EOF && len(line) == 0 {
			break
		}
		cont, ferr := fn(trimLineEnd(line))
		if ferr != nil {
			return ferr
		}
		if !cont {
			return nil
		}
		if rerr == io.EOF {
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
