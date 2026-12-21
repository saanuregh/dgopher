package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Started by an ACP agent as its tool relay, the shipped binary runs the
// relay and exits before the app opens anything.
func TestToolRelayExitsBeforeApp(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the dgopher binary")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "dgopher")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	config := filepath.Join(dir, "config")
	if err := os.Mkdir(config, 0o700); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin)
	// Port 1 on loopback refuses the connection, so the relay fails at once.
	// Without a display, an app that started by mistake fails instead of
	// opening a window.
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "DISPLAY=") && !strings.HasPrefix(kv, "WAYLAND_DISPLAY=") {
			env = append(env, kv)
		}
	}
	cmd.Env = append(env,
		"AGENT_CLI_TOOLS=127.0.0.1:1",
		"AGENT_CLI_TOOLS_TOKEN="+strings.Repeat("0", 64),
		"DGOPHER_CONFIG_DIR="+config,
	)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("the relay did not exit: %s", out)
	}
	if err == nil || !strings.Contains(string(out), "agent-cli-connector tool relay: connect to") {
		t.Fatalf("want the relay's connect error, got err %v, output %q", err, out)
	}
	if entries, _ := os.ReadDir(config); len(entries) > 0 {
		t.Fatalf("the app ran before the relay: config dir holds %v", entries)
	}
}
