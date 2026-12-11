package redis

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/host/hosttest"

	"github.com/egoist/mygo/ui"
)

// A subscription or MONITOR the network ended starts again once the
// computer is online; one the user stopped stays stopped.
func TestPubSubRestartsWhenOnline(t *testing.T) {
	a := hosttest.NewFakeHost(t)
	cn := a.AddConn(db.Config{ID: "r", Name: "Cache", Engine: db.Redis, Env: db.Production})
	r := &Tab{a: a, conn: cn}
	tt := ui.NewTester(a.View, 400, 200)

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

	r.pubsub.listenIn = "news orders.*"
	r.listen()
	r.runMonitor()
	testutil.WaitFor(t, tt, "both to fail", func() bool {
		return r.pubsub.cancel == nil && r.pubsub.err != "" && r.monitor.cancel == nil && r.monitor.err != ""
	})
	r.pubsub.listenIn = "typed since"
	r.Online()
	if r.pubsub.cancel == nil || r.pubsub.listening != "news orders.*" {
		t.Fatalf("the subscription did not start again: listening %q", r.pubsub.listening)
	}
	if r.pubsub.listenIn != "typed since" {
		t.Fatalf("what was typed since became %q", r.pubsub.listenIn)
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
	r := &Tab{a: a, conn: cn}
	tt := ui.NewTester(a.View, 400, 200)

	subscribe = func(_ *db.KV, _ context.Context, _, _ []string, _ func(db.PubSubMessage)) error {
		panic("subscribe boom")
	}
	monitor = func(_ *db.KV, _ context.Context, _ func(db.MonitorLine)) error {
		panic("monitor boom")
	}
	t.Cleanup(func() { subscribe, monitor = (*db.KV).Subscribe, (*db.KV).Monitor })

	r.pubsub.listenIn = "news"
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
