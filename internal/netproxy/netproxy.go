// Package netproxy reaches servers through a SOCKS5 or an HTTP proxy, and
// forwards a local port to a server through one, for drivers that dial
// an address of their own.
package netproxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// Kinds of proxy.
const (
	SOCKS5 = "socks5"
	HTTP   = "http"
)

// Config is a proxy, and who logs in to it, when it asks.
type Config struct {
	Kind           string
	Host           string
	Port           int
	User, Password string
}

const (
	dialTimeout             = 15 * time.Second
	maxConnectResponseBytes = 64 << 10
)

// Error is a failure to reach the proxy, or the proxy's own refusal:
// its login or ways of logging in refused, its rules refusing the
// connection (SOCKS5's "not allowed", HTTP's 403 and 407), an answer the
// app cannot read. Any other failure, which some proxies report for a
// server beyond them that is down, is not an Error; nor is a handshake
// the context ended, as the proxy may have been waiting on the server.
type Error struct {
	Proxy string // host:port
	// To is the address asked for, "" when the proxy could not be reached.
	To  string
	Err error
}

func (e *Error) Error() string {
	if e.To == "" {
		return "proxy " + e.Proxy + ": " + e.Err.Error()
	}
	return "proxy " + e.Proxy + " to " + e.To + ": " + e.Err.Error()
}

func (e *Error) Unwrap() error { return e.Err }

// ownError is a failure that is the proxy's own, as Error says.
type ownError struct{ error }

func (e ownError) Unwrap() error { return e.error }

// Dial connects to addr, host:port, through the proxy.
func (p Config) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, dialTimeout)
		defer cancel()
	}
	proxyAddr := net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, &Error{Proxy: proxyAddr, Err: err}
	}
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	switch p.Kind {
	case SOCKS5:
		err = p.socks5(conn, addr)
	case HTTP:
		conn, err = p.connect(conn, addr)
	default:
		err = fmt.Errorf("unknown proxy kind %q", p.Kind)
	}
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		conn.Close()
		var own ownError
		if errors.As(err, &own) && ctx.Err() == nil {
			return nil, &Error{Proxy: proxyAddr, To: addr, Err: err}
		}
		return nil, fmt.Errorf("proxy %s to %s: %w", proxyAddr, addr, err)
	}
	conn.SetDeadline(time.Time{})
	return conn, nil
}

// socks5 asks a SOCKS5 proxy for a connection to addr, as RFC 1928 says,
// logging in as RFC 1929 says when the proxy asks.
func (p Config) socks5(conn net.Conn, addr string) error {
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if host == "" {
		return errors.New("the target host is empty")
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return err
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid target port %d", port)
	}
	methods := []byte{0x00} // no login
	if p.User != "" {
		methods = append(methods, 0x02) // user and password
	}
	if _, err := conn.Write(append([]byte{0x05, byte(len(methods))}, methods...)); err != nil {
		return err
	}
	var reply [2]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		return err
	}
	if reply[0] != 0x05 {
		return ownError{fmt.Errorf("the proxy answered SOCKS version %d, want 5", reply[0])}
	}
	switch reply[1] {
	case 0x00:
	case 0x02:
		if p.User == "" {
			return ownError{errors.New("the proxy asked for user and password authentication, which was not offered")}
		}
		if len(p.User) > 255 || len(p.Password) > 255 {
			return errors.New("the proxy's user and password are 255 bytes at most")
		}
		login := append([]byte{0x01, byte(len(p.User))}, p.User...)
		login = append(append(login, byte(len(p.Password))), p.Password...)
		if _, err := conn.Write(login); err != nil {
			return err
		}
		if _, err := io.ReadFull(conn, reply[:]); err != nil {
			return err
		}
		if reply[0] != 0x01 {
			return ownError{fmt.Errorf("the proxy answered SOCKS5 auth version %d, want 1", reply[0])}
		}
		if reply[1] != 0x00 {
			return ownError{errors.New("the proxy refused the user and password")}
		}
	default:
		return ownError{errors.New("the proxy accepts no way of logging in the app has: give it a user and password")}
	}
	req := []byte{0x05, 0x01, 0x00}
	if ip := net.ParseIP(host); ip != nil && ip.To4() != nil {
		req = append(append(req, 0x01), ip.To4()...)
	} else if ip != nil {
		req = append(append(req, 0x04), ip.To16()...)
	} else if len(host) <= 255 {
		req = append(append(req, 0x03, byte(len(host))), host...)
	} else {
		return errors.New("the host name is longer than SOCKS5 allows")
	}
	req = binary.BigEndian.AppendUint16(req, uint16(port))
	if _, err := conn.Write(req); err != nil {
		return err
	}
	var head [4]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		return err
	}
	if head[0] != 0x05 {
		return ownError{fmt.Errorf("the proxy answered SOCKS version %d, want 5", head[0])}
	}
	if head[1] != 0x00 {
		err := fmt.Errorf("the proxy did not connect: %s", socksReply(head[1]))
		if head[1] == 0x02 { // not allowed by its rules
			return ownError{err}
		}
		return err
	}
	// The address the proxy connected from, which the app has no use for.
	skip := 0
	switch head[3] {
	case 0x01:
		skip = net.IPv4len
	case 0x04:
		skip = net.IPv6len
	case 0x03:
		var n [1]byte
		if _, err := io.ReadFull(conn, n[:]); err != nil {
			return err
		}
		skip = int(n[0])
	default:
		return ownError{errors.New("the proxy answered an address of an unknown type")}
	}
	_, err = io.ReadFull(conn, make([]byte, skip+2))
	return err
}

