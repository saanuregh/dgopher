package main

import (
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fake is a system whose commands, files and installed programs are made up.
type fake struct {
	goos      string
	env       map[string]string
	installed []string
	outputs   map[string]string // "name arg…" → output; missing means the command fails
	files     map[string]string
	engine    string
	ran       []string
	failing   string // the run command that fails
}

func (f *fake) system() system {
	return system{
		goos:   f.goos,
		getenv: func(k string) string { return f.env[k] },
		lookPath: func(name string) (string, error) {
			if slices.Contains(f.installed, name) {
				return "/bin/" + name, nil
			}
			return "", errors.New("not found")
		},
		output: func(name string, args ...string) (string, error) {
			out, ok := f.outputs[strings.Join(append([]string{name}, args...), " ")]
			if !ok {
				return "", errors.New("exit status 1")
			}
			return out, nil
		},
		exists: func(name string) bool {
			_, ok := f.files[name]
			return ok
		},
		readFile: func(name string) ([]byte, error) {
			s, ok := f.files[name]
			if !ok {
				return nil, fs.ErrNotExist
			}
			return []byte(s), nil
		},
		engine: func() (string, error) {
			if f.engine == "" {
				return "", errors.New("no container engine found")
			}
			return f.engine, nil
		},
		run: func(env []string, name string, args ...string) error {
			cmd := strings.Join(append(append([]string{}, env...), append([]string{name}, args...)...), " ")
			f.ran = append(f.ran, cmd)
			if cmd == f.failing {
				return errors.New("exit status 1")
			}
			return nil
		},
	}
}

// gtkLib is where complete's GTK is, written as this OS writes paths.
var gtkLib = filepath.Join("/gtk/lib", "libgtk-4.so.1")

// complete is a Linux machine with everything doctor looks for.
func complete() *fake {
	return &fake{
		goos:      "linux",
		env:       map[string]string{"LD_LIBRARY_PATH": "/gtk/lib"},
		installed: []string{"gcc", "pg_dump", "rclone"},
		outputs: map[string]string{
			"go env GOVERSION":         "go1.27.4\n",
			"go env CC":                "gcc\n",
			"go mod edit -json":        "{}\n",
			"git hook list pre-commit": "dgopher-checks\n",
			"podman compose version":   "podman-compose version 1.6.0\npodman version 5.7.0\n",
			"pg_dump --version":        "pg_dump (PostgreSQL) 19.1\n",
			"rclone --version":         "rclone v1.76.0\n- os/version: nixos 27.05 (64 bit)\n",
			podmanSocket:               "/run/user/1000/podman/podman.sock\n",
		},
		files: map[string]string{
			"go.mod":       "module dgopher\n\ngo 1.27.4\n",
			"compose.yaml": "services:\n  postgres:\n    image: docker.io/library/postgres:19\n  timescaledb:\n    image: docker.io/timescale/timescaledb:latest-pg18\n",
			gtkLib:         "",
			podmanPolicy:   "",
		},
		engine: "podman",
	}
}

// results runs doctor and returns each check's status by name, and
// whether doctor passed.
func results(t *testing.T, f *fake) (map[string]string, bool) {
	t.Helper()
	got := map[string]string{}
	var b strings.Builder
	ok := doctor(f.system(), &b)
	for _, line := range strings.Split(b.String(), "\n") {
		status, rest, found := strings.Cut(line, "  ")
		if !found || strings.HasPrefix(line, " ") {
			continue
		}
		name, _, _ := strings.Cut(strings.TrimSpace(rest), ":")
		got[name] = strings.TrimSpace(status)
	}
	t.Log(b.String())
	return got, ok
}

// A machine with every tool passes with no warnings.
func TestDoctorPassesOnCompleteSystem(t *testing.T) {
	got, ok := results(t, complete())
	if !ok {
		t.Error("doctor failed")
	}
	for name, status := range got {
		if status != "ok" {
			t.Errorf("%s: %s", name, status)
		}
	}
	if len(got) != len(checks) {
		t.Errorf("%d results for %d checks: %v", len(got), len(checks), got)
	}
}

// Without a C compiler nothing builds, so doctor fails.
func TestDoctorFailsWithoutCompiler(t *testing.T) {
	f := complete()
	f.installed = []string{"pg_dump"}
	got, ok := results(t, f)
	if ok || got["C compiler"] != "FAIL" {
		t.Errorf("passed %v, C compiler %q", ok, got["C compiler"])
	}
}

// A Go older than go.mod's fails when Go will not download the newer one.
func TestDoctorFailsOnOldGo(t *testing.T) {
	f := complete()
	for _, have := range []string{"go1.26.9", "go1.27rc1"} {
		f.outputs["go env GOVERSION"] = have + "\n"
		got, ok := results(t, f)
		if ok || got["Go"] != "FAIL" {
			t.Errorf("%s: passed %v, Go %q", have, ok, got["Go"])
		}
	}
}

// podman-compose before 1.6.0 cannot wait for the servers to be ready.
func TestDoctorWarnsOnOldPodmanCompose(t *testing.T) {
	f := complete()
	f.outputs["podman compose version"] = "podman-compose version 1.5.0\n"
	got, ok := results(t, f)
	if !ok || got["Container engine"] != "warn" {
		t.Errorf("passed %v, engine %q", ok, got["Container engine"])
	}
}

// podmanSocket is the command line doctor asks Podman's socket with.
var podmanSocket = "podman " + strings.Join(podmanSocketQuery, " ")

// podmanPolicy is where complete's Podman keeps its image policy.
var podmanPolicy = filepath.Join("/etc/containers", "policy.json")

// Podman with no policy.json refuses to pull any image.
func TestDoctorWarnsOnPodmanWithoutPolicy(t *testing.T) {
	f := complete()
	delete(f.files, podmanPolicy)
	got, ok := results(t, f)
	if !ok || got["Container engine"] != "warn" {
		t.Errorf("passed %v, engine %q", ok, got["Container engine"])
	}
}

// Podman without subordinate IDs maps one user, which breaks images
// that switch users.
func TestDoctorWarnsOnPodmanWithoutSubuid(t *testing.T) {
	f := complete()
	f.outputs[podmanSocket] = "level=error msg=\"cannot find UID/GID for user sr: open /etc/subuid: no such file or directory\"\n/run/user/1000/podman/podman.sock\n"
	if got, _ := results(t, f); got["Container engine"] != "warn" {
		t.Errorf("engine %q", got["Container engine"])
	}
}

// podman compose through docker-compose needs Podman's API socket on Linux,
// but not on macOS where Podman runs inside a VM (podman machine).
func TestDoctorWarnsOnDockerComposeWithoutPodmanSocket(t *testing.T) {
	f := complete()
	f.outputs["podman compose version"] = ">>>> Executing external compose provider\nDocker Compose version v5.7.1\n"
	var out strings.Builder
	doctor(f.system(), &out)
	if !strings.Contains(out.String(), "systemctl --user enable --now podman.socket") {
		t.Errorf("linux without socket: missing systemctl hint:\n%s", out.String())
	}
	if got, _ := results(t, f); got["Container engine"] != "warn" {
		t.Errorf("linux without the socket: engine %q", got["Container engine"])
	}
	f.goos = "darwin"
	out.Reset()
	doctor(f.system(), &out)
	if strings.Contains(out.String(), "systemctl") {
		t.Errorf("darwin: unexpected systemctl hint:\n%s", out.String())
	}
	if got, _ := results(t, f); got["Container engine"] != "ok" {
		t.Errorf("darwin without host socket: engine %q", got["Container engine"])
	}
	f.goos = "linux"
	f.files["/run/user/1000/podman/podman.sock"] = ""
	if got, _ := results(t, f); got["Container engine"] != "ok" {
		t.Errorf("linux with the socket: engine %q", got["Container engine"])
	}
}

// Docker's compose is accepted as it is.
func TestDoctorAcceptsDockerCompose(t *testing.T) {
	f := complete()
	f.engine = "docker"
	f.outputs["docker compose version"] = "Docker Compose version v5.7.1\n"
	if got, _ := results(t, f); got["Container engine"] != "ok" {
		t.Errorf("engine %q", got["Container engine"])
	}
}

// A pg_dump of another major than the test server's warns.
func TestDoctorWarnsOnPgDumpMajorMismatch(t *testing.T) {
	f := complete()
	f.outputs["pg_dump --version"] = "pg_dump (PostgreSQL) 18.3\n"
	got, ok := results(t, f)
	if !ok || got["pg_dump"] != "warn" {
		t.Errorf("passed %v, pg_dump %q", ok, got["pg_dump"])
	}
}

// rclone is optional: present passes, missing warns without failing doctor.
func TestDoctorChecksRclone(t *testing.T) {
	f := complete()
	got, ok := results(t, f)
	if !ok || got["rclone"] != "ok" {
		t.Errorf("present: passed %v, rclone %q", ok, got["rclone"])
	}

	f.installed = slices.DeleteFunc(slices.Clone(f.installed), func(s string) bool { return s == "rclone" })
	got, ok = results(t, f)
	if !ok || got["rclone"] != "warn" {
		t.Errorf("missing: passed %v, rclone %q", ok, got["rclone"])
	}
}

// GTK is looked for only on Linux; macOS and Windows draw natively.
func TestDoctorChecksGTKOnlyOnLinux(t *testing.T) {
	f := complete()
	delete(f.files, gtkLib)
	got, ok := results(t, f)
	if ok || got["GTK 4"] != "FAIL" {
		t.Errorf("linux: passed %v, GTK %q", ok, got["GTK 4"])
	}
	f.goos = "darwin"
	got, ok = results(t, f)
	if !ok || got["GTK 4"] != "ok" {
		t.Errorf("darwin: passed %v, GTK %q", ok, got["GTK 4"])
	}
}

// GTK found through ldconfig's cache, as on most distributions, passes.
func TestDoctorFindsGTKThroughLdconfig(t *testing.T) {
	f := complete()
	delete(f.files, gtkLib)
	f.outputs["ldconfig -p"] = "\tlibgtk-4.so.1 (libc6,x86-64) => /lib/x86_64-linux-gnu/libgtk-4.so.1\n"
	if got, _ := results(t, f); got["GTK 4"] != "ok" {
		t.Errorf("GTK %q", got["GTK 4"])
	}
}

// A compiler path with spaces, as under Program Files, is found whole.
func TestDoctorFindsCompilerPathWithSpaces(t *testing.T) {
	f := complete()
	f.outputs["go env CC"] = "C:\\Program Files\\gcc.exe\n"
	f.installed = append(f.installed, "C:\\Program Files\\gcc.exe")
	if got, _ := results(t, f); got["C compiler"] != "ok" {
		t.Errorf("C compiler %q", got["C compiler"])
	}
}

// A flag after a service name would reach compose as a service; it is refused.
func TestServersRefusesFlagsAfterServices(t *testing.T) {
	f := complete()
	if err := servers(f.system(), []string{"up", "oracle", "--profile", "enterprise"}); err == nil {
		t.Error("no error")
	}
	if err := servers(f.system(), []string{"up", "--profile", "enterprise", "oracle"}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"podman compose --profile enterprise up -d --wait oracle"}; !slices.Equal(f.ran, want) {
		t.Errorf("ran %q, want %q", f.ran, want)
	}
}

func TestTestArgs(t *testing.T) {
	for _, c := range []struct {
		it, serialized bool
		extra          []string
		want           string
	}{
		{false, true, nil, "test -timeout 30m ./..."},
		{false, false, nil, "test -timeout 30m ./..."},
		{true, true, nil, "test -timeout 30m ./..."},
		{true, false, nil, "test -timeout 30m -p 1 ./..."},
		{false, true, []string{"./internal/sqltext", "-run", "TestSplit"}, "test -timeout 30m ./internal/sqltext -run TestSplit"},
	} {
		if got := strings.Join(testArgs(c.it, c.serialized, c.extra), " "); got != c.want {
			t.Errorf("it %v serialized %v %v: got %q, want %q", c.it, c.serialized, c.extra, got, c.want)
		}
	}
}

// --redis valkey runs the Redis tests against Valkey's servers.
func TestTestRedisValkey(t *testing.T) {
	f := complete()
	if err := test(f.system(), []string{"--it", "--redis", "valkey"}); err != nil {
		t.Fatal(err)
	}
	if len(f.ran) != 1 || !strings.HasPrefix(f.ran[0], "DGOPHER_IT=1 DGOPHER_REDIS=valkey go test ") {
		t.Fatalf("ran %q", f.ran)
	}
	if err := test(f.system(), []string{"--redis", "keydb"}); err == nil {
		t.Fatal("--redis keydb was accepted")
	}
}

func TestComposeArgs(t *testing.T) {
	for _, c := range []struct {
		profiles []string
		action   string
		services []string
		want     string
	}{
		{nil, "up", nil, "compose up -d --wait"},
		{[]string{"compat", "enterprise"}, "up", nil, "compose --profile compat --profile enterprise up -d --wait"},
		{[]string{"enterprise"}, "up", []string{"oracle"}, "compose --profile enterprise up -d --wait oracle"},
		{[]string{"compat"}, "down", nil, "compose --profile compat down"},
	} {
		if got := strings.Join(composeArgs(c.profiles, c.action, c.services), " "); got != c.want {
			t.Errorf("%v %s %v: got %q, want %q", c.profiles, c.action, c.services, got, c.want)
		}
	}
}

// check runs gofmt, local-replace check, vet, staticcheck, licenses, then the tests, and stops at unformatted files.
func TestCheckStopsAtUnformattedFiles(t *testing.T) {
	f := complete()
	f.outputs["go env GOROOT"] = "/go\n"
	gofmt := filepath.Join("/go", "bin", "gofmt") + " -l ."
	f.outputs[gofmt] = ""
	if err := check(f.system()); err != nil {
		t.Fatal(err)
	}
	if want := []string{"go vet ./...", "go tool mygo vet .", "go run " + staticcheck + " ./...", "go run ./tools/licenses -check", "go test -timeout 30m ./..."}; !slices.Equal(f.ran, want) {
		t.Errorf("ran %q, want %q", f.ran, want)
	}

	f.ran = nil
	f.outputs[gofmt] = "main.go\n"
	if err := check(f.system()); err == nil || !strings.Contains(err.Error(), "main.go") {
		t.Errorf("got %v, want an error naming main.go", err)
	}
	if len(f.ran) != 0 {
		t.Errorf("ran %q after gofmt failed", f.ran)
	}
}

// check rejects local replace directives in go.mod and allows versioned replaces.
func TestCheckRejectsLocalReplaces(t *testing.T) {
	f := complete()
	f.outputs["go env GOROOT"] = "/go\n"
	f.outputs[filepath.Join("/go", "bin", "gofmt")+" -l ."] = ""
	f.outputs["go mod edit -json"] = `{
		"Replace": [
			{"Old": {"Path": "github.com/egoist/mygo"}, "New": {"Path": "github.com/saanuregh/mygo", "Version": "v0.3.4"}}
		]
	}`
	if err := check(f.system()); err != nil {
		t.Fatalf("versioned replace rejected: %v", err)
	}

	f.ran = nil
	f.outputs["go mod edit -json"] = `{
		"Replace": [
			{"Old": {"Path": "github.com/egoist/mygo"}, "New": {"Path": "github.com/saanuregh/mygo", "Version": "v0.3.4"}},
			{"Old": {"Path": "example.com/local"}, "New": {"Path": "../local"}}
		]
	}`
	err := check(f.system())
	if err == nil || !strings.Contains(err.Error(), "example.com/local => ../local") {
		t.Fatalf("got %v, want error naming example.com/local => ../local", err)
	}
	if len(f.ran) != 0 {
		t.Errorf("ran %q after local replace check failed", f.ran)
	}
}

// A staticcheck finding stops check before licenses and the tests.
func TestCheckStopsAtStaticcheck(t *testing.T) {
	f := complete()
	f.outputs["go env GOROOT"] = "/go\n"
	f.outputs[filepath.Join("/go", "bin", "gofmt")+" -l ."] = ""
	f.failing = "go run " + staticcheck + " ./..."
	if err := check(f.system()); err == nil {
		t.Fatal("check passed with a staticcheck finding")
	}
	if want := []string{"go vet ./...", "go tool mygo vet .", f.failing}; !slices.Equal(f.ran, want) {
		t.Errorf("ran %q, want %q", f.ran, want)
	}
}

// A stale THIRD_PARTY_NOTICES.txt stops check before the tests.
func TestCheckStopsAtLicenses(t *testing.T) {
	f := complete()
	f.outputs["go env GOROOT"] = "/go\n"
	f.outputs[filepath.Join("/go", "bin", "gofmt")+" -l ."] = ""
	f.failing = "go run ./tools/licenses -check"
	if err := check(f.system()); err == nil {
		t.Fatal("check passed with a licenses failure")
	}
	if want := []string{"go vet ./...", "go tool mygo vet .", "go run " + staticcheck + " ./...", f.failing}; !slices.Equal(f.ran, want) {
		t.Errorf("ran %q, want %q", f.ran, want)
	}
}

// setup succeeds cleanly when Git 2.54+ lists dgopher-checks as a pre-commit hook.
func TestSetupRegistersGitHook(t *testing.T) {
	f := complete()
	var out strings.Builder
	if err := setup(f.system(), &out); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"go mod download",
		"git config hook.dgopher-checks.command test ! -e tools/githooks/pre-commit || tools/githooks/pre-commit",
		"git config hook.dgopher-checks.event pre-commit",
	}
	if !slices.Equal(f.ran, want) {
		t.Errorf("ran %q, want %q", f.ran, want)
	}
	if !strings.Contains(out.String(), "Registered tools/githooks/pre-commit") {
		t.Errorf("unexpected output:\n%s", out.String())
	}
}

