// Package sshtunnel forwards local TCP connections to a remote host through an SSH server,
// verifying the server's host key against known_hosts files.
package sshtunnel

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"dgopher/internal/connectwait"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// keepaliveInterval is a variable so tests can shorten it.
var keepaliveInterval = 30 * time.Second

const defaultDialTimeout = 15 * time.Second

type Config struct {
	Host          string
	Port          int // 0 means 22
	User          string
	Password      string
	KeyPath       string // "~/" is expanded
	KeyPassphrase string
	UseAgent      bool // use the SSH_AUTH_SOCK agent if set
	// Jumps are SSH servers reached in turn before Host, as OpenSSH's
	// ProxyJump, each logging in with the agent or the key file, never
	// the password, which is Host's, and its host key checked.
	Jumps []Hop
	// Dial reaches the first server, nil for a direct connection.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// Ask answers Host's keyboard-interactive questions, as Warpgate's
	// browser approval asks them; nil leaves that login out. The
	// connect's limits are lifted while it asks (connectwait): the user
	// may take minutes.
	Ask func(ctx context.Context, name, instruction string, questions []string, echo []bool) ([]string, error)
}

// Hop is an SSH server a tunnel goes through.
type Hop struct {
	Host string
	Port int // 0 means 22
	User string
}

func (h Hop) addr() string {
	port := h.Port
	if port == 0 {
		port = 22
	}
	host := h.Host
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// ValidateHost reports an error if host is empty or contains characters that
// could inject entries, patterns, or markers into known_hosts.
func ValidateHost(host string) error {
	if host == "" {
		return errors.New("sshtunnel: host is required")
	}
	invalid := func() error { return fmt.Errorf("sshtunnel: invalid SSH host %q", host) }
	for _, r := range host {
		if r < 0x20 || r == 0x7f || unicode.IsSpace(r) {
			return invalid()
		}
		switch r {
		case ',', '*', '?', '!', '@', '|':
			return invalid()
		}
	}
	if strings.ContainsAny(host, "[]:") {
		addrStr := host
		if strings.ContainsAny(host, "[]") {
			if len(host) < 2 || host[0] != '[' || host[len(host)-1] != ']' {
				return invalid()
			}
			addrStr = host[1 : len(host)-1]
		}
		if addr, err := netip.ParseAddr(addrStr); err != nil || !addr.Is6() {
			return invalid()
		}
	}
	return nil
}

// validateTrustHost validates host or host:port passed to Trust.
func validateTrustHost(host string) error {
	if h, port, err := net.SplitHostPort(host); err == nil {
		if err := ValidateHost(h); err != nil {
			return err
		}
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 || strconv.Itoa(p) != port {
			return fmt.Errorf("sshtunnel: invalid SSH port %q", port)
		}
		return nil
	}
	return ValidateHost(host)
}

// HostKeyError reports a host key that is unknown or does not match known_hosts.
type HostKeyError struct {
	Host        string // "host:port" as dialed
	Fingerprint string // ssh.FingerprintSHA256 of the presented key
	Key         ssh.PublicKey
	// Mismatch is true when known_hosts holds a different key for the host (possible attack);
	// such a key must not be offered for trust.
	Mismatch bool
}

func (e *HostKeyError) Error() string {
	if e.Mismatch {
		return fmt.Sprintf("ssh host key for %s does not match known_hosts (presented %s): possible man-in-the-middle attack", e.Host, e.Fingerprint)
	}
	return fmt.Sprintf("ssh host %s is not in known_hosts (key %s)", e.Host, e.Fingerprint)
}

// HopError is a failure to reach one of the tunnel's SSH servers, or to
// finish the SSH handshake with it: Op is "dial" or "handshake with".
// A failure of what the last server connects to is not a HopError.
type HopError struct {
	Op   string
	Addr string // host:port as dialed
	Err  error
}

func (e *HopError) Error() string { return "sshtunnel: " + e.Op + " " + e.Addr + ": " + e.Err.Error() }
func (e *HopError) Unwrap() error { return e.Err }

type Tunnel struct {
	client *ssh.Client
	// jumps are the clients of the servers before the last, closed after
	// it.
	jumps     []*ssh.Client
	listener  net.Listener
	agentConn net.Conn
	remote    string
	keepalive time.Duration

	stopOnce sync.Once
	done     chan struct{}
	err      error

	mu    sync.Mutex
	conns map[net.Conn]struct{}
}

// Open connects to the SSH server, verifying its host key against knownHostsFiles (missing files
// are skipped), then listens on 127.0.0.1:0 and forwards each accepted connection to
// remoteHost:remotePort through SSH.
func Open(ctx context.Context, cfg Config, remoteHost string, remotePort int, knownHostsFiles []string) (*Tunnel, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("sshtunnel: listen: %w", err)
	}
	t, err := connect(ctx, cfg, knownHostsFiles, listener, net.JoinHostPort(remoteHost, strconv.Itoa(remotePort)))
	if err != nil {
		listener.Close()
		return nil, err
	}
	go t.acceptLoop()
	return t, nil
}

