package netproxy_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dgopher/internal/netproxy"
	"dgopher/internal/netproxy/proxytest"
)

// greeter is a server that speaks first, as MySQL does, then echoes.
func greeter(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				io.WriteString(c, "hello;")
				io.Copy(c, c)
			}()
		}
	}()
	return l.Addr().String()
}

// talk reads the greeting, sends a line and reads it back.
func talk(t *testing.T, c net.Conn) {
	t.Helper()
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	got := make([]byte, len("hello;"))
	if _, err := io.ReadFull(c, got); err != nil || string(got) != "hello;" {
		t.Fatalf("greeting %q %v", got, err)
	}
	io.WriteString(c, "ping")
	got = make([]byte, 4)
	if _, err := io.ReadFull(c, got); err != nil || string(got) != "ping" {
		t.Fatalf("echo %q %v", got, err)
	}
}

func TestProxies(t *testing.T) {
	target := greeter(t)
	for _, p := range []netproxy.Config{proxytest.SOCKS5(t, "u", "pw"), proxytest.HTTP(t, "p", "qs")} {
		t.Run(p.Kind, func(t *testing.T) {
			c, err := p.Dial(context.Background(), "tcp", target)
			if err != nil {
				t.Fatal(err)
			}
			talk(t, c)
			f, err := netproxy.Forward(target, p.Dial)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			local, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(f.LocalPort())))
			if err != nil {
				t.Fatal(err)
			}
			talk(t, local)
			wrong := p
			wrong.Password = "nope"
			if _, err := wrong.Dial(context.Background(), "tcp", target); err == nil {
				t.Fatal("a wrong password got through")
			} else if !strings.Contains(err.Error(), "proxy") {
				t.Fatalf("error %v", err)
			}
		})
	}
}

func startRawProxy(t *testing.T, handle func(net.Conn)) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				handle(c)
			}()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

func TestHTTPConnectHeaderLimitAndUnboundedStream(t *testing.T) {
	t.Run("oversized CONNECT headers rejected", func(t *testing.T) {
		port := startRawProxy(t, func(c net.Conn) {
			br := bufio.NewReader(c)
			for {
				line, err := br.ReadString('\n')
				if err != nil || line == "\r\n" {
					break
				}
			}
			io.WriteString(c, "HTTP/1.1 200 OK\r\n")
			pad := "X-Pad: " + strings.Repeat("a", 1024) + "\r\n"
			for range 70 {
				if _, err := io.WriteString(c, pad); err != nil {
					return
				}
			}
			io.WriteString(c, "\r\n")
		})
		p := netproxy.Config{Kind: netproxy.HTTP, Host: "127.0.0.1", Port: port}
		_, err := p.Dial(context.Background(), "tcp", "example.com:5432")
		if err == nil || !strings.Contains(err.Error(), "64 KiB") {
			t.Fatalf("expected 64 KiB header error, got %v", err)
		}
		var pe *netproxy.Error
		if !errors.As(err, &pe) {
			t.Fatalf("expected *netproxy.Error, got %T: %v", err, err)
		}
	})

	t.Run("pre-read bytes and >64 KiB post-CONNECT stream intact", func(t *testing.T) {
		payload := make([]byte, 128<<10)
		for i := range payload {
			payload[i] = byte(i*31 + 7)
		}
		port := startRawProxy(t, func(c net.Conn) {
			br := bufio.NewReader(c)
			for {
				line, err := br.ReadString('\n')
				if err != nil || line == "\r\n" {
					break
				}
			}
			// Send CONNECT response and the start of the server payload in one write
			// so bufio.Reader buffers pre-read tunnel bytes.
			var first bytes.Buffer
			first.WriteString("HTTP/1.1 200 Connection established\r\n\r\n")
			first.Write(payload[:1024])
			c.Write(first.Bytes())
			c.Write(payload[1024:])
		})
		p := netproxy.Config{Kind: netproxy.HTTP, Host: "127.0.0.1", Port: port}
		c, err := p.Dial(context.Background(), "tcp", "example.com:5432")
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(5 * time.Second))
		got, err := io.ReadAll(c)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, payload) {
			t.Fatalf("read %d bytes, want %d bytes (mismatch)", len(got), len(payload))
		}
	})
}

