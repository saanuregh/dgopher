package localdb

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"dgopher/internal/db"
)

const (
	dialTimeout   = 500 * time.Millisecond
	searchTimeout = 2 * time.Second
	// maxAnswer caps an engine's answer, so a broken one cannot fill memory.
	maxAnswer = 32 << 20
)

// remoteNetwork is an Endpoint that is not read: an engine on another
// computer, over SSH or TLS. Its Address is the variable that names it,
// for the note.
const remoteNetwork = "remote"

// All finds the databases the project folder's files describe and the
// running containers of the engines reach; dir "" reads containers only.
// The containers are read for at most two seconds.
func All(ctx context.Context, dir string, endpoints []Endpoint) Result {
	var f fileFinds
	if dir != "" {
		f = readFiles(dir)
	}
	found, notes := containers(ctx, endpoints)
	return Result{Found: merge(f.env, found, f.compose, f.examples), Notes: dedupe(append(f.notes, notes...))}
}

// Endpoints are the container engines of this computer to read.
func Endpoints() []Endpoint {
	home, _ := os.UserHomeDir()
	return endpoints(os.Getenv, home, runtime.GOOS)
}

// endpoints are the engines DOCKER_HOST and CONTAINER_HOST name, as the
// Docker CLI reads only those when set; else the current Docker context's
// and then the platform's usual sockets.
func endpoints(getenv func(string) string, home, goos string) []Endpoint {
	var out []Endpoint
	add := func(e Endpoint) {
		if !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	tls := getenv("DOCKER_TLS_VERIFY") != ""
	for _, key := range []string{"DOCKER_HOST", "CONTAINER_HOST"} {
		if host := getenv(key); host != "" {
			add(parseHost(key, host, tls))
		}
	}
	if len(out) > 0 {
		return out
	}
	if host := contextHost(getenv, home); host != "" {
		add(parseHost("The Docker context", host, false))
	}
	switch goos {
	case "windows":
		add(Endpoint{"npipe", `\\.\pipe\docker_engine`})
		add(Endpoint{"npipe", `\\.\pipe\podman-machine-default`})
	case "darwin":
		// A macOS path, written with its own separator whatever this OS's.
		add(Endpoint{"unix", home + "/.docker/run/docker.sock"})
		add(Endpoint{"unix", "/var/run/docker.sock"})
	default:
		add(Endpoint{"unix", "/var/run/docker.sock"})
		if run := getenv("XDG_RUNTIME_DIR"); run != "" {
			add(Endpoint{"unix", run + "/docker.sock"})
			add(Endpoint{"unix", run + "/podman/podman.sock"})
		}
	}
	return out
}

// parseHost reads a DOCKER_HOST value; source names it for a note.
func parseHost(source, host string, tls bool) Endpoint {
	remote := Endpoint{remoteNetwork, source}
	// A socket's path is taken as written: on Windows it holds a drive and
	// backslashes, which are no URL.
	if p, ok := strings.CutPrefix(host, "unix://"); ok {
		return Endpoint{"unix", p}
	}
	u, err := url.Parse(host)
	if err != nil {
		return remote
	}
	switch u.Scheme {
	case "npipe":
		return Endpoint{"npipe", strings.ReplaceAll(u.Path, "/", `\`)}
	case "tcp", "http":
		if tls || !db.IsLocalHost(u.Hostname()) {
			return remote
		}
		port := u.Port()
		if port == "" {
			port = "2375"
		}
		return Endpoint{"tcp", net.JoinHostPort(u.Hostname(), port)}
	}
	return remote
}

// contextHost is the engine address of the current Docker context, ""
// for the default context or none.
func contextHost(getenv func(string) string, home string) string {
	dir := getenv("DOCKER_CONFIG")
	if dir == "" {
		if home == "" {
			return ""
		}
		dir = filepath.Join(home, ".docker")
	}
	name := getenv("DOCKER_CONTEXT")
	if name == "" {
		var config struct{ CurrentContext string }
		if readJSON(filepath.Join(dir, "config.json"), &config) != nil {
			return ""
		}
		name = config.CurrentContext
	}
	if name == "" || name == "default" {
		return ""
	}
	sum := sha256.Sum256([]byte(name))
	var meta struct {
		Endpoints struct{ Docker struct{ Host string } }
	}
	if readJSON(filepath.Join(dir, "contexts", "meta", hex.EncodeToString(sum[:]), "meta.json"), &meta) != nil {
		return ""
	}
	return meta.Endpoints.Docker.Host
}

func readJSON(path string, into any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, into)
}

// stream is a connection to an engine: a socket, or a named pipe's file.
type stream interface {
	io.ReadWriteCloser
	SetDeadline(time.Time) error
}

// errUnsupported is a network this platform cannot dial, skipped silently.
var errUnsupported = errors.New("unsupported network")

// containers reads every engine at once, keeping each container once.
func containers(ctx context.Context, endpoints []Endpoint) ([]Found, []string) {
	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	results := make([]engineFinds, len(endpoints))
	var wg sync.WaitGroup
	for i, e := range endpoints {
		wg.Go(func() { results[i] = readEngine(ctx, e) })
	}
	wg.Wait()
	var found []Found
	var notes []string
	seen := map[string]bool{}
	for _, r := range results {
		for _, c := range r.containers {
			if !seen[c.id] {
				seen[c.id] = true
				found = append(found, c.found)
			}
		}
		if r.note != "" {
			notes = append(notes, r.note)
		}
	}
	return found, notes
}

type engineFinds struct {
	containers []foundContainer
	note       string
}

type foundContainer struct {
	id    string
	found Found
}

// readEngine lists the engine's running containers and inspects those of
// a known image. An engine that is not there is skipped silently.
func readEngine(ctx context.Context, e Endpoint) engineFinds {
	if e.Network == remoteNetwork {
		return engineFinds{note: e.Address + " names a container engine on another computer or over TLS, which is not read"}
	}
	var list []struct {
		ID    string `json:"Id"`
		Image string
	}
	if err := get(ctx, e, "/containers/json", &list); err != nil {
		return engineFinds{note: failure(e, err)}
	}
	var out engineFinds
	for _, c := range list {
		// After a pull moves its tag, the list names a container's image by
		// ID; inspect keeps the reference it was made from.
		if _, ok := db.ImageEngine(c.Image); !ok && !strings.HasPrefix(c.Image, "sha256:") {
			continue
		}
		var inspect containerInspect
		if err := get(ctx, e, "/containers/"+url.PathEscape(c.ID)+"/json", &inspect); err != nil {
			if note := failure(e, err); note != "" {
				out.note = note
			}
			continue
		}
		if f, ok := inspect.found(); ok {
			out.containers = append(out.containers, foundContainer{c.ID, f})
		}
	}
	return out
}

// failure is the note for an engine that could not be read, "" for one
// that is not there; it never holds the error's text.
func failure(e Endpoint, err error) string {
	var timeout interface{ Timeout() bool }
	var why string
	switch {
	case errors.Is(err, errUnsupported), errors.Is(err, fs.ErrNotExist), errors.Is(err, errConnRefused):
		return ""
	case errors.Is(err, fs.ErrPermission):
		why = "permission denied"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, os.ErrDeadlineExceeded),
		errors.As(err, &timeout) && timeout.Timeout():
		why = "it did not answer in time"
	default:
		why = "its answer could not be read"
	}
	return fmt.Sprintf("The container engine at %s was not read: %s", e.Address, why)
}

// get sends one GET over a connection of its own and decodes the answer.
func get(ctx context.Context, e Endpoint, path string, into any) error {
	conn, err := dial(ctx, e)
	if err != nil {
		return err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker"+path, nil)
	if err != nil {
		return err
	}
	req.Close = true
	if err := req.Write(conn); err != nil {
		return err
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", path, resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxAnswer)).Decode(into)
}

// containerInspect is the part of /containers/{id}/json read.
type containerInspect struct {
	Name   string
	Config struct {
		Image string
		Env   []string
	}
	NetworkSettings struct {
		Ports map[string][]struct {
			HostIP   string `json:"HostIp"`
			HostPort string
		}
	}
}

func (c *containerInspect) found() (Found, bool) {
	ctr := db.Container{Image: c.Config.Image, Env: map[string]string{}, Published: map[int]string{}}
	for _, kv := range c.Config.Env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			ctr.Env[k] = v
		}
	}
	for key, bindings := range c.NetworkSettings.Ports {
		p, proto, _ := strings.Cut(key, "/")
		inside, err := strconv.Atoi(p)
		if err != nil || proto != "tcp" && proto != "" || len(bindings) == 0 {
			continue
		}
		// An IPv4 binding first, as a server may listen only on it.
		b := bindings[0]
		for _, x := range bindings {
			if ip := net.ParseIP(x.HostIP); x.HostIP == "" || ip != nil && ip.To4() != nil {
				b = x
				break
			}
		}
		host := b.HostIP
		if ip := net.ParseIP(host); host == "" || ip != nil && (ip.IsUnspecified() || ip.IsLoopback()) {
			host = "localhost"
		}
		ctr.Published[inside] = net.JoinHostPort(host, b.HostPort)
	}
	cfg, ok := ctr.Config()
	// A server publishing no port is reached only from its own network.
	if !ok || cfg.Port == 0 {
		return Found{}, false
	}
	return Found{Config: cfg, Sources: []Source{{Kind: Container, Name: strings.TrimPrefix(c.Name, "/")}}}, true
}
