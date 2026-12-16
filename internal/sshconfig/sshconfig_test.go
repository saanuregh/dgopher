package sshconfig

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func setHome(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustResolve(t *testing.T, f *File, name string) Host {
	t.Helper()
	if err := f.Err(); err != nil {
		t.Fatalf("Err() = %v", err)
	}
	h, ok := f.Resolve(name)
	if !ok {
		t.Fatalf("Resolve(%q) not found", name)
	}
	return h
}

func aliasesOf(f *File) []string {
	var names []string
	for _, h := range f.Aliases() {
		names = append(names, h.Alias)
	}
	return names
}

func TestAliasesSkipsWildcards(t *testing.T) {
	f := Load(filepath.Join("testdata", "basic.conf"))
	if err := f.Err(); err != nil {
		t.Fatal(err)
	}
	want := []string{"db", "prod-db", "bastion"}
	if got := aliasesOf(f); !reflect.DeepEqual(got, want) {
		t.Fatalf("aliases = %v, want %v", got, want)
	}
	if _, ok := f.Resolve("web1"); ok {
		t.Fatal("a name matched only by a pattern must not resolve")
	}
}

func TestResolveHostNamePortUser(t *testing.T) {
	f := Load(filepath.Join("testdata", "basic.conf"))
	h := mustResolve(t, f, "db")
	if h.HostName != "10.0.0.5" || h.Port != 2222 || h.User != "defaultuser" {
		t.Fatalf("db = %+v", h)
	}
	b := mustResolve(t, f, "bastion")
	if b.HostName != "bastion.example.com" || b.Port != 2200 || b.User != "jump" {
		t.Fatalf("bastion = %+v", b)
	}
}

func TestResolveTokens(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	keys := filepath.Join(home, "keys")
	writeFile(t, filepath.Join(keys, "server.example.com-deploy-2201-x%"), "key")
	writeFile(t, filepath.Join(home, ".ssh", "id_tilde"), "key")
	conf := filepath.Join(home, ".ssh", "config")
	writeFile(t, conf, `Host tok
    HostName server.example.com
    User deploy
    Port 2201
    IdentityFile ~/.ssh/missing_key
    IdentityFile %d/keys/%h-%r-%p-x%%
    IdentityFile ~/.ssh/id_tilde

Host tilde
    IdentityFile ~/.ssh/id_tilde

Host local
    IdentityFile %d/keys/%u-%h
`)
	f := Load(conf)
	h := mustResolve(t, f, "tok")
	if want := filepath.Join(keys, "server.example.com-deploy-2201-x%"); h.IdentityFile != want {
		t.Fatalf("IdentityFile = %q, want %q", h.IdentityFile, want)
	}
	if h := mustResolve(t, f, "tilde"); h.IdentityFile != filepath.Join(home, ".ssh", "id_tilde") {
		t.Fatalf("tilde IdentityFile = %q", h.IdentityFile)
	}
	if h := mustResolve(t, f, "tilde"); h.HostName != "tilde" {
		t.Fatalf("HostName defaults to the alias, got %q", h.HostName)
	}
	writeFile(t, filepath.Join(keys, localUser()+"-local"), "key")
	if h := mustResolve(t, f, "local"); h.IdentityFile != filepath.Join(keys, localUser()+"-local") {
		t.Fatalf("%%u IdentityFile = %q", h.IdentityFile)
	}
}

func TestResolveInclude(t *testing.T) {
	dir := t.TempDir()
	setHome(t, dir)
	inc := filepath.Join(dir, "included.conf")
	writeFile(t, inc, `Host inc-host
    HostName inc.example.com
    User incuser

Host *
    Port 2022
`)
	conf := filepath.Join(dir, "config")
	writeFile(t, conf, "Include "+inc+"\n\nHost main\n    HostName main.example.com\n")
	f := Load(conf)
	if got, want := aliasesOf(f), []string{"inc-host", "main"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("aliases = %v, want %v", got, want)
	}
	h := mustResolve(t, f, "inc-host")
	if h.HostName != "inc.example.com" || h.User != "incuser" || h.Port != 2022 {
		t.Fatalf("inc-host = %+v", h)
	}
	if h := mustResolve(t, f, "main"); h.Port != 2022 {
		t.Fatalf("main takes the included Host * port, got %+v", h)
	}
}

func TestResolveProxyJumpChain(t *testing.T) {
	f := Load(filepath.Join("testdata", "jump.conf"))
	h := mustResolve(t, f, "target")
	want := []string{"jump@bastion.example.com:2200", "other@hop2.example.com:2022"}
	if !reflect.DeepEqual(h.Jumps, want) {
		t.Fatalf("Jumps = %v, want %v", h.Jumps, want)
	}
	if h := mustResolve(t, f, "direct"); h.Jumps != nil {
		t.Fatalf("ProxyJump none gives no jumps, got %v", h.Jumps)
	}
}

func TestProxyCommandMarked(t *testing.T) {
	f := Load(filepath.Join("testdata", "jump.conf"))
	if !mustResolve(t, f, "proxied").ProxyCommand {
		t.Fatal("proxied must be marked")
	}
	if mustResolve(t, f, "target").ProxyCommand {
		t.Fatal("target must not be marked")
	}
}

func TestMatchExecSkipped(t *testing.T) {
	f := Load(filepath.Join("testdata", "matchexec.conf"))
	if err := f.Err(); err != nil {
		t.Fatalf("Err() = %v", err)
	}
	if !f.SkippedMatch() {
		t.Fatal("SkippedMatch() = false")
	}
	if got, want := aliasesOf(f), []string{"before", "after"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("aliases = %v, want %v", got, want)
	}
	if h := mustResolve(t, f, "after"); h.User != "afteruser" {
		t.Fatalf("after = %+v", h)
	}
	if Load(filepath.Join("testdata", "basic.conf")).SkippedMatch() {
		t.Fatal("basic.conf has no Match exec")
	}
}

func TestReloadOnModTime(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	conf := filepath.Join(home, ".ssh", "config")
	writeFile(t, conf, "Host a\n    HostName one.example.com\n")
	if h := mustResolve(t, Default(), "a"); h.HostName != "one.example.com" {
		t.Fatalf("first = %+v", h)
	}
	//lint:ignore SA4000 two calls must return the same cached pointer
	if Default() != Default() {
		t.Fatal("an unchanged file must not be read again")
	}
	writeFile(t, conf, "Host a\n    HostName two.example.com\n")
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(conf, later, later); err != nil {
		t.Fatal(err)
	}
	if h := mustResolve(t, Default(), "a"); h.HostName != "two.example.com" {
		t.Fatalf("after rewrite = %+v", h)
	}
}

func TestUnreadableFile(t *testing.T) {
	dir := t.TempDir()
	if f := Load(dir); f.Err() == nil || !f.Exists() {
		t.Fatalf("a directory: Err() = %v, Exists() = %v", f.Err(), f.Exists())
	}
	// A Match criterion the library does not know is skipped, not an error.
	f := Load(filepath.Join("testdata", "unknownmatch.conf"))
	if f.Err() != nil || !f.SkippedMatch() {
		t.Fatalf("Err() = %v, SkippedMatch() = %v", f.Err(), f.SkippedMatch())
	}
	if h, ok := f.Resolve("ok"); !ok || h.HostName != "ok.example.com" {
		t.Fatalf("ok = %+v, %v", h, ok)
	}
}

func TestMissingFile(t *testing.T) {
	f := Load(filepath.Join(t.TempDir(), "nope"))
	if f.Err() != nil || f.Exists() || len(f.Aliases()) != 0 {
		t.Fatalf("Err() = %v, Exists() = %v, aliases = %v", f.Err(), f.Exists(), f.Aliases())
	}
}

func TestResolveProxyJumpChainOfChains(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	text := "Host b1\n  HostName b1.example.com\n  User one\n\nHost b2\n  HostName b2.internal\n  User two\n  ProxyJump b1\n\nHost db\n  HostName db.internal\n  ProxyJump b2\n\nHost loop\n  ProxyJump loop2\n\nHost loop2\n  ProxyJump loop\n"
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	f := Load(path)
	h, ok := f.Resolve("db")
	if !ok || strings.Join(h.Jumps, ",") != "one@b1.example.com,two@b2.internal" {
		t.Errorf("jumps %q", h.Jumps)
	}
	if h, _ := f.Resolve("loop"); len(h.Jumps) > 2*maxJumpDepth {
		t.Errorf("a loop gave %d jumps", len(h.Jumps))
	}
}

// A file the library cannot read in full, for a Match criterion it does
// not know or one in an included file, still gives its aliases.
func TestUnreadableMatchSkipped(t *testing.T) {
	dir := t.TempDir()
	inc := filepath.Join(dir, "work.conf")
	writeFile(t, inc, "Match exec \"true\"\n  User nobody\n\nHost work\n  HostName work.example.com\n")
	conf := filepath.Join(dir, "config")
	writeFile(t, conf, "Include "+inc+"\n\nMatch final\n  User x\n\nMatch user git\n  User y\n\nHost bastion\n  HostName 10.0.4.7\n\nMatch host bastion\n  User deploy\n")
	f := Load(conf)
	if f.Err() != nil {
		t.Fatal(f.Err())
	}
	if !f.SkippedMatch() {
		t.Error("nothing skipped")
	}
	h, ok := f.Resolve("bastion")
	if !ok || h.HostName != "10.0.4.7" || h.User != "deploy" {
		t.Errorf("bastion %+v %v", h, ok)
	}
	if h, ok := f.Resolve("work"); !ok || h.HostName != "work.example.com" {
		t.Errorf("work %+v %v", h, ok)
	}
}

func TestJumpThroughProxyCommandMarked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	writeFile(t, path, "Host bastion\n  HostName 10.0.0.5\n  ProxyCommand aws ssm start-session --target %h\n\nHost db\n  HostName db.internal\n  ProxyJump bastion\n")
	if h, ok := Load(path).Resolve("db"); !ok || !h.ProxyCommand {
		t.Errorf("db %+v: its jump host needs ProxyCommand", h)
	}
}

