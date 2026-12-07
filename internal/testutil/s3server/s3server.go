// Package s3server runs a local S3 server for the cloud storage tests:
// rclone's, serving a temporary folder, each top-level folder a bucket.
// It needs rclone on PATH (the dev shell has it) and skips without it.
package s3server

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// KeyID and Secret are the server's only keys; throwaway, as its data.
const (
	KeyID  = "dgopher-test"
	Secret = "dgopher-test-secret"
	Region = "us-east-1"
)

// Server is a running S3 server.
type Server struct {
	// Endpoint is host:port, as DuckDB's ENDPOINT takes it, over plain HTTP.
	Endpoint string
	// Root is the folder served: Root/<bucket>/<key>.
	Root string
}

// Start serves an empty folder until the test ends. It skips the test
// unless DGOPHER_IT is set and rclone is on PATH.
func Start(t testing.TB) *Server {
	t.Helper()
	if os.Getenv("DGOPHER_IT") == "" {
		t.Skip("set DGOPHER_IT=1 to run against a local S3 server")
	}
	rclone, err := exec.LookPath("rclone")
	if err != nil {
		t.Skip("rclone is not on PATH: run the tests in the dev shell (nix develop)")
	}
	port, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Endpoint: net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), Root: t.TempDir()}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, rclone, "serve", "s3", "--addr", s.Endpoint,
		"--auth-key", KeyID+","+Secret, "--config", os.DevNull, s.Root)
	cmd.Env = append(os.Environ(), "RCLONE_CONFIG="+os.DevNull)
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		_ = cmd.Wait()
	})
	if err := waitListening(s.Endpoint, 10*time.Second); err != nil {
		t.Fatalf("rclone serve s3: %v", err)
	}
	return s
}

// Bucket makes a bucket and returns its URL, "s3://name/".
func (s *Server) Bucket(t testing.TB, name string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(s.Root, name), 0o755); err != nil {
		t.Fatal(err)
	}
	return "s3://" + name + "/"
}

// Path is where an object of a bucket is kept on disk, its folders made,
// for a test to write it with DuckDB's COPY or os.WriteFile.
func (s *Server) Path(t testing.TB, bucket, key string) string {
	t.Helper()
	p := filepath.Join(s.Root, bucket, filepath.FromSlash(key))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// SecretSQL is a DuckDB secret for the server's buckets.
func (s *Server) SecretSQL(name string) string {
	return fmt.Sprintf("CREATE OR REPLACE SECRET %s (TYPE s3, KEY_ID '%s', SECRET '%s', REGION '%s', ENDPOINT '%s', URL_STYLE 'path', USE_SSL false)",
		name, KeyID, Secret, Region, s.Endpoint)
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func waitListening(addr string, within time.Duration) error {
	deadline := time.Now().Add(within)
	for {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			return c.Close()
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
}
