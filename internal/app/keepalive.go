package app

import (
	"context"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/ui/dataview"

	"github.com/egoist/mygo/ui"
)

// keepAliveInterval is how often a connection's idle sessions are
// pinged; tests replace it, as SQLite, which they use, never is.
var keepAliveInterval = connection.KeepAliveInterval

// keepConnectionsAlive pings, off the main thread, the idle sessions of
// each connection with keep-alive on whose next check is due
// (db.DB.KeepAlive), and wakes the frame loop when the next one is. The
// interval is read each time, so an edit applies at once. While the
// system is offline nothing is pinged, and after a wake the interval
// starts again (restartIdleClocksAfterWake): the wake's own check decides
// first what became of the connections. A failed ping is not reported:
// the next statement meets the lost connection, and a transaction lost
// with it, as without keep-alive.
func (a *App) keepConnectionsAlive(c *ui.Context) {
	next := time.Duration(-1)
	for _, cn := range a.conns {
		interval := keepAliveInterval(&cn.Config)
		d := cn.DB()
		if cn.Status != connection.StatusConnected || interval <= 0 || d == nil || a.offline {
			cn.KeepAliveAt = time.Time{}
			continue
		}
		if cn.KeepAliveRunning {
			continue
		}
		if cn.KeepAliveAt.IsZero() || cn.KeepAliveAt.Sub(a.now) > interval {
			cn.KeepAliveAt = a.now.Add(interval) // just connected, or the interval shortened
		}
		if wait := cn.KeepAliveAt.Sub(a.now); wait > 0 {
			if next < 0 || wait < next {
				next = wait
			}
			continue
		}
		cn.KeepAliveRunning = true
		go func() {
			wait := interval
			// After a panic too, which RecoverBackground reports first.
			defer a.Post(func() {
				cn.KeepAliveRunning = false
				if cn.DB() == d {
					cn.KeepAliveAt = a.now.Add(wait)
				}
				a.invalidate()
			})
			defer dataview.RecoverBackground(a.Post, a.ShowReport, nil)
			wait, _ = d.KeepAlive(context.Background(), interval)
		}()
	}
	if next > 0 {
		c.After(next)
	}
}
