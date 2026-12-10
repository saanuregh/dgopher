package db

import (
	"context"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"reflect"
	"testing"

	"dgopher/internal/netproxy/proxytest"
	"dgopher/internal/sshtunnel"
	"dgopher/internal/sshtunnel/sshtest"

	"golang.org/x/crypto/ssh"
)

// echoServer answers each connection with what it reads.
func echoServer(t *testing.T) string {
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
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	return l.Addr().String()
}

func checkEcho(t *testing.T, dial func(context.Context, string) (net.Conn, error), addr string) {
	t.Helper()
	c, err := dial(context.Background(), addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 4)
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != "ping" {
		t.Fatalf("read %q, want ping", got)
	}
}

func TestDialerDialsDirectly(t *testing.T) {
	addr := echoServer(t)
	dial, tunnel, err := dialRoute(context.Background(), &Config{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if tunnel != nil {
		t.Fatal("a tunnel without SSH")
	}
	checkEcho(t, dial, addr)
}

func TestDialerUsesSSHTunnel(t *testing.T) {
	addr := echoServer(t)
	s := sshtest.Start(t, "secret", nil)
	known := filepath.Join(t.TempDir(), "known_hosts")
	if err := sshtunnel.Trust(known, s.Addr, s.HostKey.PublicKey()); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{SSH: SSHConfig{Enabled: true, Host: s.Host, Port: s.Port, User: "tester", Password: "secret"}}
	dial, tunnel, err := dialRoute(context.Background(), cfg, []string{known})
	if err != nil {
		t.Fatal(err)
	}
	if tunnel == nil {
		t.Fatal("no tunnel under SSH")
	}
	defer tunnel.Close()
	checkEcho(t, dial, addr)
}

// An SSH server's keyboard-interactive questions, as Warpgate's approval,
// show with the connect's prompts, at the SSH stage, and their answers
// log in; without prompts the login is not offered.
func TestDialerAsksKeyboardInteractive(t *testing.T) {
	addr := echoServer(t)
	s := sshtest.StartKeyboardInteractive(t, func(challenge ssh.KeyboardInteractiveChallenge) error {
		answers, err := challenge("Warpgate authentication", "Approve: https://warpgate.example.com/x", []string{"One-time password: ", "Press Enter when done: "}, []bool{true, true})
		if err != nil || len(answers) != 2 || answers[0] != "123456" {
			return fmt.Errorf("answers %q: %v", answers, err)
		}
		return nil
	})
	known := filepath.Join(t.TempDir(), "known_hosts")
	if err := sshtunnel.Trust(known, s.Addr, s.HostKey.PublicKey()); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{SSH: SSHConfig{Enabled: true, Host: s.Host, Port: s.Port, User: "alice:cache"}}
	var seen []ConnectPrompt
	ask := func(_ context.Context, p ConnectPrompt) ([]string, error) {
		seen = append(seen, p)
		return []string{"123456", ""}, nil
	}
	dial, tunnel, err := dialRoute(WithConnectPrompts(context.Background(), ask), cfg, []string{known})
	if err != nil {
		t.Fatal(err)
	}
	defer tunnel.Close()
	checkEcho(t, dial, addr)
	want := ConnectPrompt{Stage: StageSSH, Name: "Warpgate authentication", Instruction: "Approve: https://warpgate.example.com/x",
		Questions: []PromptQuestion{{Text: "One-time password: ", Echo: true}, {Text: "Press Enter when done: ", Echo: true}}}
	if len(seen) != 1 || !reflect.DeepEqual(seen[0], want) {
		t.Fatalf("prompts %+v", seen)
	}
	if _, _, err := dialRoute(context.Background(), cfg, []string{known}); err == nil {
		t.Fatal("logged in without prompts")
	}
}

func TestDialerUsesProxy(t *testing.T) {
	addr := echoServer(t)
	p := proxytest.SOCKS5(t, "u", "p")
	cfg := &Config{Proxy: ProxyConfig{Kind: p.Kind, Host: p.Host, Port: p.Port, User: p.User, Password: p.Password}}
	dial, tunnel, err := dialRoute(context.Background(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if tunnel != nil {
		t.Fatal("a tunnel without SSH")
	}
	checkEcho(t, dial, addr)
	cfg.Proxy.Password = "wrong"
	dial, _, _ = dialRoute(context.Background(), cfg, nil)
	if _, err := dial(context.Background(), addr); err == nil {
		t.Fatal("dialed through the proxy with a wrong password")
	}
}
