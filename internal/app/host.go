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
)

// The app is the host of the feature packages: what they need of it, as
// their Host interfaces say.

func (a *App) Settings() *settings.Settings { return &a.settings }

func (a *App) Online() bool { return !a.offline }

func (a *App) Disconnect(cn *connection.Conn) { a.askDisconnect(cn) }

// setOnline keeps what the system says of the network; back online, the
// Redis tabs start again what the network stopped, the MongoDB
// collections read again what it failed, and the server connections are
// checked (checkConnectionsBackOnline).
func (a *App) setOnline(online bool) {
	back := online && a.offline
	a.offline = !online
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

func (a *App) Layout() *widgets.Layout      { return &a.layout }
func (a *App) Now() time.Time               { return a.now }
func (a *App) FocusWant() *host.FocusTarget { return &a.current.focusWant }
func (a *App) Dialogs() *dataview.Dialogs   { return &a.data }

func (a *App) Toast(text, action string, run func()) {
	a.toast(text, action, run)
	// Without its action, which is the toast's own moment's, as an Undo.
	a.note(notification{title: text})
}

// toast shows text, with a button doing run when action is set, without
// a notification.
func (a *App) toast(text, action string, run func()) {
	a.toasts = append(a.toasts, pendingToast{text: text, action: action, run: run})
}

func (a *App) AskDiscard(title, reason, action string, onDiscard func()) {
	a.closing = &closeRequest{open: true, title: title, reason: reason, action: action, onClose: onDiscard}
}

func (a *App) AskPending(n int, apply, discard, cancel func()) {
	a.pending = &pendingAsk{open: true, n: n, apply: apply, discard: discard, cancel: cancel}
}

func (a *App) ActivateTab(match func(widgets.Tab) bool) bool {
	_, ok := a.findTab(match)
	return ok
}

func (a *App) QueryDialogs() *query.Dialogs { return &a.queries }

var (
	_ dataview.Host  = (*App)(nil)
	_ designer.Host  = (*App)(nil)
	_ er.Host        = (*App)(nil)
	_ query.Host     = (*App)(nil)
	_ redis.Host     = (*App)(nil)
	_ mongo.Host     = (*App)(nil)
	_ dashboard.Host = (*App)(nil)
	_ modelview.Host = (*App)(nil)
)

// pendingToast is a toast asked for outside a frame, shown in the next.
type pendingToast struct {
	text   string
	action string
	run    func()
	// life is how long the toast shows, the default when zero.
	life time.Duration
	// id names a toast with a life, one per id showing.
	id string
}
