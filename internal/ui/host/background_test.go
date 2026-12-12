package host

import (
	"os"
	"strings"
	"testing"

	"dgopher/internal/ui/widgets"
)

func TestGoAndRecoverBackground(t *testing.T) {
	loggedCh := make(chan string, 16)
	panicLog.SetOutput(captureWriter(loggedCh))
	t.Cleanup(func() { panicLog.SetOutput(os.Stderr) })

	// Normal execution runs fn without reporting anything.
	ran := make(chan struct{})
	Go(func(fn func()) { fn() }, func(r widgets.ErrorReport) {
		t.Errorf("normal Go reported error: %+v", r)
	}, func() { close(ran) })
	<-ran

	// A panic inside Go is recovered, redacted, logged, and shown via post.
	shown := make(chan widgets.ErrorReport, 1)
	Go(func(fn func()) { fn() }, func(r widgets.ErrorReport) { shown <- r }, func() {
		panic("dial postgres://u:s3cr3t@h/db failed\nsecond line")
	})
	r := <-shown
	line := <-loggedCh
	if r.Title != "Something went wrong" ||
		!strings.Contains(r.Hint, "dial postgres://u:") ||
		strings.Contains(r.Hint, "second line") ||
		!strings.Contains(r.Detail, "second line") ||
		!strings.Contains(r.Detail, "goroutine") ||
		strings.Contains(r.Hint+r.Detail, "s3cr3t") {
		t.Fatalf("unexpected panic report: %+v", r)
	}
	if !strings.Contains(line, "background task: panic:") || strings.Contains(line, "s3cr3t") {
		t.Fatalf("unexpected panic log: %q", line)
	}

	// nil post and nil show recover cleanly without re-panicking.
	Go(nil, nil, func() {
		panic("nil post and show secret postgres://u:topsecret@h/db")
	})
	line = <-loggedCh
	if !strings.Contains(line, "nil post and show secret postgres://u:") || strings.Contains(line, "topsecret") {
		t.Fatalf("unexpected nil post/show panic log: %q", line)
	}

	// nil post with non-nil show and reset recovers cleanly without calling either.
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer RecoverBackground(nil, func(widgets.ErrorReport) { t.Error("show must not run when post is nil") }, func() { t.Error("reset must not run when post is nil") })
		panic("nil post only")
	}()
	<-done
	line = <-loggedCh
	if !strings.Contains(line, "nil post only") {
		t.Fatalf("unexpected nil post panic log: %q", line)
	}

	// non-nil post with nil show skips show and still runs reset.
	resetDone := make(chan struct{})
	go func() {
		defer RecoverBackground(func(fn func()) { fn() }, nil, func() { close(resetDone) })
		panic("nil show with reset")
	}()
	<-resetDone
	line = <-loggedCh
	if !strings.Contains(line, "nil show with reset") {
		t.Fatalf("unexpected nil show panic log: %q", line)
	}
}

type captureWriter chan string

func (w captureWriter) Write(p []byte) (int, error) {
	w <- string(p)
	return len(p), nil
}