// Connect connects to the SSH server, verifying its host key as Open does, without forwarding
// a port: Dial reaches each address through it, as for the nodes of a cluster.
func Connect(ctx context.Context, cfg Config, knownHostsFiles []string) (*Tunnel, error) {
	return connect(ctx, cfg, knownHostsFiles, nil, "")
}

// connect connects to the SSH server. The tunnel takes listener, nil for none, before anything
// can stop it.
func connect(ctx context.Context, cfg Config, knownHostsFiles []string, listener net.Listener, remote string) (*Tunnel, error) {
	if err := ValidateHost(cfg.Host); err != nil {
		return nil, err
	}
	if cfg.User == "" {
		return nil, errors.New("sshtunnel: user is required")
	}
	hops := append(slices.Clone(cfg.Jumps), Hop{Host: cfg.Host, Port: cfg.Port, User: cfg.User})
	for _, h := range hops {
		if h.Host == "" || h.User == "" {
			return nil, errors.New("sshtunnel: every jump host needs a host and a user")
		}
		if err := ValidateHost(h.Host); err != nil {
			return nil, err
		}
	}

	hostKeyCallback, err := hostKeyCallback(knownHostsFiles)
	if err != nil {
		return nil, err
	}
	keys, auth, agentConn, err := authMethods(cfg)
	if err != nil {
		return nil, err
	}

	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		// Lifted while the server asks a question (Config.Ask).
		ctx, cancel = connectwait.Context(ctx, defaultDialTimeout)
		defer cancel()
	}
	dial := cfg.Dial
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	var clients []*ssh.Client
	fail := func(err error) (*Tunnel, error) {
		for i := len(clients) - 1; i >= 0; i-- {
			clients[i].Close()
		}
		if agentConn != nil {
			agentConn.Close()
		}
		return nil, err
	}
	for i, h := range hops {
		addr := h.addr()
		var conn net.Conn
		if i == 0 {
			conn, err = dial(ctx, "tcp", addr)
		} else {
			conn, err = clients[i-1].DialContext(ctx, "tcp", addr)
		}
		if err != nil {
			return fail(&HopError{Op: "dial", Addr: addr, Err: err})
		}
		methods := auth
		if i < len(hops)-1 {
			methods = keys
		} else if cfg.Ask != nil {
			methods = append(slices.Clone(auth), keyboardInteractive(ctx, conn, cfg.Ask))
		}
		client, err := handshake(ctx, conn, addr, h.User, methods, hostKeyCallback, knownHostsFiles)
		if err != nil {
			return fail(err)
		}
		clients = append(clients, client)
	}
	client := clients[len(clients)-1]

	t := &Tunnel{
		client:    client,
		jumps:     clients[:len(clients)-1],
		listener:  listener,
		agentConn: agentConn,
		remote:    remote,
		keepalive: keepaliveInterval,
		done:      make(chan struct{}),
		conns:     make(map[net.Conn]struct{}),
	}
	go t.keepaliveLoop()
	go func() {
		err := client.Wait()
		if err == nil {
			err = io.EOF
		}
		t.stop(fmt.Errorf("sshtunnel: ssh connection closed: %w", err))
	}()
	return t, nil
}

// keyboardInteractive answers the server's questions with ask, with the
// connect's limits lifted and conn's deadline off while it asks, and put
// back, from the lifted limit, once answered.
func keyboardInteractive(ctx context.Context, conn net.Conn, ask func(context.Context, string, string, []string, []bool) ([]string, error)) ssh.AuthMethod {
	return ssh.KeyboardInteractive(func(name, instruction string, questions []string, echo []bool) ([]string, error) {
		connectwait.Lift(ctx)
		conn.SetDeadline(time.Time{})
		answers, err := ask(ctx, name, instruction, questions, echo)
		if deadline, ok := ctx.Deadline(); ok {
			conn.SetDeadline(deadline)
		}
		return answers, err
	})
}

