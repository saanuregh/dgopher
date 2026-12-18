package app

import (
	"fmt"
	"io"
	"log"
	"os"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"dgopher/internal/redact"
	"dgopher/internal/ui/widgets"
)

// notesKept is how many notifications the session keeps, the newest.
const notesKept = 200

// notificationList is the session's notifications, behind the title
// bar's bell, and how their list shows.
type notificationList struct {
	list  []notification // oldest first
	seq   int
	ver   *ui.Signal[uint64]
	shown *ui.Signal[bool]
	open  *ui.Signal[int] // the seq of the notification shown whole, 0 for none
	// details is whether that notification's full text is shown.
	details *ui.Signal[bool]
	// byKey is whether the list was opened by its key, which moves the
	// focus into it; cursor is the seq of the row its arrows highlight, 0
	// for none.
	byKey  bool
	cursor *ui.Signal[int]
}

func (n *notificationList) init() {
	if n.ver == nil {
		n.ver = ui.NewSignal[uint64](0)
		n.shown = ui.NewSignal(false)
		n.open = ui.NewSignal(0)
		n.details = ui.NewSignal(false)
		n.cursor = ui.NewSignal(0)
	}
}

func (n *notificationList) bump() {
	if n.ver != nil {
		n.ver.Set(n.ver.Peek() + 1)
	}
}

// notification is an alert, toast or logged line the session saw, listed
// behind the title bar's bell.
type notification struct {
	at      time.Time
	isError bool
	title   string
	hint    string // plain-language cause, may be ""
	detail  string
	actions []widgets.ErrorAction
	seq     int  // numbers the session's notifications from 1
	seen    bool // an error shown in the list or by Show Latest Error
}

// note records n, on the main thread.
func (a *App) note(n notification) {
	a.notes.init()
	a.notes.seq++
	n.seq = a.notes.seq
	if n.at.IsZero() {
		n.at = time.Now()
	}
	if a.notes.shown.Peek() {
		n.seen = true
	}
	a.notes.list = append(a.notes.list, n)
	if over := len(a.notes.list) - notesKept; over > 0 {
		a.notes.list = append(a.notes.list[:0], a.notes.list[over:]...)
	}
	a.notes.bump()
}

// unread counts the errors not seen yet.
func (a *App) unread() int {
	a.notes.init()
	_ = a.notes.ver.Get()
	n := 0
	for _, note := range a.notes.list {
		if note.isError && !note.seen {
			n++
		}
	}
	return n
}

func (a *App) markNotesSeen() {
	changed := false
	for i := range a.notes.list {
		if !a.notes.list[i].seen {
			a.notes.list[i].seen = true
			changed = true
		}
	}
	if changed {
		a.notes.bump()
	}
}

// noteWriter turns the standard logger's lines into error notifications;
// Write runs on any goroutine and only posts to the main thread.
type noteWriter struct{ a *App }

func (w noteWriter) Write(p []byte) (int, error) {
	line := strings.TrimRight(string(p), "\n")
	at := time.Now()
	w.a.Post(func() { w.a.note(notification{at: at, isError: true, title: "Logged", detail: line}) })
	return len(p), nil
}

// redactedWriter hides the secrets of what it writes.
type redactedWriter struct{ w io.Writer }

func (r redactedWriter) Write(p []byte) (int, error) {
	if _, err := io.WriteString(r.w, redact.Secrets(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}

// captureLog sends the standard logger's lines, redacted, to stderr and
// the notifications; restore puts the logger's output back.
func (a *App) captureLog() (restore func()) {
	prev := log.Writer()
	log.SetOutput(redactedWriter{io.MultiWriter(os.Stderr, noteWriter{a})})
	return func() { log.SetOutput(prev) }
}

// notificationsButton is the title bar's bell, with the count of unread
// errors, opening the list of notifications.
func (a *App) notificationsButton() {
	a.notes.init()
	var bell ui.Element
	ui.Box().Style(s.NoShrink(true)).Children(func() {
		bell = widgets.IconButton(widgets.IconBell, "Notifications").OnClick(func() {
			a.toggleNotifications(false)
		})
		ui.Show(func() bool { return a.unread() > 0 }, func() {
			ui.Badge(func() string {
				unread := a.unread()
				if unread > 99 {
					return "99+"
				}
				return fmt.Sprint(unread)
			}).Style(s.Position(s.Absolute), s.Top(-2), s.Right(-4))
		})
	})
	ui.Watch(a.notes.shown.Get, func(shown, _ bool) {
		if shown {
			a.markNotesSeen()
		}
	})
	ui.Popover(bell, a.notes.shown, func(panel ui.Element) {
		a.notificationKeys(panel)
		a.notificationsList()
	})
}

// notificationKeys moves the highlighted row with the arrows and shows it
// whole with Enter; the popover closes itself with Escape.
func (a *App) notificationKeys(panel ui.Element) {
	move := func(step int) {
		if len(a.notes.list) == 0 {
			return
		}
		// Rows show newest first: the last note is row 0.
		cur := a.notes.cursor.Peek()
		row := -1
		for i, n := range a.notes.list {
			if n.seq == cur {
				row = len(a.notes.list) - 1 - i
			}
		}
		row = min(max(row+step, 0), len(a.notes.list)-1)
		a.notes.cursor.Set(a.notes.list[len(a.notes.list)-1-row].seq)
	}
	panel.OverlayShortcut(0, ui.KeyDown, func() { move(1) })
	panel.OverlayShortcut(0, ui.KeyUp, func() { move(-1) })
	panel.OverlayShortcut(0, ui.KeyEnter, func() {
		if cur := a.notes.cursor.Peek(); cur != 0 {
			a.notes.open.Set(cur)
			a.notes.details.Set(false)
		}
	})
}

// notificationsList lists the notifications, newest first; clicking one
// shows it whole.
func (a *App) notificationsList() {
	list := ui.Column().Style(s.Width(420), s.Padding(widgets.Pad(widgets.SpaceXS)), s.Gap(widgets.Space(widgets.SpaceXS)))
	if a.notes.byKey {
		// Opened by its key, the list takes the focus, so that the arrows
		// left by the focused view reach it.
		list.Focusable().FocusRing(false).AutoFocus()
	}
	list.Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Padding(widgets.Pad(0, widgets.SpaceXS, widgets.SpaceXS))).Children(func() {
			ui.Text("Notifications").Style(s.FontWeight(s.Bold))
			ui.Spacer()
			ui.Show(func() bool {
				_ = a.notes.ver.Get()
				return len(a.notes.list) > 0
			}, func() {
				ui.Button("Clear All").OnClick(func() {
					a.notes.list = nil
					a.notes.open.Set(0)
					a.notes.cursor.Set(0)
					a.notes.bump()
				})
			})
		})
		ui.Show(func() bool {
			_ = a.notes.ver.Get()
			return len(a.notes.list) == 0
		}, func() {
			ui.Text("No notifications").Style(s.TextColor(widgets.MutedColor()), s.Padding(widgets.Pad(widgets.SpaceSM, 0)))
		}, func() {
			ui.ScrollView().Style(s.MaxHeight(420)).Children(func() {
				ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceXXS))).Children(func() {
					ui.For(func() []notification {
						_ = a.notes.ver.Get()
						rev := slices.Clone(a.notes.list)
						slices.Reverse(rev)
						return rev
					}, func(n notification) any { return n.seq }, func(n notification) {
						a.notificationRow(n)
					})
				})
			})
		})
	})
}