func socksReply(code byte) string {
	reasons := map[byte]string{0x01: "general failure", 0x02: "not allowed by its rules", 0x03: "network unreachable",
		0x04: "host unreachable", 0x05: "connection refused", 0x06: "TTL expired", 0x07: "command not supported",
		0x08: "address type not supported"}
	if r, ok := reasons[code]; ok {
		return r
	}
	return fmt.Sprintf("error %d", code)
}

// connect asks an HTTP proxy for a tunnel to addr with CONNECT. What the
// server sends right after the proxy's answer, as MySQL's greeting, is
// read before the connection's own.
func (p Config) connect(conn net.Conn, addr string) (net.Conn, error) {
	req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: addr}, Host: addr, Header: http.Header{}}
	if p.User != "" {
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(p.User+":"+p.Password)))
	}
	if err := req.Write(conn); err != nil {
		return conn, err
	}
	lr := &io.LimitedReader{R: conn, N: maxConnectResponseBytes}
	br := bufio.NewReader(lr)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		if lr.N == 0 {
			return conn, ownError{errors.New("the proxy's HTTP response exceeded 64 KiB")}
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, new(net.Error)) {
			return conn, err
		}
		return conn, ownError{err} // not HTTP
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		err := fmt.Errorf("the proxy answered %s", resp.Status)
		switch resp.StatusCode {
		case http.StatusProxyAuthRequired, http.StatusForbidden:
			return conn, ownError{err}
		}
		return conn, err
	}
	if n := br.Buffered(); n > 0 {
		peeked, _ := br.Peek(n)
		pre := bytes.Clone(peeked)
		return &bufferedConn{Conn: conn, r: io.MultiReader(bytes.NewReader(pre), conn)}, nil
	}
	return conn, nil
}

type bufferedConn struct {
	net.Conn
	r io.Reader
}

func (c *bufferedConn) Read(b []byte) (int, error) { return c.r.Read(b) }

// Forwarder is a local port whose connections go on to a server through a
// dial function, as a proxy's.
type Forwarder struct {
	listener net.Listener
	addr     string
	dial     func(ctx context.Context, network, addr string) (net.Conn, error)

	mu     sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc
	conns  map[net.Conn]struct{}
	closed bool
	// dialErr is the last dial's failure, nil once a dial succeeds.
	dialErr error
}

// Forward listens on 127.0.0.1 and connects each connection made there
// to addr with dial.
func Forward(addr string, dial func(ctx context.Context, network, addr string) (net.Conn, error)) (*Forwarder, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	f := &Forwarder{listener: l, addr: addr, dial: dial, ctx: ctx, cancel: cancel, conns: map[net.Conn]struct{}{}}
	go f.accept()
	return f, nil
}

// LocalPort is the port connections to the server are made to.
func (f *Forwarder) LocalPort() int { return f.listener.Addr().(*net.TCPAddr).Port }

// Done never closes: a proxy's end is not detected, so it surfaces as
// failing queries instead. A nil channel blocks forever.
func (f *Forwarder) Done() <-chan struct{} { return nil }

// Err is always nil; see Done.
func (f *Forwarder) Err() error { return nil }

// DialErr is why the last connection made to the local port could not be
// forwarded, nil when it was or none was made: the driver only sees its
// connection close.
func (f *Forwarder) DialErr() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dialErr
}

// Close stops listening, cancels in-flight dials, and closes the connections forwarded.
func (f *Forwarder) Close() error {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return nil
	}
	f.closed = true
	cancel := f.cancel
	conns := make([]net.Conn, 0, len(f.conns))
	for c := range f.conns {
		conns = append(conns, c)
	}
	f.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	for _, c := range conns {
		c.Close()
	}
	if f.listener != nil {
		return f.listener.Close()
	}
	return nil
}

// dialContext returns the forwarder's context for a new dial, initializing it
// lazily so a directly constructed Forwarder still supports cancellation.
func (f *Forwarder) dialContext() (context.Context, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil, false
	}
	if f.ctx == nil {
		f.ctx, f.cancel = context.WithCancel(context.Background())
	}
	return f.ctx, true
}

// track keeps a connection to close with the forwarder, unless it closed.
func (f *Forwarder) track(c net.Conn) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return false
	}
	if f.conns == nil {
		f.conns = map[net.Conn]struct{}{}
	}
	f.conns[c] = struct{}{}
	return true
}

func (f *Forwarder) untrack(c net.Conn) {
	f.mu.Lock()
	delete(f.conns, c)
	f.mu.Unlock()
}

func (f *Forwarder) accept() {
	for {
		local, err := f.listener.Accept()
		if err != nil {
			return
		}
		go f.forward(local)
	}
}

func (f *Forwarder) forward(local net.Conn) {
	defer local.Close()
	if !f.track(local) {
		return
	}
	defer f.untrack(local)
	ctx, ok := f.dialContext()
	if !ok {
		return
	}
	remote, err := f.dial(ctx, "tcp", f.addr)
	f.mu.Lock()
	if !f.closed {
		f.dialErr = err
	}
	f.mu.Unlock()
	if err != nil {
		return // the driver sees its connection close, and says so
	}
	defer remote.Close()
	if !f.track(remote) {
		return
	}
	defer f.untrack(remote)
	done := make(chan struct{}, 2)
	go func() { io.Copy(remote, local); done <- struct{}{} }()
	go func() { io.Copy(local, remote); done <- struct{}{} }()
	<-done // either way closing ends the other
	local.Close()
	remote.Close()
	<-done
}
