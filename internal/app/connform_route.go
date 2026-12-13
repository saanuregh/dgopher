package app

import (
	"cmp"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"dgopher/internal/db"
	"dgopher/internal/netproxy"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// routeHop is a step of the way a connection takes to its database, as
// the form's route shows it: what it reaches, the stage of a connect it
// stands for, the TLS mode guarding it ("" for none), and the field a
// failure of it points at.
type routeHop struct {
	title, detail string
	stage         db.ConnectStage
	tls           db.TLSMode
	// pinned: the TLS checks a pinned certificate (Config.TLSFingerprint).
	pinned bool
	field  formField
	// mono draws the detail as code, as a command or a statement; more is
	// a second line under it, which the run may replace (hopMore).
	mono bool
	more string
	// tip is the detail's tooltip, when it says more than the detail.
	tip string
}

// formRoute is the way cfg takes: a proxy, an SSH tunnel through its jump
// hosts, then the server and the sign-in, which every driver does in one
// call, or a file.
func formRoute(cfg db.Config) []routeHop {
	var route []routeHop
	if cfg.Engine.IsFile() {
		route = append(route, routeHop{title: "File", detail: cfg.Database, stage: db.StageServer, field: fieldDatabase})
		return appendStatementsHop(route, cfg)
	}
	if o := cfg.OnConnect; strings.TrimSpace(o.Before) != "" {
		route = append(route, routeHop{title: "Command", detail: strings.TrimSpace(o.Before), stage: db.StageCommand, field: fieldBefore,
			mono: true, more: commandPlan(o)})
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
		if s.Alias != "" {
			detail = s.Alias + " → " + detail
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
	detail, tls, field := serverHosts(&cfg), cfg.TLS, fieldHost
	if connectionFields(cfg.Engine).NoHost {
		// A service reached by its name, over the TLS it always speaks.
		detail, tls, field = cfg.Engine.Label(), cfg.TLSInEffect(), fieldDatabase
		if cfg.Database != "" {
			detail += " · " + cfg.Database
		}
	}
	if cfg.User != "" {
		detail = cfg.User + " · " + detail
	}
	if tls == db.TLSDisable {
		tls = ""
	}
	route = append(route, routeHop{title: title, detail: detail, stage: db.StageServer, tls: tls, pinned: tls != "" && cfg.TLSFingerprint != "", field: field})
	return appendStatementsHop(route, cfg)
}

// appendStatementsHop adds the statements on connect to route, as its
// last hop, when cfg has any: the first, and how many more.
func appendStatementsHop(route []routeHop, cfg db.Config) []routeHop {
	stmts := cfg.OnConnectStatements()
	if len(stmts) == 0 {
		return route
	}
	detail := widgets.FirstLine(stmts[0])
	if len(stmts) > 1 {
		detail += " · +" + strconv.Itoa(len(stmts)-1)
	}
	return append(route, routeHop{title: "Statements", detail: detail, stage: db.StageStatements, field: fieldStatements, mono: true})
}

// commandPlan says what the Run before command of o will do, before a
// run says what it did.
func commandPlan(o db.OnConnect) string {
	switch {
	case !o.KeepRunning:
		return "wait for it to end"
	case o.ReadyAt != "":
		return "keep running · ready when " + o.ReadyAt + " opens"
	}
	return "keep running · ready after 1 s"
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
func tlsNote(h routeHop) string {
	if h.pinned {
		return "TLS will check the pin"
	}
	switch h.tls {
	case db.TLSVerifyFull:
		return "TLS will verify"
	case db.TLSRequire:
		return "TLS required"
	case db.TLSPrefer:
		return "TLS if offered"
	}
	return ""
}

// hopMore is the second line of h as the last test left it: what the Run
// before command will do until it runs, what it waits for while it
// starts, and what it did once it passed.
func (f *connForm) hopMore(h routeHop, state hopState) string {
	if h.stage != db.StageCommand {
		return h.more
	}
	o := f.cfg.OnConnect
	switch state {
	case hopRunning:
		if o.KeepRunning && o.ReadyAt != "" {
			within := cmp.Or(o.ReadyWithin, db.DefaultReadyWithin)
			waited := 0
			if at, ok := f.testStarted[db.StageCommand]; ok {
				waited = int(time.Since(at) / time.Second)
			}
			return "waiting for " + o.ReadyAt + " · " + strconv.Itoa(min(waited, within)) + " of " + strconv.Itoa(within) + " s"
		}
		return "starting"
	case hopPassed:
		switch {
		case f.testReused:
			return "already running for the open connection"
		case !o.KeepRunning:
			return "ended, status 0"
		case o.ReadyAt != "":
			return "running · " + o.ReadyAt + " open"
		}
		return "running"
	}
	return h.more
}

// runAfterHop draws the Run after command under the route, past a dashed
// rule, as its own hop: it is not on the way in, but a test runs it once
// it has closed what it opened, and it can fail.
func runAfterHop(c *ui.Context, f *connForm, cfg *db.Config) {
	if !cfg.RunsAfter() {
		return
	}
	after := strings.TrimSpace(cfg.OnConnect.After)
	pal := widgets.PaletteOf(c)
	shown := f.testAfter
	h := routeHop{title: "Run after", detail: after, mono: true}
	if f.testAfterSkipped && f.passed() {
		h.more = "not run: the connection is still open"
	}
	ui.Column(c).Margin(2, 0, 0, 0).PaddingY(8).Gap(6).BorderWidth(1, 0, 0, 0).BorderStyle(ui.BorderDashed).BorderColor(c.Theme().Border).Children(func() {
		ui.Text(c, "After disconnecting").FontSize(widgets.TextMeta).FontWeight(700).TextColor(pal.Muted)
		var below func()
		if shown.state == hopFailed && f.testAfterErr != nil {
			below = func() { failureBlock(c, f, f.testAfterErr, failureHint(f.testAfterErr)) }
		}
		hopView(c, h, shown, "", ui.Color{}, true, hopTitleRoom, below)
	})
}

// statementFailed reads which statement on connect err is the failure
// of, as db.StatementError says it: the error the form keeps is redacted,
// and keeps only its text.
var statementFailed = regexp.MustCompile(`statement (\d+) of (\d+) failed`)

// failedStatement is the number of the statement on connect err is the
// failure of, and how many there are; 0 when it is not one's.
func failedStatement(err error) (n, of int) {
	if err == nil {
		return 0, 0
	}
	if _, stage := failureOf(err); stage != db.StageStatements {
		return 0, 0
	}
	m := statementFailed.FindStringSubmatch(err.Error())
	if m == nil {
		return 0, 0
	}
	n, _ = strconv.Atoi(m[1])
	of, _ = strconv.Atoi(m[2])
	return n, of
}

// statementRange is where the nth statement on connect starts and ends in
// text, in runes, as a text input selects them; ok is false when there
// is none.
func statementRange(e db.Engine, text string, n int) (start, end int, ok bool) {
	r, found := db.SQL(e)
	if !found {
		return 0, 0, false
	}
	stmts := sqltext.SplitWith(text, r.LexDialect(), sqltext.SplitOptions{Mode: sqltext.SemicolonOnly})
	if n < 1 || n > len(stmts) {
		return 0, 0, false
	}
	s := stmts[n-1]
	return utf8.RuneCountInString(text[:s.Start]), utf8.RuneCountInString(text[:s.End]), true
}