func TestSOCKS5Validation(t *testing.T) {
	tests := []struct {
		name    string
		user    string
		pass    string
		addr    string
		handle  func(net.Conn)
		wantErr string
		wantOwn bool
	}{
		{
			name:    "empty host",
			addr:    ":5432",
			handle:  func(net.Conn) {},
			wantErr: "empty",
		},
		{
			name:    "port zero",
			addr:    "example.com:0",
			handle:  func(net.Conn) {},
			wantErr: "invalid target port",
		},
		{
			name:    "port above 65535",
			addr:    "example.com:70000",
			handle:  func(net.Conn) {},
			wantErr: "invalid target port",
		},
		{
			name: "wrong method selection version",
			addr: "example.com:5432",
			handle: func(c net.Conn) {
				buf := make([]byte, 3)
				io.ReadFull(c, buf)
				c.Write([]byte{0x04, 0x00})
			},
			wantErr: "SOCKS version 4",
			wantOwn: true,
		},
		{
			name: "unsolicited user/password auth when no user configured",
			addr: "example.com:5432",
			handle: func(c net.Conn) {
				buf := make([]byte, 3)
				io.ReadFull(c, buf)
				c.Write([]byte{0x05, 0x02})
			},
			wantErr: "not offered",
			wantOwn: true,
		},
		{
			name: "wrong RFC 1929 auth reply version",
			user: "u",
			pass: "pw",
			addr: "example.com:5432",
			handle: func(c net.Conn) {
				head := make([]byte, 2)
				io.ReadFull(c, head)
				io.ReadFull(c, make([]byte, head[1]))
				c.Write([]byte{0x05, 0x02})
				// Drain login: ver, ulen, u, plen, p
				io.ReadFull(c, make([]byte, 1+1+1+1+2))
				c.Write([]byte{0x02, 0x00})
			},
			wantErr: "auth version 2",
			wantOwn: true,
		},
		{
			name: "wrong CONNECT reply version",
			addr: "example.com:5432",
			handle: func(c net.Conn) {
				head := make([]byte, 2)
				io.ReadFull(c, head)
				io.ReadFull(c, make([]byte, head[1]))
				c.Write([]byte{0x05, 0x00})
				// Drain CONNECT request: 4 + 1 + len("example.com") + 2
				io.ReadFull(c, make([]byte, 4+1+len("example.com")+2))
				c.Write([]byte{0x04, 0x00, 0x00, 0x01, 127, 0, 0, 1, 0, 0})
			},
			wantErr: "SOCKS version 4",
			wantOwn: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			port := startRawProxy(t, tt.handle)
			p := netproxy.Config{Kind: netproxy.SOCKS5, Host: "127.0.0.1", Port: port, User: tt.user, Password: tt.pass}
			_, err := p.Dial(context.Background(), "tcp", tt.addr)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tt.wantErr)
			}
			var pe *netproxy.Error
			if gotOwn := errors.As(err, &pe); gotOwn != tt.wantOwn {
				t.Fatalf("errors.As(*netproxy.Error) = %v, want %v (err: %v)", gotOwn, tt.wantOwn, err)
			}
		})
	}
}

func TestForwarderCloseCancelsInFlightDialAndIsIdempotent(t *testing.T) {
	dialStarted := make(chan struct{})
	dialEnded := make(chan error, 1)
	priorErr := errors.New("real dial error")
	var attempt atomic.Int32

	f, err := netproxy.Forward("example.com:5432", func(ctx context.Context, network, addr string) (net.Conn, error) {
		if attempt.Add(1) == 1 {
			return nil, priorErr
		}
		close(dialStarted)
		<-ctx.Done()
		dialEnded <- ctx.Err()
		return nil, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}

	localAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(f.LocalPort()))

	// First connection records priorErr in DialErr.
	c1, err := net.Dial("tcp", localAddr)
	if err != nil {
		t.Fatal(err)
	}
	io.ReadAll(c1)
	c1.Close()
	if got := f.DialErr(); !errors.Is(got, priorErr) {
		t.Fatalf("DialErr = %v, want %v", got, priorErr)
	}

	// Second connection blocks in dial; Close must cancel its ctx and not clobber DialErr.
	c2, err := net.Dial("tcp", localAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()

	select {
	case <-dialStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("in-flight dial did not start")
	}

	if err := f.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("second Close should be idempotent and return nil, got %v", err)
	}

	select {
	case err := <-dialEnded:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("in-flight dial ctx err = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("in-flight dial was not cancelled by Close")
	}

	if got := f.DialErr(); !errors.Is(got, priorErr) {
		t.Fatalf("Close overwrote DialErr: got %v, want %v", got, priorErr)
	}
}
