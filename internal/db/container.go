package db

import (
	"net"
	"net/url"
	"strings"
)

// containerImage is how a container of an engine's official images is
// reached: which images they are and which of their environment
// variables name the login and the database.
type containerImage struct {
	// repos are the images' repository paths, registry and tag left out;
	// an image is one of them when its path ends in one's whole elements.
	repos []string
	// logins are tried in order: the first that has any of its keys set
	// is taken.
	logins []containerLogin
	// database are the keys that name the database, the first set taken.
	database []string
	// ports are the ports the server listens on inside the container,
	// preferred first; none means the engine's DefaultPort.
	ports []containerPort
	// query is added to every URL.
	query string
}

// containerLogin names the environment variables of a login. An empty or
// unset user key means the engine's DefaultUser.
type containerLogin struct {
	user, password string
	// query is added to the URL only when this login is taken.
	query string
}

// containerPort is a port the server listens on inside the container,
// with the URL scheme that reaches it: "" for the engine's own.
type containerPort struct {
	port   int
	scheme string
}

// Container is a container on this computer, as Docker or a compose file
// describes it.
type Container struct {
	Image string
	Env   map[string]string
	// Published maps a port inside the container to the "host:port" it is
	// published on.
	Published map[int]string
}

// Config is the connection to the container's server, with the password
// its environment sets; false when the image is of no engine, or its
// values make no URL. When none of the engine's ports is published, Host
// is localhost and Port 0.
func (c Container) Config() (Config, bool) {
	e, ok := ImageEngine(c.Image)
	if !ok {
		return Config{}, false
	}
	img := rulesOf(e).containerImage()
	set := func(key string) (string, bool) {
		v := c.Env[key]
		return v, key != "" && v != ""
	}
	u := url.URL{Scheme: urlScheme(e), Host: "localhost"}
	ports := img.ports
	if len(ports) == 0 {
		ports = []containerPort{{port: e.DefaultPort()}}
	}
	for _, p := range ports {
		if at, ok := c.Published[p.port]; ok {
			u.Host = at
			if p.scheme != "" {
				u.Scheme = p.scheme
			}
			break
		}
	}
	user, password := e.DefaultUser(), ""
	var query []string
	for _, l := range img.logins {
		name, hasName := set(l.user)
		pw, hasPassword := set(l.password)
		if !hasName && !hasPassword {
			continue
		}
		if hasName {
			user = name
		}
		password = pw
		if l.query != "" {
			query = append(query, l.query)
		}
		break
	}
	switch {
	case password != "":
		u.User = url.UserPassword(user, password)
	case user != "":
		u.User = url.User(user)
	}
	for _, key := range img.database {
		if name, ok := set(key); ok {
			u.Path, u.RawPath = "/"+name, "/"+url.PathEscape(name)
			break
		}
	}
	if img.query != "" {
		query = append(query, img.query)
	}
	u.RawQuery = strings.Join(query, "&")
	cfg, err := ParseURL(u.String())
	if err != nil {
		return Config{}, false
	}
	cfg.Engine = e
	return cfg, true
}

// urlScheme is the engine's first URL scheme, else its Base's, as for a
// flavor that has none of its own.
func urlScheme(e Engine) string {
	if s := rulesOf(e).urlSchemes(); len(s) > 0 {
		return s[0]
	}
	if s := rulesOf(e.Base()).urlSchemes(); len(s) > 0 {
		return s[0]
	}
	return ""
}

// ImageEngine is the engine whose official image the container image is,
// whatever its registry, tag or digest: docker.io/library/postgres:19 or
// a mirror's harbor.corp/proxy/library/postgres is PostgreSQL's.
func ImageEngine(image string) (Engine, bool) {
	path, _, _ := strings.Cut(image, "@")
	if colon := strings.LastIndex(path, ":"); colon > strings.LastIndex(path, "/") {
		path = path[:colon]
	}
	for _, e := range Engines() {
		for _, repo := range rulesOf(e).containerImage().repos {
			if path == repo || strings.HasSuffix(path, "/"+repo) {
				return e, true
			}
		}
	}
	return "", false
}

// IsLocalHost reports whether a connection's host is this computer: none,
// localhost, a loopback address or a socket path, with or without a port.
func IsLocalHost(host string) bool {
	host = strings.TrimSpace(host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if host == "" || host == "localhost" || strings.HasPrefix(host, "/") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
