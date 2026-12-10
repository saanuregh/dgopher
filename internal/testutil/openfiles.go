package testutil

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Main runs a package's tests, then fails them if a file in a test's
// temporary folder is still open: Windows cannot remove such a folder, so
// the test fails there at cleanup, while Linux removes it and passes.
// Call it from TestMain as os.Exit(testutil.Main(m)).
func Main(m *testing.M) int {
	code := m.Run()
	if runtime.GOOS != "linux" {
		return code
	}
	var open []string
	// Some files close asynchronously, as a pool's connections do.
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		open = openTestFiles()
		if len(open) == 0 || time.Now().After(deadline) {
			break
		}
	}
	if len(open) == 0 {
		return code
	}
	fmt.Fprintln(os.Stderr, "files left open in tests' temporary folders:")
	for _, f := range open {
		fmt.Fprintln(os.Stderr, "\t"+f)
	}
	return 1
}

// testFolder matches t.TempDir's folder below the temporary directory,
// <TestName><digits>/.
var testFolder = regexp.MustCompile(`^Test[^/]*\d+/`)

// openTestFiles lists the regular files this process holds open inside a
// test's temporary folder, from /proc/self/fd.
func openTestFiles() []string {
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return nil
	}
	tmp := os.Getenv("GOTMPDIR") // where t.TempDir makes its folders
	if tmp == "" {
		tmp = os.TempDir()
	}
	tmp = filepath.Clean(tmp) + "/"
	var open []string
	for _, fd := range fds {
		target, err := os.Readlink(filepath.Join("/proc/self/fd", fd.Name()))
		if err != nil {
			continue
		}
		rest, ok := strings.CutPrefix(target, tmp)
		if !ok || !testFolder.MatchString(rest) {
			continue
		}
		if fi, err := os.Stat(filepath.Join("/proc/self/fd", fd.Name())); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		open = append(open, target)
	}
	return open
}

// StillOpen says, on Windows, that a file is still open 2 s after the
// test closed what opened it, with the goroutines then in database/sql
// or the SQLite driver, which say whether this process holds it: Windows
// cannot remove an open file, so the test's folder would not be removed
// either. It is "" elsewhere, and for a file released or missing.
func StillOpen(path string) string {
	if runtime.GOOS != "windows" {
		return ""
	}
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	var err error
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if err = os.Rename(path, path+".moved"); err == nil {
			os.Rename(path+".moved", path)
			return ""
		}
	}
	return fmt.Sprintf("%s still open 2 s after the test closed it: %v\n%s", path, err, sqlGoroutines())
}

// sqlGoroutines are the stacks of the goroutines in database/sql or the
// SQLite driver.
func sqlGoroutines() string {
	buf := make([]byte, 1<<22)
	buf = buf[:runtime.Stack(buf, true)]
	var out []string
	for g := range strings.SplitSeq(string(buf), "\n\n") {
		if strings.Contains(g, "database/sql") || strings.Contains(g, "modernc.org/sqlite") {
			out = append(out, g)
		}
	}
	if len(out) == 0 {
		return "no goroutine in database/sql: another process holds it"
	}
	return strings.Join(out, "\n\n")
}
