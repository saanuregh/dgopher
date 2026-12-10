package localdb

import (
	"dgopher/internal/testutil"

	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Endpoints are the engines DOCKER_HOST or CONTAINER_HOST name, else the
// Docker context's and the platform's usual sockets; a remote engine is
// kept only to say it is not read.
func TestEndpoints(t *testing.T) {
	contextHome := t.TempDir()
	writeContext(t, filepath.Join(contextHome, ".docker"), "colima", "unix:///home/me/.colima/default/docker.sock")
	configDir := t.TempDir()
	writeContext(t, configDir, "rootless", "unix:///run/user/1000/docker.sock")

	for _, c := range []struct {
		name string
		env  map[string]string
		home string
		goos string
		want []Endpoint
	}{
		{
			name: "DOCKER_HOST alone is read",
			env:  map[string]string{"DOCKER_HOST": "unix:///tmp/engine.sock", "XDG_RUNTIME_DIR": "/run/user/1000"},
			goos: "linux",
			want: []Endpoint{{"unix", "/tmp/engine.sock"}},
		},
		{
			name: "a Windows socket path is taken as written",
			env:  map[string]string{"DOCKER_HOST": `unix://C:\Users\me\docker.sock`},
			goos: "windows",
			want: []Endpoint{{"unix", `C:\Users\me\docker.sock`}},
		},
		{
			name: "CONTAINER_HOST and DOCKER_HOST, deduplicated",
			env:  map[string]string{"DOCKER_HOST": "unix:///tmp/a.sock", "CONTAINER_HOST": "unix:///tmp/a.sock"},
			goos: "linux",
			want: []Endpoint{{"unix", "/tmp/a.sock"}},
		},
		{
			name: "CONTAINER_HOST",
			env:  map[string]string{"CONTAINER_HOST": "unix:///run/user/1000/podman/podman.sock"},
			goos: "linux",
			want: []Endpoint{{"unix", "/run/user/1000/podman/podman.sock"}},
		},
		{
			name: "named pipe",
			env:  map[string]string{"DOCKER_HOST": "npipe:////./pipe/dockerDesktopLinuxEngine"},
			goos: "windows",
			want: []Endpoint{{"npipe", `\\.\pipe\dockerDesktopLinuxEngine`}},
		},
		{
			name: "local tcp",
			env:  map[string]string{"DOCKER_HOST": "tcp://127.0.0.1:2375"},
			goos: "linux",
			want: []Endpoint{{"tcp", "127.0.0.1:2375"}},
		},
		{
			name: "ssh, remote tcp and TLS are not read",
			env:  map[string]string{"DOCKER_HOST": "ssh://me@build.example.com", "CONTAINER_HOST": "tcp://10.0.0.5:2375"},
			goos: "linux",
			want: []Endpoint{{remoteNetwork, "DOCKER_HOST"}, {remoteNetwork, "CONTAINER_HOST"}},
		},
		{
			name: "TLS",
			env:  map[string]string{"DOCKER_HOST": "tcp://localhost:2376", "DOCKER_TLS_VERIFY": "1"},
			goos: "linux",
			want: []Endpoint{{remoteNetwork, "DOCKER_HOST"}},
		},
		{
			name: "linux defaults",
			env:  map[string]string{"XDG_RUNTIME_DIR": "/run/user/1000"},
			home: t.TempDir(),
			goos: "linux",
			want: []Endpoint{{"unix", "/var/run/docker.sock"}, {"unix", "/run/user/1000/docker.sock"}, {"unix", "/run/user/1000/podman/podman.sock"}},
		},
		{
			name: "darwin defaults",
			home: "/Users/me",
			goos: "darwin",
			want: []Endpoint{{"unix", "/Users/me/.docker/run/docker.sock"}, {"unix", "/var/run/docker.sock"}},
		},
		{
			name: "windows defaults",
			goos: "windows",
			want: []Endpoint{{"npipe", `\\.\pipe\docker_engine`}, {"npipe", `\\.\pipe\podman-machine-default`}},
		},
		{
			name: "current context from config.json, then defaults",
			home: contextHome,
			goos: "darwin",
			want: []Endpoint{{"unix", "/home/me/.colima/default/docker.sock"}, {"unix", contextHome + "/.docker/run/docker.sock"}, {"unix", "/var/run/docker.sock"}},
		},
		{
			name: "DOCKER_CONTEXT in DOCKER_CONFIG, deduplicated with a default",
			env:  map[string]string{"DOCKER_CONFIG": configDir, "DOCKER_CONTEXT": "rootless", "XDG_RUNTIME_DIR": "/run/user/1000"},
			home: contextHome,
			goos: "linux",
			want: []Endpoint{{"unix", "/run/user/1000/docker.sock"}, {"unix", "/var/run/docker.sock"}, {"unix", "/run/user/1000/podman/podman.sock"}},
		},
		{
			name: "default context",
			env:  map[string]string{"DOCKER_CONTEXT": "default"},
			home: contextHome,
			goos: "linux",
			want: []Endpoint{{"unix", "/var/run/docker.sock"}},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := endpoints(func(k string) string { return c.env[k] }, c.home, c.goos)
			if !slices.Equal(got, c.want) {
				t.Errorf("endpoints = %q, want %q", got, c.want)
			}
		})
	}
}

