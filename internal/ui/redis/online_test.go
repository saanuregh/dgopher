package redis

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/host/hosttest"
)

// A subscription or MONITOR the network ended starts again once the
// computer is online; one the user stopped stays stopped.
func TestPubSubRestartsWhenOnline(t *testing.T) {
	a := hosttest.NewFakeHost(t)
	cn := a.AddConn(db.Config{ID: "r", Name: "Cache", Engine: db.Redis, Env: db.Production})
	cn.Store = &db.KV{}
	t.Cleanup(func() { cn.Store = nil })
	r := &Tab{a: a, conn: cn}
	r.initSignals()
	tt := testutil.NewTester(t, a.View, 400, 200)

	var subscribes, monitors atomic.Int32
	dropped := errors.New("connection reset by peer")
	subscribe = func(_ *db.KV, ctx context.Context, channels, patterns []string, _ func(db.PubSubMessage)) error {
		if subscribes.Add(1) == 1 {
			return dropped
		}
		<-ctx.Done()
		return nil
	}
	monitor = func(_ *db.KV, ctx context.Context, _ func(db.MonitorLine)) error {
		if monitors.Add(1) == 1 {
			return dropped
		}
		<-ctx.Done()
		return nil
	}
	t.Cleanup(func() { subscribe, monitor = (*db.KV).Subscribe, (*db.KV).Monitor })

	r.pubsub.listenIn.Set("news orders.*")
	r.listen()
	r.runMonitor()
	testutil.WaitFor(t, tt, "both to fail", func() bool {
		return r.pubsub.cancel == nil && r.pubsub.err.Peek() != "" && r.monitor.cancel == nil && r.monitor.err.Peek() != ""
	})
	r.pubsub.listenIn.Set("typed since")
	r.Online()
	if r.pubsub.cancel == nil || r.pubsub.listening.Peek() != "news orders.*" {
		t.Fatalf("the subscription did not start again: listening %q", r.pubsub.listening.Peek())
	}
	if r.pubsub.listenIn.Peek() != "typed since" {
		t.Fatalf("what was typed since became %q", r.pubsub.listenIn.Peek())
	}
	if r.monitor.cancel == nil || a.Confirm != nil {
		t.Fatalf("MONITOR did not start again without asking: confirm %+v", a.Confirm)
	}
	testutil.WaitFor(t, tt, "both to run", func() bool { return subscribes.Load() == 2 && monitors.Load() == 2 })

	// Stopped by the user: not started again.
	r.pubsub.cancel()
	r.monitor.cancel()
	testutil.WaitFor(t, tt, "both to stop", func() bool { return r.pubsub.cancel == nil && r.monitor.cancel == nil })
	r.Online()
	if r.pubsub.cancel != nil || r.monitor.cancel != nil {
		t.Fatal("a stop of the user's was undone")
	}
}

func hasFeedGoroutine() bool {
	buf := make([]byte, 1<<16)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			return strings.Contains(string(buf[:n]), "(*feed[")
		}
		buf = make([]byte, len(buf)*2)
	}
}

// A panic in subscribe or monitor closes done so the feed goroutine and its
// ticker exit instead of leaking.
func TestPubSubAndMonitorPanicClosesFeed(t *testing.T) {
	a := hosttest.NewFakeHost(t)
	cn := a.AddConn(db.Config{ID: "r", Name: "Cache", Engine: db.Redis, Env: db.Development})
	cn.Store = &db.KV{}
	t.Cleanup(func() { cn.Store = nil })
	r := &Tab{a: a, conn: cn}
	r.initSignals()
	tt := testutil.NewTester(t, a.View, 400, 200)

	subscribe = func(_ *db.KV, _ context.Context, _, _ []string, _ func(db.PubSubMessage)) error {
		panic("subscribe boom")
	}
	monitor = func(_ *db.KV, _ context.Context, _ func(db.MonitorLine)) error {
		panic("monitor boom")
	}
	t.Cleanup(func() { subscribe, monitor = (*db.KV).Subscribe, (*db.KV).Monitor })

	r.pubsub.listenIn.Set("news")
	r.listen()
	r.runMonitor()
	testutil.WaitFor(t, tt, "both panics to recover", func() bool {
		return r.pubsub.cancel == nil && r.monitor.cancel == nil
	})
	deadline := time.Now().Add(time.Second)
	for hasFeedGoroutine() {
		if time.Now().After(deadline) {
			t.Fatal("feed.run goroutine leaked after subscribe/monitor panic")
		}
		time.Sleep(10 * time.Millisecond)
		tt.Frame()
	}

	// A panic inside feed.run's deliver callback is recovered instead of crashing.
	var f feed[int]
	f.keep = 10
	f.add(1)
	done := make(chan struct{})
	close(done)
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		f.run(done, a.Post, a.ShowReport, func([]int) { panic("deliver boom") })
	}()
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("feed.run did not exit after deliver panic")
	}
}