func TestSSHConfigIncludeCapsAndHome(t *testing.T) {
	t.Run("Include respects overridden HOME", func(t *testing.T) {
		home := t.TempDir()
		setHome(t, home)
		writeFile(t, filepath.Join(home, ".ssh", "extra.conf"), "Host rel-inc\n  HostName rel.example.com\n")
		writeFile(t, filepath.Join(home, "tilde.conf"), "Host tilde-inc\n  HostName tilde.example.com\n")
		conf := filepath.Join(home, ".ssh", "config")
		writeFile(t, conf, "Include extra.conf\nInclude ~/tilde.conf\n")
		f := Load(conf)
		if h := mustResolve(t, f, "rel-inc"); h.HostName != "rel.example.com" {
			t.Fatalf("rel-inc = %+v", h)
		}
		if h := mustResolve(t, f, "tilde-inc"); h.HostName != "tilde.example.com" {
			t.Fatalf("tilde-inc = %+v", h)
		}
	})

	t.Run("file count cap", func(t *testing.T) {
		dir := t.TempDir()
		for i := 0; i < 70; i++ {
			name := fmt.Sprintf("h%02d", i)
			writeFile(t, filepath.Join(dir, "conf.d", name+".conf"),
				fmt.Sprintf("Host %s\n  HostName %s.example.com\n", name, name))
		}
		conf := filepath.Join(dir, "config")
		writeFile(t, conf, "Include "+filepath.Join(dir, "conf.d", "*.conf")+"\n")
		f := Load(conf)
		if err := f.Err(); err != nil {
			t.Fatal(err)
		}
		if got := len(f.Aliases()); got != 64 {
			t.Fatalf("loaded %d aliases, want 64", got)
		}
		mustResolve(t, f, "h00")
		mustResolve(t, f, "h63")
		if _, ok := f.Resolve("h64"); ok {
			t.Fatal("h64 should not be loaded past the 64-file cap")
		}
	})

	t.Run("byte size cap", func(t *testing.T) {
		dir := t.TempDir()
		line := "# " + strings.Repeat("a", 77) + "\n" // 80 bytes
		pad := strings.Repeat(line, 5120)             // 400 KiB
		for _, name := range []string{"a", "b", "c"} {
			writeFile(t, filepath.Join(dir, "big", name+".conf"),
				fmt.Sprintf("Host big-%s\n  HostName %s.example.com\n%s", name, name, pad))
		}
		hugePad := strings.Repeat(line, 13200) // > 1 MiB
		writeFile(t, filepath.Join(dir, "huge", "one.conf"), "Host too-big\n  HostName huge.example.com\n"+hugePad)
		conf := filepath.Join(dir, "config")
		writeFile(t, conf, "Include "+filepath.Join(dir, "big", "*.conf")+"\nInclude "+filepath.Join(dir, "huge", "one.conf")+"\n")
		f := Load(conf)
		if err := f.Err(); err != nil {
			t.Fatal(err)
		}
		mustResolve(t, f, "big-a")
		mustResolve(t, f, "big-b")
		if _, ok := f.Resolve("big-c"); ok {
			t.Fatal("big-c should be skipped once 1 MiB cap would be exceeded")
		}
		if _, ok := f.Resolve("too-big"); ok {
			t.Fatal("too-big (>1 MiB) should be skipped")
		}
	})

	t.Run("non-regular files skipped and rejected", func(t *testing.T) {
		dir := t.TempDir()
		// A directory matching an Include glob is skipped; regular files still load.
		if err := os.MkdirAll(filepath.Join(dir, "inc", "00-dir.conf"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, "inc", "01-ok.conf"), "Host ok-host\n  HostName ok.example.com\n")
		conf := filepath.Join(dir, "config")
		writeFile(t, conf, "Include "+filepath.Join(dir, "inc", "*.conf")+"\n")
		if h := mustResolve(t, Load(conf), "ok-host"); h.HostName != "ok.example.com" {
			t.Fatalf("ok-host = %+v", h)
		}

		if runtime.GOOS == "windows" {
			return
		}
		fifo := filepath.Join(dir, "inc", "00-pipe.conf")
		if out, err := exec.Command("mkfifo", fifo).CombinedOutput(); err != nil {
			t.Fatalf("mkfifo: %v: %s", err, out)
		}
		loadWithTimeout := func(path string) (*File, bool) {
			done := make(chan *File, 1)
			go func() { done <- Load(path) }()
			select {
			case f := <-done:
				return f, false
			case <-time.After(time.Second):
				// Unblock any reader stuck opening the FIFO.
				if w, err := os.OpenFile(fifo, os.O_WRONLY, 0); err == nil {
					_ = w.Close()
				}
				<-done
				return nil, true
			}
		}
		f, timedOut := loadWithTimeout(fifo)
		if timedOut {
			t.Fatal("Load blocked on FIFO")
		}
		if f.Err() == nil {
			t.Fatal("Load on FIFO should return an error")
		}
		f, timedOut = loadWithTimeout(conf)
		if timedOut {
			t.Fatal("Include blocked on FIFO")
		}
		if h := mustResolve(t, f, "ok-host"); h.HostName != "ok.example.com" {
			t.Fatalf("ok-host after FIFO include = %+v", h)
		}
	})
}
