package sshtunnel

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"dgopher/internal/sshtunnel/sshtest"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

const testPassword = "secret"

func newSigner(t *testing.T) (ssh.Signer, ed25519.PrivateKey) { return sshtest.NewSigner(t) }

func startServer(t *testing.T, clientKey ssh.PublicKey) *sshtest.Server {
	return sshtest.Start(t, testPassword, clientKey)
}

// startServerWith starts a server with more host keys than its ed25519
// one.
func startServerWith(t *testing.T, clientKey ssh.PublicKey, extraHostKeys ...ssh.Signer) *sshtest.Server {
	return sshtest.Start(t, testPassword, clientKey, extraHostKeys...)
}

func startEcho(t *testing.T) (string, int) {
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
				io.Copy(c, c)
			}()
		}
	}()
	return "127.0.0.1", l.Addr().(*net.TCPAddr).Port
}

func config(s *sshtest.Server) Config {
	return Config{Host: s.Host, Port: s.Port, User: "tester", Password: testPassword}
}

func trustedFile(t *testing.T, s *sshtest.Server) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "nested", "known_hosts")
	if err := Trust(path, s.Addr, s.HostKey.PublicKey()); err != nil {
		t.Fatal(err)
	}
	return path
}

func roundTrip(t *testing.T, addr string, msg string) error {
	c, err := net.Dial("tcp", addr)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte(msg)); err != nil {
		return err
	}
	buf := make([]byte, len(msg))
	if _, err := io.ReadFull(c, buf); err != nil {
		return err
	}
	if string(buf) != msg {
		return fmt.Errorf("got %q want %q", buf, msg)
	}
	return nil
}

func TestUnknownHostThenTrust(t *testing.T) {
	s := startServer(t, nil)
	echoHost, echoPort := startEcho(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "known_hosts")
	missing := filepath.Join(dir, "missing")

	_, err := Open(context.Background(), config(s), echoHost, echoPort, []string{missing, path})
	var hostKeyErr *HostKeyError
	if !errors.As(err, &hostKeyErr) {
		t.Fatalf("want HostKeyError, got %v", err)
	}
	if hostKeyErr.Mismatch || hostKeyErr.Host != s.Addr || hostKeyErr.Fingerprint != ssh.FingerprintSHA256(s.HostKey.PublicKey()) {
		t.Fatalf("unexpected error contents: %+v", hostKeyErr)
	}

	if err := Trust(path, hostKeyErr.Host, hostKeyErr.Key); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 { // Windows has no Unix modes
		t.Fatalf("known_hosts mode: %v %v", info, err)
	}
	if dirInfo, _ := os.Stat(filepath.Dir(path)); runtime.GOOS != "windows" && dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", dirInfo.Mode().Perm())
	}

	tunnel, err := Open(context.Background(), config(s), echoHost, echoPort, []string{missing, path})
	if err != nil {
		t.Fatal(err)
	}
	defer tunnel.Close()
	if tunnel.LocalAddr() != net.JoinHostPort("127.0.0.1", strconv.Itoa(tunnel.LocalPort())) {
		t.Fatalf("addr %s port %d", tunnel.LocalAddr(), tunnel.LocalPort())
	}

	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for i := range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- roundTrip(t, tunnel.LocalAddr(), fmt.Sprintf("hello %d %s", i, bytes.Repeat([]byte("x"), 50000)))
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
}

func TestMismatchedHostKey(t *testing.T) {
	s := startServer(t, nil)
	other, _ := newSigner(t)
	path := filepath.Join(t.TempDir(), "known_hosts")
	if err := Trust(path, s.Addr, other.PublicKey()); err != nil {
		t.Fatal(err)
	}
	_, err := Open(context.Background(), config(s), "127.0.0.1", 1, []string{path})
	var hostKeyErr *HostKeyError
	if !errors.As(err, &hostKeyErr) || !hostKeyErr.Mismatch {
		t.Fatalf("want mismatch HostKeyError, got %v", err)
	}
}

func TestWrongPassword(t *testing.T) {
	s := startServer(t, nil)
	cfg := config(s)
	cfg.Password = "wrong"
	_, err := Open(context.Background(), cfg, "127.0.0.1", 1, []string{trustedFile(t, s)})
	var hostKeyErr *HostKeyError
	if err == nil || errors.As(err, &hostKeyErr) {
		t.Fatalf("want auth error, got %v", err)
	}
}

func TestNoAuthMethod(t *testing.T) {
	_, err := Open(context.Background(), Config{Host: "127.0.0.1", User: "u"}, "127.0.0.1", 1, nil)
	if err == nil {
		t.Fatal("want error")
	}
}