// On Git < 2.54, setup removes the inert hook section, warns, does not touch core.hooksPath, and still runs doctor.
func TestSetupWarnsAndCleansUpOnOldGit(t *testing.T) {
	for _, tc := range []struct {
		name string
		prep func(*fake)
	}{
		{
			name: "git hook list fails",
			prep: func(f *fake) { delete(f.outputs, "git hook list pre-commit") },
		},
		{
			name: "git hook list omits dgopher-checks",
			prep: func(f *fake) { f.outputs["git hook list pre-commit"] = "other-hook\n" },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := complete()
			tc.prep(f)
			var out strings.Builder
			if err := setup(f.system(), &out); err != nil {
				t.Fatalf("setup failed: %v", err)
			}
			want := []string{
				"go mod download",
				"git config hook.dgopher-checks.command test ! -e tools/githooks/pre-commit || tools/githooks/pre-commit",
				"git config hook.dgopher-checks.event pre-commit",
				"git config --remove-section hook.dgopher-checks",
			}
			if !slices.Equal(f.ran, want) {
				t.Errorf("ran %q, want %q", f.ran, want)
			}
			for _, cmd := range f.ran {
				if strings.Contains(cmd, "core.hooksPath") {
					t.Errorf("setup modified core.hooksPath: %q", cmd)
				}
			}
			msg := out.String()
			if !strings.Contains(msg, "Git 2.54+") || !strings.Contains(msg, "go run ./tools/dev check") {
				t.Errorf("missing expected warning in output:\n%s", msg)
			}
			// Doctor must still have run.
			if !strings.Contains(msg, "C compiler:") {
				t.Errorf("doctor output missing after warning:\n%s", msg)
			}
		})
	}
}
