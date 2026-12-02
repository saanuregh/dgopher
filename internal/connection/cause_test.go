package connection

import (
	"errors"
	"fmt"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/sshtunnel"
)

// Fail keeps why the connection failed: its text and kind as before, and
// where on the route it happened and an SSH server's key in it, which the
// text alone does not tell; Reset forgets it.
func TestConnKeepsAndClearsCause(t *testing.T) {
	hk := &sshtunnel.HostKeyError{Host: "bastion:22", Fingerprint: "SHA256:x"}
	cn := &Conn{}
	cn.Fail(fmt.Errorf("ssh: %w", hk))
	if cn.Cause == nil || cn.Cause.Error() != cn.Err || cn.Cause.Kind != db.ProblemSSHHostKey || cn.Cause.Hop != db.StageSSH {
		t.Fatalf("kept %+v, err %q", cn.Cause, cn.Err)
	}
	var got *sshtunnel.HostKeyError
	if !errors.As(cn.Cause, &got) || got != hk {
		t.Fatalf("the host key is not reachable: %v", got)
	}
	cn.Fail(errors.New("plain"))
	if errors.As(cn.Cause, &got) || cn.Cause.Error() != "plain" {
		t.Fatalf("a later failure keeps the earlier's key: %+v", cn.Cause)
	}
	cn.Reset()
	if cn.Cause != nil {
		t.Fatalf("Reset kept %+v", cn.Cause)
	}
}
