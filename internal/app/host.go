package app

import (
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/settings"
	"dgopher/internal/ui/dashboard"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/designer"
	"dgopher/internal/ui/er"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/modelview"
	"dgopher/internal/ui/mongo"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/redis"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// The app is the host of the feature packages: what they need of it, as
// their Host interfaces say.

func (a *App) Settings() *settings.Settings { return &a.settings }

func (a *App) TrackSettings() uint64 { return a.settingsVer.Get() }

func (a *App) Online() bool { return !a.offline.Get() }

func (a *App) Disconnect(cn *connection.Conn) { a.askDisconnect(cn) }

// setOnline keeps what the system says of the network; back online, the
// Redis tabs start again what the network stopped, the MongoDB
// collections read again what it failed, and the server connections are
// checked (checkConnectionsBackOnline).
func (a *App) setOnline(online bool) {
	back := online && a.offline.Peek()
	a.offline.Set(!online)
	if !back {
		return
	}
	for _, t := range a.everyTab() {
		switch t := t.(type) {
		case *redis.Tab:
			t.Online()
		case *mongo.CollectionTab:
			t.Online()
		}
	}
	a.checkConnectionsBackOnline()
}

func (a *App) Layout() *widgets.Layout { return a.layout }

// Now returns the UI clock's current time when a window is mounted, else
// time.Now().
func (a *App) Now() time.Time {
	if c := a.activeWakeCtx(); c != nil {
		return c.Now()
	}
	return time.Now()
}

func (a *App) RequestFocus(target host.FocusTarget) {
	a.focusedWindow().requestFocus(target)
}

func (a *App) FocusRequest() host.FocusReq {
	return a.focusedWindow().focusWant.Get()
}

func (a *App) ClearFocus(seq uint64) {
	a.focusedWindow().clearFocus(seq)
}

func (a *App) TrackConn(cn *connection.Conn) uint64 {
	if cn == nil {
		return 0
	}
	return a.ensureConnSig(cn).Get()
}

func (a *App) Dialogs() *dataview.Dialogs { return &a.data }

func (a *App) Toast(text, action string, run func()) {
	a.toast(text, action, run)
	// Without its action, which is the toast's own moment's, as an Undo.
	a.note(notification{title: text})
}

// toast shows text, with a button doing run when action is set, without
// a notification.
func (a *App) toast(text, action string, run func()) {
	a.addToast(pendingToast{text: text, action: action, run: run})
}

// addToast sends tst directly to the focused window's UI context when mounted,
// or queues it for flushToasts on mount.
func (a *App) addToast(tst pendingToast) {
	if w := a.focusedWindow(); w != nil && w.ctx != nil {
		showToastIn(w.ctx, tst)
		return
	}
	a.toasts = append(a.toasts, tst)
}

// flushToasts sends any pre-mount queued toasts to the focused window once mounted.
func (a *App) flushToasts() {
	if len(a.toasts) == 0 {
		return
	}
	w := a.focusedWindow()
	if w == nil || w.ctx == nil {
		return
	}
	list := a.toasts
	a.toasts = nil
	for _, tst := range list {
		showToastIn(w.ctx, tst)
	}
}

func showToastIn(c *ui.Context, tst pendingToast) {
	switch {
	case tst.life != 0:
		c.AddToast(ui.Toast{ID: tst.id, Title: tst.text, Timeout: tst.life, Action: tst.action, OnAction: tst.run})
	case tst.action != "":
		c.ToastAction(tst.text, tst.action, tst.run)
	default:
		c.Toast(tst.text)
	}
}

func (a *App) AskDiscard(title, reason, action string, onDiscard func()) {
	a.closing.Set(&closeRequest{open: ui.NewSignal(true), title: title, reason: reason, action: action, onClose: onDiscard})
}

func (a *App) AskPending(n int, apply, discard, cancel func()) {
	a.pending.Set(&pendingAsk{open: ui.NewSignal(true), n: n, apply: apply, discard: discard, cancel: cancel})
}

func (a *App) ActivateTab(match func(widgets.Tab) bool) bool {
	_, ok := a.findTab(match)
	return ok
}

func (a *App) QueryDialogs() *query.Dialogs { return &a.queries }

var (
	_ host.Base      = (*App)(nil)
	_ dataview.Host  = (*App)(nil)
	_ designer.Host  = (*App)(nil)
	_ er.Host        = (*App)(nil)
	_ query.Host     = (*App)(nil)
	_ redis.Host     = (*App)(nil)
	_ mongo.Host     = (*App)(nil)
	_ dashboard.Host = (*App)(nil)
	_ modelview.Host = (*App)(nil)
)

// pendingToast is a toast queued before a window mounts (or carrying an
// explicit lifetime/ID).
type pendingToast struct {
	text   string
	action string
	run    func()
	// life is how long the toast shows, the default when zero.
	life time.Duration
	// id names a toast with a life, one per id showing.
	id string
}