func TestKeyFileAuth(t *testing.T) {
	clientSigner, clientPriv := newSigner(t)
	s := startServer(t, clientSigner.PublicKey())
	echoHost, echoPort := startEcho(t)

	for _, passphrase := range []string{"", "pass phrase"} {
		var block *pem.Block
		var err error
		if passphrase == "" {
			block, err = ssh.MarshalPrivateKey(clientPriv, "")
		} else {
			block, err = ssh.MarshalPrivateKeyWithPassphrase(clientPriv, "", []byte(passphrase))
		}
		if err != nil {
			t.Fatal(err)
		}
		keyPath := filepath.Join(t.TempDir(), "id_ed25519")
		if err := os.WriteFile(keyPath, pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg := Config{Host: s.Host, Port: s.Port, User: "tester", KeyPath: keyPath, KeyPassphrase: passphrase}
		tunnel, err := Open(context.Background(), cfg, echoHost, echoPort, []string{trustedFile(t, s)})
		if err != nil {
			t.Fatalf("passphrase %q: %v", passphrase, err)
		}
		if err := roundTrip(t, tunnel.LocalAddr(), "key auth"); err != nil {
			t.Error(err)
		}
		tunnel.Close()
	}
}

func TestCloseIdempotent(t *testing.T) {
	s := startServer(t, nil)
	echoHost, echoPort := startEcho(t)
	tunnel, err := Open(context.Background(), config(s), echoHost, echoPort, []string{trustedFile(t, s)})
	if err != nil {
		t.Fatal(err)
	}
	held, err := net.Dial("tcp", tunnel.LocalAddr())
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := roundTrip(t, tunnel.LocalAddr(), "before close"); err != nil {
		t.Fatal(err)
	}
	if err := tunnel.Close(); err != nil {
		t.Fatal(err)
	}
	if err := tunnel.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-tunnel.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Done not closed")
	}
	if tunnel.Err() != nil {
		t.Fatalf("Err after Close: %v", tunnel.Err())
	}
	if c, err := net.Dial("tcp", tunnel.LocalAddr()); err == nil {
		c.Close()
		t.Fatal("listener still accepts after Close")
	}
	held.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := held.Read(make([]byte, 1)); err == nil {
		t.Fatal("held connection still open after Close")
	}
}

func TestServerGoneClosesTunnel(t *testing.T) {
	old := keepaliveInterval
	keepaliveInterval = 50 * time.Millisecond
	t.Cleanup(func() { keepaliveInterval = old })

	s := startServer(t, nil)
	tunnel, err := Open(context.Background(), config(s), "127.0.0.1", 1, []string{trustedFile(t, s)})
	if err != nil {
		t.Fatal(err)
	}
	defer tunnel.Close()
	time.Sleep(150 * time.Millisecond)
	select {
	case <-tunnel.Done():
		t.Fatalf("tunnel stopped early: %v", tunnel.Err())
	default:
	}
	s.Stop()
	select {
	case <-tunnel.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("tunnel did not notice server going away")
	}
	if tunnel.Err() == nil {
		t.Fatal("want non-nil Err")
	}
}

func TestOpenRespectsContext(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			defer c.Close() // silent server: never sends a banner
		}
	}()
	port := l.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = Open(ctx, Config{Host: "127.0.0.1", Port: port, User: "u", Password: "p"}, "127.0.0.1", 1, nil)
	if err == nil || time.Since(start) > 3*time.Second {
		t.Fatalf("want quick error, got %v after %v", err, time.Since(start))
	}
}

// A host known by its ed25519 key, which also has an RSA one that the
// client would otherwise ask for first, is not taken for a changed key.
func TestKnownKeyTypeIsAskedFor(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rsaSigner, err := ssh.NewSignerFromKey(rsaKey)
	if err != nil {
		t.Fatal(err)
	}
	s := startServerWith(t, nil, rsaSigner)
	known := filepath.Join(t.TempDir(), "known_hosts")
	if err := Trust(known, s.Addr, s.HostKey.PublicKey()); err != nil {
		t.Fatal(err)
	}
	echoHost, echoPort := startEcho(t)
	tun, err := Open(context.Background(), config(s), echoHost, echoPort, []string{known})
	if err != nil {
		t.Fatalf("a known host refused: %v", err)
	}
	tun.Close()
}

