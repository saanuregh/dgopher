// Package localdb finds the databases a project's files and this
// computer's containers describe: services of a compose file, URLs in
// .env files and running Docker or Podman containers. It only reads; what
// it finds is offered, never saved.
package localdb

import (
	"net"
	"slices"
	"strconv"
	"strings"

	"dgopher/internal/db"
)

// SourceKind is the kind of place a database was found in.
type SourceKind int

const (
	Compose SourceKind = iota
	EnvFile
	Container
)

// Source is one place a database was found in.
type Source struct {
	Kind SourceKind
	// File is the file's name relative to the project folder: the
	// compose file, or the .env file; "" for a container.
	File string
	// Name is the compose service, the .env key or the container.
	Name string
}

// String is the source as the app shows it: "compose: db",
// ".env: DATABASE_URL", "container: shop-db-1".
func (s Source) String() string {
	switch s.Kind {
	case Compose:
		return "compose: " + s.Name
	case EnvFile:
		return s.File + ": " + s.Name
	case Container:
		return "container: " + s.Name
	}
	return s.Name
}

// Found is one database server, with the connection to it.
type Found struct {
	// Config has no ID, and leaves Env for the connection sheet to set.
	Config db.Config
	// Sources are every place the server was found, best first; Config's
	// login came from the first that names one.
	Sources []Source
}

// Result is what a search found, servers on this computer first.
type Result struct {
	Found []Found
	// Notes say what was seen but cannot be offered. A note never holds a
	// value from a file: no password, no URL.
	Notes []string
}

// Endpoint is a container engine's API: Network "unix", "npipe" or "tcp";
// "remote" stands for one named by Address (an environment variable) that
// is not on this computer, which is not read but noted.
type Endpoint struct{ Network, Address string }

// Files finds the databases the project folder's compose file and .env
// files describe. It reads only the folder's top level.
func Files(dir string) Result {
	f := readFiles(dir)
	return Result{Found: merge(f.env, f.compose, f.examples), Notes: f.notes}
}

// fileFinds are the rows of a project's files, by rank.
type fileFinds struct {
	// env are the .env files' URLs, examples the example files'.
	env, compose, examples []Found
	notes                  []string
}

func readFiles(dir string) fileFinds {
	var f fileFinds
	file, services, notes := readCompose(dir)
	f.notes = append(f.notes, notes...)
	f.compose, notes = composeFinds(file, services)
	f.notes = append(f.notes, notes...)
	f.env, f.examples, notes = envFinds(dir, services)
	f.notes = append(f.notes, notes...)
	f.notes = dedupe(f.notes)
	return f
}

func dedupe(notes []string) []string {
	var out []string
	for _, n := range notes {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// merge makes one row per server of finds given best first: a row's
// login comes whole from its first source naming a user or a password,
// its database and TLS from the first naming one, and a flavor's engine
// wins over its base's. A row is named after its compose service or
// container when it has one. Rows on this computer come first.
func merge(groups ...[]Found) []Found {
	var rows []Found
	for _, g := range groups {
		for _, f := range g {
			i := slices.IndexFunc(rows, func(r Found) bool { return Same(&r.Config, &f.Config) })
			if i < 0 {
				rows = append(rows, Found{Config: f.Config, Sources: slices.Clone(f.Sources)})
				continue
			}
			r := &rows[i]
			r.Sources = append(r.Sources, f.Sources...)
			c, from := &r.Config, &f.Config
			if c.User == "" && c.Password == "" && (from.User != "" || from.Password != "") {
				c.User, c.Password, c.Mongo.AuthSource = from.User, from.Password, from.Mongo.AuthSource
			}
			if c.Database == "" {
				c.Database = from.Database
			}
			if c.TLS == "" {
				c.TLS = from.TLS
			}
			if c.Engine == c.Engine.Base() && from.Engine != from.Engine.Base() {
				c.Engine = from.Engine
			}
		}
	}
	for i := range rows {
		for _, s := range rows[i].Sources {
			if s.Kind == Compose || s.Kind == Container {
				rows[i].Config.Name = s.Name
				break
			}
		}
	}
	slices.SortStableFunc(rows, func(a, b Found) int {
		al, bl := db.IsLocalHost(a.Config.Host), db.IsLocalHost(b.Config.Host)
		switch {
		case al && !bl:
			return -1
		case bl && !al:
			return 1
		}
		return 0
	})
	return rows
}

// Same reports whether two connections reach one server: the same base
// engine, on the same host, every name of this computer being one, and
// port, an unset one being the default. A connection through SSH or a
// proxy is never the same as another, as its host is seen from elsewhere.
func Same(x, y *db.Config) bool {
	if x.SSH.Enabled || y.SSH.Enabled || x.Proxy.Kind != "" || y.Proxy.Kind != "" {
		return false
	}
	return x.Engine.Base() == y.Engine.Base() && hostKey(x.Host) == hostKey(y.Host) && x.EffectivePort() == y.EffectivePort()
}

func hostKey(host string) string {
	if db.IsLocalHost(host) {
		return "localhost"
	}
	return strings.ToLower(host)
}

// dockerHostNames are the names a container reaches this computer by.
var dockerHostNames = []string{"host.docker.internal", "host.containers.internal"}

// reachFromHere rewrites a .env URL written for an app inside a compose
// project to how this computer reaches the server: a service's name, or
// its container_name, at its port inside becomes the port it publishes,
// and host.docker.internal becomes localhost. A service that publishes
// no such port gives a note and no row.
func reachFromHere(f *Found, services []service) (note string, ok bool) {
	c := &f.Config
	switch {
	case slices.ContainsFunc(dockerHostNames, func(n string) bool { return strings.EqualFold(c.Host, n) }):
		c.Host = "localhost"
	default:
		i := slices.IndexFunc(services, func(s service) bool {
			return strings.EqualFold(c.Host, s.name) || s.containerName != "" && strings.EqualFold(c.Host, s.containerName)
		})
		if i < 0 {
			return "", true
		}
		s := services[i]
		at, published := s.published[c.EffectivePort()]
		if !published || s.hostNetwork {
			return f.Sources[0].String() + " points at compose service " + s.name + ", which publishes no port", false
		}
		host, p, err := net.SplitHostPort(at)
		if err != nil {
			return "", false
		}
		c.Host = host
		c.Port, _ = strconv.Atoi(p)
	}
	// As ParseURL names a connection.
	c.Name = c.Host
	if c.Database != "" {
		c.Name += "/" + c.Database
	}
	return "", true
}