// handshake logs in to the SSH server at the other end of conn, which it
// closes when the handshake fails or ctx ends first.
func handshake(ctx context.Context, conn net.Conn, addr, user string, auth []ssh.AuthMethod, hostKeyCallback ssh.HostKeyCallback, knownHostsFiles []string) (*ssh.Client, error) {
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	}
	stopWatch := context.AfterFunc(ctx, func() { conn.Close() })
	clientConn, chans, reqs, err := ssh.NewClientConn(conn, addr, &ssh.ClientConfig{
		User:            user,
		Auth:            auth,
		HostKeyCallback: hostKeyCallback,
		// Ask for a key of a type known_hosts has for the host: a server
		// offering another type would read as a changed key.
		HostKeyAlgorithms: knownAlgorithms(knownHostsFiles, addr, conn.RemoteAddr()),
	})
	if !stopWatch() || err != nil {
		conn.Close()
		if err == nil {
			clientConn.Close()
			err = ctx.Err()
		}
		var hostKeyErr *HostKeyError
		if errors.As(err, &hostKeyErr) {
			return nil, hostKeyErr
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, &HopError{Op: "handshake with", Addr: addr, Err: ctxErr}
		}
		return nil, &HopError{Op: "handshake with", Addr: addr, Err: err}
	}
	conn.SetDeadline(time.Time{})
	return ssh.NewClient(clientConn, chans, reqs), nil
}

// Dial connects to addr as the SSH server would; the connection closes with the tunnel.
func (t *Tunnel) Dial(ctx context.Context, addr string) (net.Conn, error) {
	c, err := t.client.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("sshtunnel: dial %s through the SSH server: %w", addr, err)
	}
	if !t.track(c) {
		c.Close()
		return nil, errors.New("sshtunnel: the tunnel is closed")
	}
	return &trackedConn{Conn: c, t: t}, nil
}

// trackedConn is a connection of Dial, which the tunnel forgets as it closes.
type trackedConn struct {
	net.Conn
	t *Tunnel
}

func (c *trackedConn) Close() error {
	c.t.untrack(c.Conn)
	return nil
}

func (t *Tunnel) LocalAddr() string { return t.listener.Addr().String() }

func (t *Tunnel) LocalPort() int { return t.listener.Addr().(*net.TCPAddr).Port }

// Close is idempotent; it closes the listener, active forwards and the ssh client.
func (t *Tunnel) Close() error {
	t.stop(nil)
	return nil
}

// Done is closed when the tunnel stops for any reason.
func (t *Tunnel) Done() <-chan struct{} { return t.done }

// Err reports why the tunnel stopped; nil if it is running or Close was called.
func (t *Tunnel) Err() error {
	select {
	case <-t.done:
		return t.err
	default:
		return nil
	}
}

func (t *Tunnel) stop(err error) {
	t.stopOnce.Do(func() {
		t.err = err
		if t.listener != nil {
			t.listener.Close()
		}
		t.client.Close()
		for i := len(t.jumps) - 1; i >= 0; i-- {
			t.jumps[i].Close()
		}
		if t.agentConn != nil {
			t.agentConn.Close()
		}
		// Done closes under the lock track takes, so a connection tracked
		// after the ones closed here is refused instead of kept open.
		t.mu.Lock()
		for c := range t.conns {
			c.Close()
		}
		close(t.done)
		t.mu.Unlock()
	})
}

func (t *Tunnel) track(c net.Conn) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	select {
	case <-t.done:
		return false
	default:
	}
	t.conns[c] = struct{}{}
	return true
}

func (t *Tunnel) untrack(c net.Conn) {
	t.mu.Lock()
	delete(t.conns, c)
	t.mu.Unlock()
	c.Close()
}

func (t *Tunnel) acceptLoop() {
	for {
		local, err := t.listener.Accept()
		if err != nil {
			t.stop(fmt.Errorf("sshtunnel: accept: %w", err))
			return
		}
		if !t.track(local) {
			local.Close()
			return
		}
		go t.forward(local)
	}
}

func (t *Tunnel) forward(local net.Conn) {
	defer t.untrack(local)
	remote, err := t.client.Dial("tcp", t.remote)
	if err != nil {
		return
	}
	if !t.track(remote) {
		remote.Close()
		return
	}
	defer t.untrack(remote)
	copied := make(chan struct{}, 2)
	pipe := func(dst, src net.Conn) {
		io.Copy(dst, src)
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			cw.CloseWrite()
		}
		copied <- struct{}{}
	}
	go pipe(remote, local)
	go pipe(local, remote)
	<-copied
	<-copied
}

