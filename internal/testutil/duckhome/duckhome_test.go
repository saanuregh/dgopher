package duckhome

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLockInstallHelper(t *testing.T) {
	dir := os.Getenv("DUCKHOME_LOCK_HELPER_DIR")
	if dir == "" {
		return
	}
	fmt.Println("ready")
	unlock, err := lockInstall(dir)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("acquired")
	unlock()
}

func TestLockInstallSerializesProcesses(t *testing.T) {
	cache := t.TempDir()
	unlock, err := lockInstall(cache)
	if err != nil {
		t.Fatal(err)
	}
	released := false
	defer func() {
		if !released {
			unlock()
		}
	}()

	cmd := exec.Command(os.Args[0], "-test.run=^TestLockInstallHelper$")
	cmd.Env = append(os.Environ(), "DUCKHOME_LOCK_HELPER_DIR="+cache)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
	}()

	lines := make(chan string, 4)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()

	waitLine := func(want string, timeout time.Duration) {
		t.Helper()
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		for {
			select {
			case line, ok := <-lines:
				if !ok {
					t.Fatalf("helper exited before printing %q", want)
				}
				if line == want {
					return
				}
			case <-timer.C:
				t.Fatalf("timed out waiting for helper to print %q", want)
			}
		}
	}

	waitLine("ready", 10*time.Second)

	// While we hold install.lock, the child process must stay blocked.
	select {
	case line, ok := <-lines:
		if !ok {
			t.Fatal("helper exited while lock was held")
		}
		if line == "acquired" {
			t.Fatal("helper acquired install.lock while parent still held it")
		}
	case <-time.After(150 * time.Millisecond):
	}

	unlock()
	released = true

	waitLine("acquired", 10*time.Second)
	if err := cmd.Wait(); err != nil {
		t.Fatalf("helper failed: %v", err)
	}

	// install.lock must remain on disk so concurrent processes lock the same inode.
	if _, err := os.Stat(filepath.Join(cache, "install.lock")); err != nil {
		t.Fatalf("install.lock missing after unlock: %v", err)
	}
}

var sampleTreeFiles = map[string]string{
	"top.txt":                       "top-level",
	"v1.0/linux_amd64/httpfs.ext":   "binary-payload",
	"v1.0/linux_amd64/httpfs.info":  `{"name":"httpfs"}`,
	"v1.0/nested/deep/extension.so": "deep-data",
}

func makeSampleTree(t *testing.T) string {
	t.Helper()
	src := filepath.Join(t.TempDir(), "src")
	for rel, content := range sampleTreeFiles {
		p := filepath.Join(src, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(src, "empty-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	return src
}

func assertTreeMatches(t *testing.T, src, dst string, wantHardLink bool) {
	t.Helper()
	for rel, want := range sampleTreeFiles {
		sp := filepath.Join(src, filepath.FromSlash(rel))
		dp := filepath.Join(dst, filepath.FromSlash(rel))
		gotBytes, err := os.ReadFile(dp)
		if err != nil {
			t.Fatalf("missing copied file %s: %v", rel, err)
		}
		if string(gotBytes) != want {
			t.Errorf("%s: got %q, want %q", rel, gotBytes, want)
		}
		si, err := os.Stat(sp)
		if err != nil {
			t.Fatal(err)
		}
		di, err := os.Stat(dp)
		if err != nil {
			t.Fatal(err)
		}
		if got := os.SameFile(si, di); got != wantHardLink {
			t.Errorf("%s: SameFile=%v, want %v", rel, got, wantHardLink)
		}
	}
	info, err := os.Stat(filepath.Join(dst, "empty-dir"))
	if err != nil || !info.IsDir() {
		t.Errorf("empty-dir missing or not a dir: info=%v err=%v", info, err)
	}
}

func TestLinkOrCopyDirHardLinks(t *testing.T) {
	src := makeSampleTree(t)
	dst := filepath.Join(t.TempDir(), "extensions")
	if err := linkOrCopyDir(src, dst); err != nil {
		t.Fatal(err)
	}
	assertTreeMatches(t, src, dst, true)
}

func TestLinkOrCopyDirCopyFallback(t *testing.T) {
	src := makeSampleTree(t)
	dst := filepath.Join(t.TempDir(), "extensions")
	failLink := func(string, string) error {
		return errors.New("cross-device link")
	}
	if err := linkOrCopyDirWith(src, dst, failLink); err != nil {
		t.Fatal(err)
	}
	assertTreeMatches(t, src, dst, false)
}

func TestLinkOrCopyDirCleansUpOnFailure(t *testing.T) {
	src := makeSampleTree(t)
	parent := t.TempDir()
	dst := filepath.Join(parent, "extensions")
	// Pre-populate dst as a non-empty directory so atomic rename fails.
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "existing"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := linkOrCopyDir(src, dst); err == nil {
		t.Fatal("expected error when dst already exists")
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("leftover temp dir after failed linkOrCopyDir: %s", e.Name())
		}
	}
}

func TestLinkOrCopyDirFollowsSymlinkedDirs(t *testing.T) {
	realSub := filepath.Join(t.TempDir(), "real-ext")
	if err := os.MkdirAll(realSub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realSub, "httpfs.duckdb_extension"), []byte("ext-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	src := filepath.Join(t.TempDir(), "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realSub, filepath.Join(src, "v1.0")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	dst := filepath.Join(t.TempDir(), "dst")
	if err := linkOrCopyDir(src, dst); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dst, "v1.0", "httpfs.duckdb_extension"))
	if err != nil {
		t.Fatalf("symlinked directory content missing: %v", err)
	}
	if string(got) != "ext-bytes" {
		t.Fatalf("got %q, want %q", got, "ext-bytes")
	}

	// Top-level src itself being a symlink to a directory must also copy its contents.
	srcLink := filepath.Join(t.TempDir(), "src-link")
	if err := os.Symlink(realSub, srcLink); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	dstFromLink := filepath.Join(t.TempDir(), "dst-from-link")
	if err := linkOrCopyDir(srcLink, dstFromLink); err != nil {
		t.Fatal(err)
	}
	gotTop, err := os.ReadFile(filepath.Join(dstFromLink, "httpfs.duckdb_extension"))
	if err != nil {
		t.Fatalf("top-level symlinked src content missing: %v", err)
	}
	if string(gotTop) != "ext-bytes" {
		t.Fatalf("top-level symlinked src: got %q, want %q", gotTop, "ext-bytes")
	}
}