func (a *App) notificationRow(n notification) {
	c := ui.Current()
	isHighlighted := func() bool { return a.notes.cursor.Get() == n.seq }
	ui.Show(func() bool { return a.notes.open.Get() == n.seq }, func() {
		card := ui.Column().Key(n.seq).Style(
			s.Padding(widgets.Pad(widgets.SpaceSM)),
			s.Radius(widgets.RadiusMedium),
			s.Background(widgets.HoverColor()),
			s.Dynamic(func() s.Attr {
				if isHighlighted() {
					return s.Of(s.BorderWidth(1), s.BorderColor(s.Palette.Accent))
				}
				return s.Of(s.BorderWidth(0))
			}),
		)
		ui.Watch(isHighlighted, func(hi, _ bool) {
			if hi {
				card.ScrollIntoView(ui.ScrollIntoViewOptions{})
			}
		})
		card.Children(func() {
			r := widgets.ErrorReport{Title: n.title, Hint: n.hint, Detail: n.detail, Actions: n.actions}
			widgets.ErrorCard(r, a.notes.details, a.WriteClipboard, nil)
		})
	}, func() {
		row := widgets.RowButton(n.title, false).Key(n.seq).Style(s.Dynamic(func() s.Attr {
			if isHighlighted() {
				return s.Background(widgets.PaletteFor(c).Hover)
			}
			return s.Attr{}
		}))
		ui.Watch(isHighlighted, func(hi, _ bool) {
			if hi {
				row.ScrollIntoView(ui.ScrollIntoViewOptions{})
			}
		})
		row.Children(func() {
			ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Center)).Children(func() {
				ui.Text(n.at.Format("15:04:05")).Style(widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()))
				if n.isError {
					ui.Icon(widgets.IconAlert).Style(s.FontSize(widgets.IconMedium), s.TextColor(s.Palette.Danger))
				} else {
					ui.Icon(widgets.IconInfo).Style(s.FontSize(widgets.IconMedium), s.TextColor(widgets.MutedColor()))
				}
				ui.Column().Style(s.Shrink(1)).Children(func() {
					ui.Text(n.title).Style(s.SingleLine(true))
					if d := widgets.FirstLine(n.detail); d != "" {
						ui.Text(d).Style(widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()), s.SingleLine(true))
					}
				})
			})
		})
		row.OnClick(func() {
			a.notes.open.Set(n.seq)
			a.notes.details.Set(false)
			a.notes.cursor.Set(n.seq)
		})
	})
}

// showLatestError shows the newest error in the error dialog, without
// noting it again, and counts it seen.
func (a *App) showLatestError() {
	for i := len(a.notes.list) - 1; i >= 0; i-- {
		if n := &a.notes.list[i]; n.isError {
			a.showAlert(widgets.ErrorReport{Title: n.title, Hint: n.hint, Detail: n.detail, Actions: n.actions})
			if !n.seen {
				n.seen = true
				a.notes.bump()
			}
			return
		}
	}
	a.Toast("No errors in this session", "", nil)
}

// toggleNotifications opens the notifications, with the focus in the list
// when byKey, or closes them.
func (a *App) toggleNotifications(byKey bool) {
	a.notes.init()
	next := !a.notes.shown.Peek()
	a.notes.byKey = byKey && next
	a.notes.open.Set(0)
	a.notes.cursor.Set(0)
	a.notes.shown.Set(next)
	if next {
		a.markNotesSeen()
	}
}

func (a *App) toggleNotificationsByKey() { a.toggleNotifications(true) }
