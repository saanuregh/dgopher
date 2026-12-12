package app

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/ui/host"
)

// job is work running on a connection, as Run SQL File or an import:
// quitting, disconnecting and deleting the connection list it with what
// stopping it loses, then stop it. done closes once it ended.
type job struct {
	conn   *connection.Conn
	title  string
	cancel context.CancelFunc
	done   chan struct{}
	// stopWait is how much longer than jobStopWait it may take to end
	// once stopped.
	stopWait time.Duration
}

// jobStopWait is how long disconnecting and quitting wait for the jobs
// they stop to end, rolling back what they left open, before the
// connections close. A variable so tests can shorten it.
var jobStopWait = 10 * time.Second

// jobTracker follows the work under way: the jobs running on connections
// (StartJob), which end on other goroutines, and the background work
// (Background) the status bar shows.
type jobTracker struct {
	mu   sync.Mutex
	list []*job
	// working counts the background work under way, and busySince is
	// when the app last began to work: the status bar shows work once it
	// has gone on a moment.
	working   atomic.Int64
	busySince time.Time
	// busyShown is when the bar of the work last showed, which keeps it
	// up a moment.
	busyShown time.Time
	// releaseRunning ends keepRunning's hold, nil while none is held;
	// runningMu guards it.
	runningMu      sync.Mutex
	releaseRunning func()
}

// StartJob registers a job, as host.Base says.
func (a *App) StartJob(cn *connection.Conn, title string, cancel context.CancelFunc) (finish func()) {
	return a.startJobWaiting(cn, title, cancel, 0)
}

// startJobWaiting is StartJob for a job that may take stopWait more than
// jobStopWait to end once stopped, as a restore running steps after.
func (a *App) startJobWaiting(cn *connection.Conn, title string, cancel context.CancelFunc, stopWait time.Duration) (finish func()) {
	j := &job{conn: cn, title: title, cancel: cancel, done: make(chan struct{}), stopWait: stopWait}
	a.jobs.mu.Lock()
	a.jobs.list = append(a.jobs.list, j)
	a.jobs.mu.Unlock()
	host.Go(a.Post, a.ShowReport, a.followJobs)
	var once sync.Once
	return func() {
		once.Do(func() {
			a.jobs.mu.Lock()
			a.jobs.list = slices.DeleteFunc(a.jobs.list, func(x *job) bool { return x == j })
			a.jobs.mu.Unlock()
			host.Go(a.Post, a.ShowReport, a.followJobs)
			close(j.done)
		})
	}
}

// followJobs holds keepRunning while any job runs and releases it after
// the last one ends, so a long import runs at full speed with the window
// hidden. It runs in its own goroutine: keepRunning waits for the main
// thread, which may be waiting for jobs.mu, and a.Post would not do, as
// frames stop while the window is hidden. jobs.runningMu makes the calls take
// turns, and each acts on the job list as it is then.
func (a *App) followJobs() {
	if a.system.keepRunning == nil {
		return
	}
	a.jobs.runningMu.Lock()
	defer a.jobs.runningMu.Unlock()
	running := len(a.runningJobs()) > 0
	switch {
	case running && a.jobs.releaseRunning == nil:
		a.jobs.releaseRunning = a.system.keepRunning("Running a job")
	case !running && a.jobs.releaseRunning != nil:
		a.jobs.releaseRunning()
		a.jobs.releaseRunning = nil
	}
}

// runningJobs lists the jobs running, on every connection.
func (a *App) runningJobs() []*job {
	a.jobs.mu.Lock()
	defer a.jobs.mu.Unlock()
	return slices.Clone(a.jobs.list)
}

// jobsOf lists the jobs running on the connections given.
func (a *App) jobsOf(conns ...*connection.Conn) []*job {
	var out []*job
	for _, j := range a.runningJobs() {
		if slices.Contains(conns, j.conn) {
			out = append(out, j)
		}
	}
	return out
}

// stopJobs cancels jobs, then waits for them to end, up to jobStopWait in
// all, and the longest stopWait of theirs more.
func stopJobs(jobs []*job) {
	wait := jobStopWait
	for _, j := range jobs {
		j.cancel()
		wait = max(wait, jobStopWait+j.stopWait)
	}
	timeout := time.After(wait)
	for _, j := range jobs {
		select {
		case <-j.done:
		case <-timeout:
			return
		}
	}
}
