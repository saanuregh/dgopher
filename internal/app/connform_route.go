package app

import (
	"net"
	"strconv"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/netproxy"
)

// routeHop is a step of the way a connection takes to its database, as
// the form's route shows it: what it reaches, the stage of a connect it
// stands for, the TLS mode guarding it ("" for none), and the field a
// failure of it points at.
type routeHop struct {
	title, detail string
	stage         db.ConnectStage
	tls           db.TLSMode
	field         formField
}

// formRoute is the way cfg takes: a proxy, an SSH tunnel through its jump
// hosts, then the server and the sign-in, which every driver does in one
// call, or a file.
func formRoute(cfg db.Config) []routeHop {
	var route []routeHop
	if cfg.Engine.IsFile() {
		return append(route, routeHop{title: "File", detail: cfg.Database, stage: db.StageServer, field: fieldDatabase})
	}
	if p := cfg.Proxy; p.Kind != "" {
		title := "HTTP proxy"
		if p.Kind == netproxy.SOCKS5 {
			title = "SOCKS5 proxy"
		}
		route = append(route, routeHop{title: title, detail: userAt(p.User, p.Host, p.Port), stage: db.StageProxy, field: fieldProxyHost})
	}
	if s := cfg.SSH; s.Enabled {
		port := s.Port
		if port == 0 {
			port = 22
		}
		detail := userAt(s.User, s.Host, port)
		if jumps := jumpList(s.Jump); jumps != "" {
			detail += " through " + jumps
		}
		route = append(route, routeHop{title: "SSH tunnel", detail: detail, stage: db.StageSSH, field: fieldSSHHost})
	}
	title := "Server and sign in"
	switch {
	case cfg.Engine.IsDocument() && cfg.Mongo.ReplicaSet != "":
		title = "Replica set " + cfg.Mongo.ReplicaSet + " and sign in"
	case cfg.Redis.Mode == db.RedisCluster:
		title = "Cluster and sign in"
	case cfg.Redis.Mode == db.RedisSentinel:
		title = "Sentinel and sign in"
	}
	detail := serverHosts(&cfg)
	if cfg.User != "" {
		detail = cfg.User + " · " + detail
	}
	tls := cfg.TLS
	if tls == db.TLSDisable {
		tls = ""
	}
	return append(route, routeHop{title: title, detail: detail, stage: db.StageServer, tls: tls, field: fieldHost})
}

// hopAt is the last hop of route standing for stage; ok is false when
// none does.
func hopAt(route []routeHop, stage db.ConnectStage) (hop routeHop, ok bool) {
	for i := len(route) - 1; i >= 0; i-- {
		if route[i].stage == stage {
			return route[i], true
		}
	}
	return routeHop{}, false
}

// serverHosts are the servers a connection starts from, with their
// ports: its host, and a cluster's or a replica set's others.
func serverHosts(cfg *db.Config) string {
	if cfg.Engine.IsDocument() && cfg.Mongo.SRV {
		return cfg.Host + " (DNS SRV)"
	}
	port := cfg.Port
	if port == 0 {
		port = cfg.DefaultPort()
	}
	hosts := []string{net.JoinHostPort(cfg.Host, strconv.Itoa(port))}
	if nodes := strings.TrimSpace(cfg.Redis.Nodes); nodes != "" {
		hosts = append(hosts, nodes)
	}
	return strings.Join(append(hosts, mongoMoreHosts(cfg)...), ", ")
}

// userAt is user@host:port, without the user or the port when there is
// none.
func userAt(user, host string, port int) string {
	at := host
	if port > 0 {
		at = net.JoinHostPort(host, strconv.Itoa(port))
	}
	if user != "" {
		return user + "@" + at
	}
	return at
}

// jumpList is a list of jump hosts as typed, tidied.
func jumpList(jump string) string {
	var hosts []string
	for h := range strings.SplitSeq(jump, ",") {
		if h = strings.TrimSpace(h); h != "" {
			hosts = append(hosts, h)
		}
	}
	return strings.Join(hosts, ", ")
}

// hopState is how a hop of the route stands in a test.
type hopState int

const (
	hopIdle hopState = iota
	hopRunning
	hopPassed
	hopFailed
	hopWaiting
)

// tlsNote says what TLS a hop will use, before a test has passed it.
func tlsNote(mode db.TLSMode) string {
	switch mode {
	case db.TLSVerifyFull:
		return "TLS will verify"
	case db.TLSRequire:
		return "TLS required"
	case db.TLSPrefer:
		return "TLS if offered"
	}
	return ""
}