// writeContext writes a Docker context in the docker/cli layout, made
// current in config.json.
func writeContext(t *testing.T, configDir, name, host string) {
	t.Helper()
	sum := sha256.Sum256([]byte(name))
	meta := filepath.Join(configDir, "contexts", "meta", hex.EncodeToString(sum[:]))
	if err := os.MkdirAll(meta, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(meta, "meta.json"), `{"Name":"`+name+`","Metadata":{},"Endpoints":{"docker":{"Host":"`+host+`","SkipTLSVerify":false}}}`)
	write(t, filepath.Join(configDir, "config.json"), `{"auths":{},"currentContext":"`+name+`"}`)
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// fakeEngine serves testdata/docker as the Docker Engine API on a Unix
// socket in a temporary folder, recording each request.
type fakeEngine struct {
	Endpoint
	mu       sync.Mutex
	requests []string
}

func startEngine(t *testing.T, listing string) *fakeEngine {
	t.Helper()
	e := &fakeEngine{}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		e.requests = append(e.requests, r.Method+" "+r.URL.Path+" "+r.Host)
		e.mu.Unlock()
		var file string
		switch {
		case r.URL.Path == "/containers/json":
			file = listing
		case strings.HasPrefix(r.URL.Path, "/containers/") && strings.HasSuffix(r.URL.Path, "/json"):
			file = "inspect-" + strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/containers/"), "/json") + ".json"
		}
		data, err := os.ReadFile(filepath.Join("testdata", "docker", file))
		if file == "" || err != nil {
			http.Error(w, `{"message":"No such container"}`, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	})
	l := listen(t)
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	e.Endpoint = Endpoint{"unix", l.Addr().String()}
	return e
}

func listen(t *testing.T) net.Listener {
	t.Helper()
	l, err := net.Listen("unix", filepath.Join(testutil.SocketDir(t), "engine.sock"))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func (e *fakeEngine) seen() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.requests)
}