// Connect forwards no port: Dial reaches each address through the
// server, and its connections close with the tunnel.
func TestConnectDials(t *testing.T) {
	s := startServer(t, nil)
	echoHost, echoPort := startEcho(t)
	tunnel, err := Connect(context.Background(), config(s), []string{trustedFile(t, s)})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := tunnel.Dial(context.Background(), net.JoinHostPort(echoHost, strconv.Itoa(echoPort)))
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte("through ssh")
	if _, err := conn.Write(msg); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(msg))
	if _, err := io.ReadFull(conn, got); err != nil || !bytes.Equal(got, msg) {
		t.Fatalf("read %q: %v", got, err)
	}
	tunnel.Close()
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("a dialed connection stays open after Close")
	}
	if _, err := tunnel.Dial(context.Background(), net.JoinHostPort(echoHost, strconv.Itoa(echoPort))); err == nil {
		t.Fatal("dialed after Close")
	}
}

// keyFile writes a private key to a file of the test.
func keyFile(t *testing.T, priv ed25519.PrivateKey) string {
	t.Helper()
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A tunnel goes through jump hosts in turn, each host key checked: an
// unknown jump is named in the error, and once trusted the tunnel opens.
// The jump host logs in with the key, the SSH host with the password.
func TestJumpHosts(t *testing.T) {
	clientSigner, clientPriv := newSigner(t)
	jump, target := startServer(t, clientSigner.PublicKey()), startServer(t, nil)
	echoHost, echoPort := startEcho(t)
	known := trustedFile(t, target)
	cfg := config(target)
	cfg.KeyPath = keyFile(t, clientPriv)
	cfg.Jumps = []Hop{{Host: jump.Host, Port: jump.Port, User: "tester"}}
	_, err := Open(context.Background(), cfg, echoHost, echoPort, []string{known})
	var hostKeyErr *HostKeyError
	if !errors.As(err, &hostKeyErr) || hostKeyErr.Host != jump.Addr {
		t.Fatalf("an unknown jump host: %v", err)
	}
	if err := Trust(known, jump.Addr, jump.HostKey.PublicKey()); err != nil {
		t.Fatal(err)
	}
	tun, err := Open(context.Background(), cfg, echoHost, echoPort, []string{known})
	if err != nil {
		t.Fatal(err)
	}
	if err := roundTrip(t, tun.LocalAddr(), "through the jump"); err != nil {
		t.Fatal(err)
	}
	tun.Close()
	cfg.Jumps[0].User = ""
	if _, err := Open(context.Background(), cfg, echoHost, echoPort, []string{known}); err == nil {
		t.Fatal("a jump host without a user")
	}
}

// A jump host is offered the key and the agent, never the password of
// the SSH host behind it; without either, the tunnel says what it needs.
func TestJumpHostGetsNoPassword(t *testing.T) {
	_, clientPriv := newSigner(t)
	jump, target := startServer(t, nil), startServer(t, nil)
	echoHost, echoPort := startEcho(t)
	known := trustedFile(t, target)
	if err := Trust(known, jump.Addr, jump.HostKey.PublicKey()); err != nil {
		t.Fatal(err)
	}
	cfg := config(target)
	cfg.KeyPath = keyFile(t, clientPriv)
	cfg.Jumps = []Hop{{Host: jump.Host, Port: jump.Port, User: "tester"}}
	if tun, err := Open(context.Background(), cfg, echoHost, echoPort, []string{known}); err == nil {
		tun.Close()
		t.Fatal("the jump host let in a key it does not know")
	}
	if got := jump.Passwords(); len(got) > 0 {
		t.Fatalf("the jump host was offered %q", got)
	}
	cfg.KeyPath = ""
	_, err := Open(context.Background(), cfg, echoHost, echoPort, []string{known})
	if err == nil || !strings.Contains(err.Error(), "jump host") {
		t.Fatalf("a jump host without a key or the agent: %v", err)
	}
	if got := jump.Passwords(); len(got) > 0 {
		t.Fatalf("the jump host was offered %q", got)
	}
}

// warpgateRounds asks as Warpgate does for its browser approval
// (warpgate-protocol-ssh/src/server/session.rs:2298-2367 at v0.32.0): an
// echoed "Press Enter when done: ", asked again while not approved, the
// approval coming with the given round.
func warpgateRounds(approvedAt int) func(ssh.KeyboardInteractiveChallenge) error {
	return func(challenge ssh.KeyboardInteractiveChallenge) error {
		for round := 1; round <= 3; round++ {
			instruction := "Please verify the SSH authentication request in your browser.\nhttps://warpgate.example.com/@warpgate#/login/9c2e"
			if round > 1 {
				instruction = "[!] Browser authentication was not confirmed, please try again.\n" + instruction
			}
			if _, err := challenge("Warpgate authentication", instruction, []string{"Press Enter when done: "}, []bool{true}); err != nil {
				return err
			}
			if round == approvedAt {
				return nil
			}
		}
		return errors.New("not approved")
	}
}

// askLog answers a server's questions as the user would, and keeps what
// it was asked.
type askLog struct {
	mu     sync.Mutex
	asked  []string
	answer func(round int) ([]string, error)
}

func (l *askLog) ask(ctx context.Context, name, instruction string, questions []string, echo []bool) ([]string, error) {
	l.mu.Lock()
	l.asked = append(l.asked, name+"|"+strings.Join(questions, ",")+"|"+fmt.Sprint(echo))
	round := len(l.asked)
	l.mu.Unlock()
	if _, ok := ctx.Deadline(); !ok {
		return nil, errors.New("no deadline while asking")
	}
	return l.answer(round)
}

// Keyboard-interactive login, Warpgate's browser approval: each round is
// asked, answered, and asked again until approved; a long wait to answer
// outlives the connect's own limit.
func TestKeyboardInteractiveLogin(t *testing.T) {
	s := sshtest.StartKeyboardInteractive(t, warpgateRounds(2))
	l := &askLog{answer: func(round int) ([]string, error) {
		if round == 2 {
			time.Sleep(300 * time.Millisecond)
		}
		return []string{""}, nil
	}}
	cfg := Config{Host: s.Host, Port: s.Port, User: "alice:sessions", Ask: l.ask}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tun, err := Connect(ctx, cfg, []string{trustedFile(t, s)})
	if err != nil {
		t.Fatal(err)
	}
	tun.Close()
	if want := "Warpgate authentication|Press Enter when done: |[true]"; len(l.asked) != 2 || l.asked[0] != want || l.asked[1] != want {
		t.Fatalf("asked %q", l.asked)
	}
}

// Cancelling at the question fails the login; without Ask the method is
// not offered, and the server refuses; a jump host is never asked.
func TestKeyboardInteractiveRefusals(t *testing.T) {
	s := sshtest.StartKeyboardInteractive(t, warpgateRounds(1))
	known := []string{trustedFile(t, s)}
	cancelled := &askLog{answer: func(int) ([]string, error) { return nil, errors.New("cancelled at the question") }}
	if _, err := Connect(context.Background(), Config{Host: s.Host, Port: s.Port, User: "u", Ask: cancelled.ask}, known); err == nil {
		t.Fatal("logged in after a cancel")
	}
	if _, err := Connect(context.Background(), Config{Host: s.Host, Port: s.Port, User: "u", Password: "x"}, known); err == nil ||
		!strings.Contains(err.Error(), "unable to authenticate") {
		t.Fatalf("without Ask: %v", err)
	}

	// The jump host asks too; only the final one may be answered.
	jump := sshtest.StartKeyboardInteractive(t, warpgateRounds(1))
	final := startServer(t, nil)
	asked := &askLog{answer: func(int) ([]string, error) { return []string{""}, nil }}
	_, priv := newSigner(t)
	keyPath := filepath.Join(t.TempDir(), "id")
	block, _ := ssh.MarshalPrivateKey(priv, "")
	os.WriteFile(keyPath, pem.EncodeToMemory(block), 0o600)
	known = []string{trustedFile(t, jump), trustedFile(t, final)}
	_, err := Connect(context.Background(), Config{Host: final.Host, Port: final.Port, User: "u", Password: testPassword, KeyPath: keyPath,
		Jumps: []Hop{{Host: jump.Host, Port: jump.Port, User: "j"}}, Ask: asked.ask}, known)
	if err == nil || len(asked.asked) != 0 {
		t.Fatalf("through a keyboard-interactive jump host: %v, asked %q", err, asked.asked)
	}
}

func TestSSHTunnelRejectsMaliciousHostNames(t *testing.T) {
	signer, priv := newSigner(t)
	pub := signer.PublicKey()
	kp := keyFile(t, priv)

	validHosts := []string{
		"bastion",
		"bastion.example.com",
		"127.0.0.1",
		"::1",
		"2001:db8::1",
		"[::1]",
		"[2001:db8::1]",
	}
	for _, h := range validHosts {
		if err := ValidateHost(h); err != nil {
			t.Errorf("ValidateHost(%q) = %v, want nil", h, err)
		}
	}

	badHosts := []string{
		"",
		"evil.com,victim.com",
		"*",
		"*.example.com",
		"host?",
		"!host",
		"@cert-authority",
		"user@host",
		"|1|abc|def",
		"host\n* ssh-ed25519 AAAA",
		"host\r\n",
		"host\x00",
		"host\x1f",
		"host\x7f",
		"host name",
		" host",
		"[evil.com]",
		"[127.0.0.1]",
		"host[0]",
		"[::1",
		"[::1]:22",
		"evil.com:22",
	}

	dialed := false
	noDial := func(context.Context, string, string) (net.Conn, error) {
		dialed = true
		return nil, errors.New("should not dial")
	}

	for _, h := range badHosts {
		if err := ValidateHost(h); err == nil {
			t.Errorf("ValidateHost(%q) = nil, want error", h)
		}
		dialed = false
		_, err := Connect(context.Background(), Config{Host: h, User: "u", Password: "p", Dial: noDial}, nil)
		if err == nil || dialed {
			t.Errorf("Connect(Host=%q): err=%v dialed=%v, want pre-dial error", h, err, dialed)
		}
		dialed = false
		_, err = Connect(context.Background(), Config{
			Host:     "127.0.0.1",
			User:     "u",
			Password: "p",
			KeyPath:  kp,
			Jumps:    []Hop{{Host: h, User: "j"}},
			Dial:     noDial,
		}, nil)
		if err == nil || dialed {
			t.Errorf("Connect(Jump.Host=%q): err=%v dialed=%v, want pre-dial error", h, err, dialed)
		}
	}

	trustPath := filepath.Join(t.TempDir(), "known_hosts")
	badTrustHosts := []string{
		"",
		"evil.com,victim.com",
		"*",
		"*.example.com",
		"host?",
		"!host",
		"@cert-authority",
		"user@host",
		"|1|abc|def",
		"host\n* ssh-ed25519 AAAA",
		"host\r\n",
		"host\x00",
		"host\x1f",
		"host\x7f",
		"host name",
		" host",
		"[evil.com]",
		"[127.0.0.1]",
		"host[0]",
		"[::1",
		"evil.com,victim.com:22",
		"evil.com:22\n* ssh-ed25519 AAAA",
		"*:22",
		"@cert-authority:22",
		"|1|abc|def:22",
		"[::1]:badport",
		"[::1]:0",
		"[::1]:65536",
		":22",
	}
	for _, h := range badTrustHosts {
		if err := Trust(trustPath, h, pub); err == nil {
			t.Errorf("Trust(%q) = nil, want error", h)
		}
	}
	if _, err := os.Stat(trustPath); !os.IsNotExist(err) {
		t.Fatalf("Trust wrote %s despite invalid hosts", trustPath)
	}

	validTrustHosts := []string{
		"bastion.example.com",
		"bastion.example.com:2222",
		"127.0.0.1:22",
		"::1",
		"[::1]",
		"[::1]:22",
		"[::1]:2222",
	}
	for _, h := range validTrustHosts {
		p := filepath.Join(t.TempDir(), "known_hosts")
		if err := Trust(p, h, pub); err != nil {
			t.Errorf("Trust(%q) failed: %v", h, err)
		}
	}
}

func TestTrustPrependsNewlineWhenMissing(t *testing.T) {
	first, _ := newSigner(t)
	second, _ := newSigner(t)

	path := filepath.Join(t.TempDir(), "known_hosts")
	firstLine := knownhosts.Line([]string{knownhosts.Normalize("first.example.com:22")}, first.PublicKey())
	if err := os.WriteFile(path, []byte(firstLine), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := Trust(path, "second.example.com:2222", second.PublicKey()); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	wantSecond := knownhosts.Line([]string{knownhosts.Normalize("second.example.com:2222")}, second.PublicKey())
	want := firstLine + "\n" + wantSecond + "\n"
	if string(data) != want {
		t.Fatalf("known_hosts =\n%q\nwant\n%q", string(data), want)
	}
	if _, err := knownhosts.New(path); err != nil {
		t.Fatalf("knownhosts.New failed on written file: %v", err)
	}

	// Appending to a file that already ends with '\n' adds no blank line.
	third, _ := newSigner(t)
	if err := Trust(path, "[::1]:2222", third.PublicKey()); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "\n\n") {
		t.Fatalf("unexpected blank line in known_hosts:\n%q", string(data))
	}
	if _, err := knownhosts.New(path); err != nil {
		t.Fatalf("knownhosts.New failed after second append: %v", err)
	}
}
