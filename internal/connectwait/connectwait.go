// Package connectwait gives connecting its time limits, which a server
// that asks the user something lifts: a gateway's approval in a browser,
// an SSH server's question, a security key to touch. Until then a limit
// ends the connect as context.WithTimeout would.
package connectwait

import (
	"context"
	"sync"
	"time"
)

// Longest is how long a connect may wait once lifted: someone may approve
// it later, but a server that never answers does not hold it for ever.
const Longest = 30 * time.Minute

type key struct{}

// clock is a limit that Lift moves to Longest from then. It is a context
// of its own so that its Deadline, which drivers and SSH read to set
// their sockets' deadlines, moves with it.
type clock struct {
	parent context.Context
	outer  *clock // the limit around this one, lifted with it
	done   chan struct{}

	mu       sync.Mutex
	deadline time.Time
	timer    *time.Timer
	err      error
	lifted   bool
}

// Context returns a context that ends d from now, when parent ends, or,
// once Lift was called with it or a context made from it, Longest after
// that. Lift also lifts the limits of Context calls around it.
func Context(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	c := &clock{parent: parent, done: make(chan struct{}), deadline: time.Now().Add(d)}
	c.outer, _ = parent.Value(key{}).(*clock)
	c.mu.Lock()
	c.timer = time.AfterFunc(d, c.expire)
	c.mu.Unlock()
	stop := context.AfterFunc(parent, func() { c.end(parent.Err()) })
	return c, func() {
		stop()
		c.end(context.Canceled)
	}
}

// Lift gives the limits ctx is under Longest from now, once; a limit that
// ended stays ended. It does nothing under none.
func Lift(ctx context.Context) {
	for c, _ := ctx.Value(key{}).(*clock); c != nil; c = c.outer {
		c.lift()
	}
}

func (c *clock) lift() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.liftLocked()
}

func (c *clock) liftLocked() {
	if c.lifted || c.err != nil {
		return
	}
	c.lifted = true
	c.deadline = time.Now().Add(Longest)
	c.timer.Reset(Longest)
}

// expire ends the limit at its deadline, unless a Lift moved it while
// the timer fired, or lifted a limit around it: a prompt shown with the
// outer context, as a Run before command's, then lifts this one too.
// It decides and acts under one hold of c's lock, so a Lift of c in
// between is never lost.
func (c *clock) expire() {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.err != nil, time.Now().Before(c.deadline):
	case c.outerLifted():
		c.liftLocked()
	default:
		c.endLocked(context.DeadlineExceeded)
	}
}

// outerLifted reports whether a limit around c was lifted. It takes only
// the outer clocks' locks, each alone, so expire may hold c's.
func (c *clock) outerLifted() bool {
	for o := c.outer; o != nil; o = o.outer {
		o.mu.Lock()
		lifted := o.lifted
		o.mu.Unlock()
		if lifted {
			return true
		}
	}
	return false
}

func (c *clock) end(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.endLocked(err)
}

func (c *clock) endLocked(err error) {
	if c.err != nil {
		return
	}
	c.err = err
	c.timer.Stop()
	close(c.done)
}

func (c *clock) Deadline() (time.Time, bool) {
	c.mu.Lock()
	d := c.deadline
	c.mu.Unlock()
	if pd, ok := c.parent.Deadline(); ok && pd.Before(d) {
		return pd, true
	}
	return d, true
}

func (c *clock) Done() <-chan struct{} { return c.done }

func (c *clock) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *clock) Value(k any) any {
	if k == (key{}) {
		return c
	}
	return c.parent.Value(k)
}
