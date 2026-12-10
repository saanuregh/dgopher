package connectwait

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Unlifted, a limit ends as context.WithTimeout would.
func TestEndsAtItsLimit(t *testing.T) {
	ctx, cancel := Context(context.Background(), 50*time.Millisecond)
	defer cancel()
	if d, ok := ctx.Deadline(); !ok || time.Until(d) > 50*time.Millisecond {
		t.Fatalf("deadline %v %v", d, ok)
	}
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("did not end")
	}
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("err %v", ctx.Err())
	}
}

type testKey struct{}

// Lift, from a context made under two limits, moves both, and their
// deadline, to Longest away; once.
func TestLiftMovesEveryLimitAround(t *testing.T) {
	outer, cancelOuter := Context(context.Background(), 80*time.Millisecond)
	defer cancelOuter()
	inner, cancelInner := Context(outer, 60*time.Millisecond)
	defer cancelInner()
	derived := context.WithValue(inner, testKey{}, 1)
	Lift(derived)
	time.Sleep(150 * time.Millisecond)
	if inner.Err() != nil || outer.Err() != nil {
		t.Fatalf("ended after Lift: %v %v", inner.Err(), outer.Err())
	}
	if d, _ := inner.Deadline(); time.Until(d) < Longest-time.Minute {
		t.Fatalf("deadline %v after Lift", time.Until(d))
	}
}

// A limit made inside one that was lifted, as a driver's under a connect
// whose command showed a prompt, does not end at its own deadline.
func TestInnerLimitFollowsLiftedOuter(t *testing.T) {
	outer, cancelOuter := Context(context.Background(), time.Hour)
	defer cancelOuter()
	Lift(outer)
	inner, cancelInner := Context(outer, 50*time.Millisecond)
	defer cancelInner()
	time.Sleep(150 * time.Millisecond)
	if inner.Err() != nil {
		t.Fatalf("inner ended: %v", inner.Err())
	}
}

// The parent's end, and cancel, end the limit with their errors; a limit
// that ended stays ended once lifted.
func TestParentAndCancelEndIt(t *testing.T) {
	parent, stop := context.WithCancel(context.Background())
	ctx, cancel := Context(parent, time.Hour)
	defer cancel()
	stop()
	<-ctx.Done()
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("err %v", ctx.Err())
	}
	Lift(ctx)
	if ctx.Err() == nil {
		t.Fatal("an ended limit was lifted")
	}
	ctx2, cancel2 := Context(context.Background(), time.Hour)
	cancel2()
	if !errors.Is(ctx2.Err(), context.Canceled) {
		t.Fatalf("cancel: %v", ctx2.Err())
	}
}

// Lift under no limit does nothing, and a parent's earlier deadline is the
// one reported.
func TestNoLimitAndEarlierParent(t *testing.T) {
	Lift(context.Background()) // does nothing
	parent, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ctx, cancel2 := Context(parent, time.Hour)
	defer cancel2()
	pd, _ := parent.Deadline()
	if d, _ := ctx.Deadline(); !d.Equal(pd) {
		t.Fatalf("deadline %v, want the parent's %v", d, pd)
	}
}