func (t *Tunnel) keepaliveLoop() {
	ticker := time.NewTicker(t.keepalive)
	defer ticker.Stop()
	for {
		select {
		case <-t.done:
			return
		case <-ticker.C:
			reply := make(chan error, 1)
			go func() {
				_, _, err := t.client.SendRequest("keepalive@openssh.com", true, nil)
				reply <- err
			}()
			select {
			case err := <-reply:
				if err != nil {
					t.stop(fmt.Errorf("sshtunnel: keepalive failed: %w", err))
					return
				}
			case <-time.After(t.keepalive):
				t.stop(errors.New("sshtunnel: keepalive timed out"))
				return
			case <-t.done:
				return
			}
		}
	}
}

func hostKeyCallback(files []string) (ssh.HostKeyCallback, error) {
	var existing []string
	for _, f := range files {
		f = expandHome(f)
		if _, err := os.Stat(f); err == nil {
			existing = append(existing, f)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("sshtunnel: known_hosts %s: %w", f, err)
		}
	}
	unknown := func(host string, key ssh.PublicKey, mismatch bool) error {
		return &HostKeyError{Host: host, Fingerprint: ssh.FingerprintSHA256(key), Key: key, Mismatch: mismatch}
	}
	if len(existing) == 0 {
		return func(host string, _ net.Addr, key ssh.PublicKey) error {
			return unknown(host, key, false)
		}, nil
	}
	known, err := knownhosts.New(existing...)
	if err != nil {
		return nil, fmt.Errorf("sshtunnel: known_hosts: %w", err)
	}
	return func(host string, remote net.Addr, key ssh.PublicKey) error {
		err := known(host, remote, key)
		var keyErr *knownhosts.KeyError
		if errors.As(err, &keyErr) {
			return unknown(host, key, len(keyErr.Want) > 0)
		}
		return err
	}, nil
}

func expandHome(path string) string {
	if !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, path[2:])
}

// Trust appends host's key to the known_hosts-format file at path, creating it 0600 and its
// parent directory 0700 if needed.
func Trust(path string, host string, key ssh.PublicKey) error {
	if err := validateTrustHost(host); err != nil {
		return fmt.Errorf("sshtunnel: trust: %w", err)
	}
	path = expandHome(path)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("sshtunnel: trust: %w", err)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("sshtunnel: trust: %w", err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return fmt.Errorf("sshtunnel: trust: %w", err)
	}
	prefix := ""
	if info.Size() > 0 {
		var last [1]byte
		if _, err := f.ReadAt(last[:], info.Size()-1); err != nil {
			f.Close()
			return fmt.Errorf("sshtunnel: trust: %w", err)
		}
		if last[0] != '\n' {
			prefix = "\n"
		}
	}
	line := prefix + knownhosts.Line([]string{knownhosts.Normalize(host)}, key) + "\n"
	if _, err := f.WriteString(line); err != nil {
		f.Close()
		return fmt.Errorf("sshtunnel: trust: %w", err)
	}
	return f.Close()
}

var (
	probeKeyOnce sync.Once
	probeKey     ssh.PublicKey
)

// knownAlgorithms returns the host key algorithms of the keys known_hosts
// holds for a host, nil (the defaults) when it holds none. It asks the
// known_hosts callback about a key no host has, whose error lists the
// keys it expected.
func knownAlgorithms(files []string, host string, remote net.Addr) []string {
	var existing []string
	for _, f := range files {
		if _, err := os.Stat(expandHome(f)); err == nil {
			existing = append(existing, expandHome(f))
		}
	}
	if len(existing) == 0 {
		return nil
	}
	known, err := knownhosts.New(existing...)
	if err != nil {
		return nil
	}
	probeKeyOnce.Do(func() {
		pub, _, err := ed25519.GenerateKey(rand.Reader)
		if err == nil {
			probeKey, _ = ssh.NewPublicKey(pub)
		}
	})
	if probeKey == nil {
		return nil
	}
	var keyErr *knownhosts.KeyError
	if !errors.As(known(host, remote, probeKey), &keyErr) || len(keyErr.Want) == 0 {
		return nil
	}
	var algos []string
	seen := map[string]bool{}
	add := func(a ...string) {
		for _, x := range a {
			if !seen[x] {
				seen[x] = true
				algos = append(algos, x)
			}
		}
	}
	for _, k := range keyErr.Want {
		switch t := k.Key.Type(); t {
		case ssh.KeyAlgoRSA:
			add(ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA)
		default:
			add(t)
		}
	}
	return algos
}