// feed[T] overwrites in O(1) without allocating once full, drains in FIFO
// order across wraparound, and Pub/Sub truncates large payloads to 4 KiB on a
// UTF-8 rune boundary.
func TestFeedRingBufferAndPubSubCap(t *testing.T) {
	a := hosttest.NewFakeHost(t)
	drain := func(f *feed[int]) []int {
		var got []int
		done := make(chan struct{})
		close(done)
		f.run(done, a.Post, a.ShowReport, func(batch []int) { got = append(got, batch...) })
		return got
	}

	var f feed[int]
	f.keep = 4
	for i := range 10 {
		f.add(i)
	}
	if got := drain(&f); !slices.Equal(got, []int{6, 7, 8, 9}) {
		t.Fatalf("wraparound drain: got %v, want [6 7 8 9]", got)
	}
	f.add(10)
	f.add(11)
	if got := drain(&f); !slices.Equal(got, []int{10, 11}) {
		t.Fatalf("post-wrap partial drain: got %v, want [10 11]", got)
	}
	for i := 12; i < 18; i++ {
		f.add(i)
	}
	if got := drain(&f); !slices.Equal(got, []int{14, 15, 16, 17}) {
		t.Fatalf("second wraparound drain: got %v, want [14 15 16 17]", got)
	}

	// Once full, feed.add must not allocate or copy f.keep items per call.
	var bench feed[int]
	bench.keep = 1000
	for i := range bench.keep {
		bench.add(i)
	}
	if allocs := testing.AllocsPerRun(200, func() { bench.add(42) }); allocs > 0 {
		t.Fatalf("feed.add allocated %.1f times per call when full, want 0", allocs)
	}

	// Pub/Sub caps retained message text at 4 KiB on a UTF-8 rune boundary.
	cn := a.AddConn(db.Config{ID: "r", Name: "Cache", Engine: db.Redis, Env: db.Development})
	cn.Store = &db.KV{}
	t.Cleanup(func() { cn.Store = nil })
	r := &Tab{a: a, conn: cn}
	r.initSignals()
	tt := testutil.NewTester(t, a.View, 400, 200)

	const maxBytes = 4 << 10
	longASCII := strings.Repeat("a", 10<<10)
	splitRune := strings.Repeat("x", maxBytes-2) + "😀tail"
	subscribe = func(_ *db.KV, ctx context.Context, _, _ []string, msg func(db.PubSubMessage)) error {
		msg(db.PubSubMessage{Channel: "news", Message: "hello"})
		msg(db.PubSubMessage{Channel: "news", Message: longASCII})
		msg(db.PubSubMessage{Channel: "news", Message: splitRune})
		<-ctx.Done()
		return nil
	}
	t.Cleanup(func() { subscribe = (*db.KV).Subscribe })

	r.listenTo("news")
	testutil.WaitFor(t, tt, "3 pubsub messages", func() bool { return len(r.pubsub.messages.Peek()) == 3 })
	r.pubsub.cancel()
	testutil.WaitFor(t, tt, "pubsub stop", func() bool { return r.pubsub.cancel == nil })

	msgs := r.pubsub.messages.Peek()
	if got := msgs[0].Message; got != "hello" {
		t.Fatalf("short message: got %q, want %q", got, "hello")
	}
	if got := msgs[1].Message; got != strings.Repeat("a", maxBytes)+"…" {
		t.Fatalf("long ASCII message: len=%d suffix=%q, want len=%d with ellipsis", len(got), got[max(0, len(got)-8):], maxBytes+len("…"))
	}
	if got := msgs[2].Message; !utf8.ValidString(got) || got != strings.Repeat("x", maxBytes-2)+"…" {
		t.Fatalf("multi-byte UTF-8 truncation: valid=%v len=%d", utf8.ValidString(got), len(got))
	}
}