// Running containers of known images become rows named after the
// container; the engine is only read, and only known images inspected.
func TestContainers(t *testing.T) {
	const pg, redis = "8f2a6c1e9b0d4e7a3c5f1b2d6e8a0c4f7b9d1e3a5c7f9b2d4e6a8c0f1b3d5e7a", "1c3e5a7b9d0f2e4c6a8b0d2f4e6a8c0b1d3f5e7a9c1b3d5f7e9a0c2e4b6d8f0a"
	const moved, internal = "2b4d6f8a0c1e3a5c7e9b1d3f5a7c9e0b2d4f6a8c1e3b5d7f9a0c2e4b6d8f0a1c", "9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c2d1e0f9a8b"
	wantRows := []string{
		"shop-db-1 postgres localhost:15432 shop:containerpw/shop [container: shop-db-1]",
		"cache redis localhost:6380 :/ [container: cache]",
		// Listed by image ID after a pull moved its tag; inspect names it.
		"shop-mysql-1 mysql localhost:13306 root:rootpw/ [container: shop-mysql-1]",
		// app-db-1 publishes no port: reached only from its own network,
		// it is not offered.
	}

	t.Run("running", func(t *testing.T) {
		e := startEngine(t, "containers.json")
		r := All(context.Background(), "", []Endpoint{e.Endpoint})
		if got := describeAll(r); !slices.Equal(got, wantRows) || len(r.Notes) > 0 {
			t.Errorf("rows = %q, notes %q; want %q", got, r.Notes, wantRows)
		}
		want := []string{"GET /containers/json docker", "GET /containers/" + pg + "/json docker", "GET /containers/" + redis + "/json docker",
			"GET /containers/" + moved + "/json docker", "GET /containers/" + internal + "/json docker"}
		if got := e.seen(); !slices.Equal(got, want) {
			t.Errorf("requests = %q, want %q", got, want)
		}
	})

	t.Run("deduplicated across engines", func(t *testing.T) {
		a, b := startEngine(t, "containers.json"), startEngine(t, "containers.json")
		r := All(context.Background(), "", []Endpoint{a.Endpoint, b.Endpoint})
		if got := describeAll(r); !slices.Equal(got, wantRows) {
			t.Errorf("rows = %q, want %q", got, wantRows)
		}
	})

	t.Run("none running", func(t *testing.T) {
		e := startEngine(t, "empty.json")
		r := All(context.Background(), "", []Endpoint{e.Endpoint})
		if len(r.Found) > 0 || len(r.Notes) > 0 {
			t.Errorf("got %q, notes %q", describeAll(r), r.Notes)
		}
	})

	t.Run("missing socket and refused port are silent", func(t *testing.T) {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		closed := l.Addr().String()
		_ = l.Close()
		r := All(context.Background(), "", []Endpoint{{"unix", filepath.Join(testutil.SocketDir(t), "none.sock")}, {"tcp", closed}})
		if len(r.Found) > 0 || len(r.Notes) > 0 {
			t.Errorf("got %q, notes %q", describeAll(r), r.Notes)
		}
	})

	t.Run("remote engine gets a note without its address", func(t *testing.T) {
		r := All(context.Background(), "", endpoints(func(k string) string {
			return map[string]string{"DOCKER_HOST": "ssh://me:secret@build.example.com"}[k]
		}, "", "linux"))
		if len(r.Notes) != 1 || strings.Contains(r.Notes[0], "example") || strings.Contains(r.Notes[0], "secret") {
			t.Errorf("notes = %q", r.Notes)
		}
	})

	t.Run("an engine that never answers times out", func(t *testing.T) {
		l := listen(t)
		var conns []net.Conn
		var mu sync.Mutex
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				mu.Lock()
				conns = append(conns, c)
				mu.Unlock()
			}
		}()
		t.Cleanup(func() {
			_ = l.Close()
			mu.Lock()
			defer mu.Unlock()
			for _, c := range conns {
				_ = c.Close()
			}
		})
		start := time.Now()
		r := All(context.Background(), "", []Endpoint{{"unix", l.Addr().String()}})
		if took := time.Since(start); took > 3*time.Second {
			t.Errorf("took %v", took)
		}
		if len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "did not answer") {
			t.Errorf("notes = %q", r.Notes)
		}
	})

	t.Run("merged with the project's .env", func(t *testing.T) {
		e := startEngine(t, "containers.json")
		dir := t.TempDir()
		write(t, filepath.Join(dir, ".env"), "DATABASE_URL=postgres://app:envpw@localhost:15432/shop\n")
		r := All(context.Background(), dir, []Endpoint{e.Endpoint})
		want := []string{
			"shop-db-1 postgres localhost:15432 app:envpw/shop [.env: DATABASE_URL; container: shop-db-1]",
			wantRows[1], wantRows[2],
		}
		if got := describeAll(r); !slices.Equal(got, want) || len(r.Notes) > 0 {
			t.Errorf("rows = %q, notes %q; want %q", got, r.Notes, want)
		}
	})
}
