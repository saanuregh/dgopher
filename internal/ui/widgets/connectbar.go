package widgets

import (
	"strings"
	"time"

	"dgopher/internal/connection"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ConnectState is what a ConnectBar shows beyond its connection's status.
type ConnectState struct {
	// Connecting is set while the connection connects, or what waits for
	// it opens.
	Connecting bool
	// Cancellable offers Cancel once connecting has gone on since Since.
	Cancellable bool
	Since       time.Time
	// Default makes the button the view's own: in focus as it appears,
	// its label naming ↵.
	Default bool
	// Offline is set while the system says the computer is offline;
	// Connect stays, as the system may be wrong.
	Offline bool
	// Compact shows the button as an icon, as wide whatever it shows:
	// beside the connection's name, as in an editor's toolbar, where the
	// name says what the button's label would.
	Compact bool
}

// ConnectBar is the bar of a view waiting for cn, as a toolbar: the
// button an editor's toolbar has first, which connects it, Retry after a
// failure, Details beside it, Cancel once connecting lasts, then what the
// connection is at. state returns the current ConnectState (reading any
// reactive signals it depends on, including cn's status); onAction runs when
// a button is clicked.
func ConnectBar(cn *connection.Conn, state func() ConnectState, onAction func(ConnectAction)) {
	c := ui.Current()
	// A toolbar's look, its button in one, its message beside it: in the
	// toolbar, a long message, as why it failed, would go out of sight
	// into its overflow menu.
	ui.Row().Key("connect-bar").Style(style.Padding(PadToolbarY, PadToolbarX), style.Gap(4), style.Align(style.Center), style.FontSize(TextBody), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Toolbar(func() {
			ConnectStatus(cn, state, func(a ConnectAction) {
				if a != DisconnectAsked && onAction != nil {
					onAction(a)
				}
			})
			// The key the view takes for the button, while it does.
			ui.Show(func() bool {
				st := state()
				return st.Default && !st.Connecting
			}, func() {
				Keycap("↵")
			})
		}).Label("Connection").Style(style.NoShrink(true))
		ui.Divider().Style(style.Margin(0, 4))
		label := func() string {
			st := state()
			switch {
			case st.Connecting:
				return "Connecting to " + cn.Config.Name + "…"
			case cn.Status == connection.StatusFailed:
				return "Not connected: " + FailureText(cn)
			case st.Offline && !cn.Config.Engine.IsFile():
				return "Offline: Connect works again once the computer is online."
			default:
				return "Not connected."
			}
		}
		color := func() style.Color {
			st := state()
			if cn.Status == connection.StatusFailed && !st.Connecting {
				return style.Palette.Danger
			}
			return PaletteFor(c).Muted
		}
		ui.Text(label).Style(style.TextColor(color), style.Grow(1), style.Shrink(1), style.SingleLine(true)).Tooltip(label)
	})
}

// ConnectAction is what a ConnectStatus button asked.
type ConnectAction int

const (
	NoConnectAction ConnectAction = iota
	ConnectAsked
	CancelAsked
	DisconnectAsked
	// ConnectDetails asks for the whole error of a failed connection.
	ConnectDetails
)

// FailureText is a failed connection's reason in a line: the hint of its
// kind of failure, else the error's first line.
func FailureText(cn *connection.Conn) string {
	if h := cn.ErrKind.Hint(); h != "" {
		return h
	}
	return FirstLine(cn.Err)
}

type connectMode struct {
	kind    uint8
	compact bool
	def     bool
}

const (
	modeIdle uint8 = iota
	modeConnected
	modeConnecting
	modeCancel
	modeFailed
)

// ConnectStatus is the connection's button of a toolbar, one that changes
// in place as the connection does, never its width, so that nothing beside
// it moves: Connect, with a spinner while connecting, then Cancel once
// that lasts; Disconnect once connected; Retry after a failure, before a
// warning whose tooltip says why and Details, which asks for the whole
// error.
func ConnectStatus(cn *connection.Conn, state func() ConnectState, onAction func(ConnectAction)) {
	fire := func(a ConnectAction) {
		if onAction != nil {
			onAction(a)
		}
	}
	lasted := Lasted(func() time.Time {
		st := state()
		if st.Connecting && st.Cancellable {
			return st.Since
		}
		return time.Time{}
	})
	mode := func() connectMode {
		st := state()
		m := connectMode{compact: st.Compact, def: st.Default}
		switch {
		case cn.Status == connection.StatusConnected && !st.Connecting:
			m.kind = modeConnected
		case st.Connecting && st.Cancellable && lasted.Get():
			m.kind = modeCancel
		case st.Connecting:
			m.kind = modeConnecting
		case cn.Status == connection.StatusFailed:
			m.kind = modeFailed
		default:
			m.kind = modeIdle
		}
		return m
	}
	// Cancel is a button of its own: Connect, in focus, would carry the
	// focus to it, and a second ↵ would cancel the connect it began. A
	// Default Connect or Retry takes the focus as it appears.
	button := func(m connectMode, ic *ui.SVG, label string, tip func() string, a ConnectAction) {
		key := "connect"
		if a == CancelAsked {
			key = "cancel"
		}
		var b ui.Element
		if m.compact {
			b = IconButton(ic, label).Key(key).Tooltip(tip)
		} else {
			b = connectButton(ic, label, tip).Key(key)
		}
		if m.def && a == ConnectAsked {
			b.AutoFocus()
		}
		b.OnClick(func() { fire(a) })
	}
	ui.DynamicOn(mode, func(m connectMode) {
		switch m.kind {
		case modeConnected:
			button(m, IconUnplug, "Disconnect", func() string { return "Disconnect from " + cn.Config.Name }, DisconnectAsked)
		case modeCancel:
			button(m, IconX, "Cancel", func() string { return "Stop connecting to " + cn.Config.Name }, CancelAsked)
		case modeConnecting:
			if m.compact {
				// A spinner in the icon's room, the button as wide as the others.
				b := ui.ButtonBase().Key("connect").Style(style.Padding(4), style.Radius(RadiusMedium)).Label("Connect")
				b.Children(func() {
					ui.Box().Style(style.Width(IconMedium), style.Height(IconMedium), style.Align(style.Center), style.Justify(style.Center)).Children(func() { ui.Spinner().Style(style.FontSize(TextMeta)) })
				})
				b.AccessDisabled(true).Tooltip("Connecting to " + cn.Config.Name + "…")
				return
			}
			Unavailable(connectButton(nil, "Connect", func() string { return "" }).Key("connect"), "Connecting to "+cn.Config.Name+"…")
		case modeFailed:
			// The warning after the button, which stays where Connect was.
			why := func() string {
				state()
				return "Connection failed: " + FailureText(cn)
			}
			tip := func() string {
				t := why()
				if !strings.HasSuffix(t, ".") && !strings.HasSuffix(t, "?") {
					t += "."
				}
				return t + " Connect again."
			}
			button(m, IconRefresh, "Retry", tip, ConnectAsked)
			ui.Text(func() string { state(); return FailureText(cn) }).
				Style(style.FontSize(TextSmall), style.TextColor(style.Palette.Danger), style.SingleLine(true), style.Shrink(1), style.MinWidth(0)).
				Label(why).Tooltip(func() string { state(); return cn.Err })
			var details ui.Element
			if m.compact {
				details = IconButton(IconInfo, "Details").Key("details").Tooltip("Show why the connection failed")
			} else {
				details = ToolButton(IconInfo, "Details", "Show why the connection failed").Key("details")
			}
			details.OnClick(func() { fire(ConnectDetails) })
		default:
			tip := func() string {
				st := state()
				if st.Offline && !cn.Config.Engine.IsFile() {
					return "Offline: Connect works again once the computer is online."
				}
				return "Connect to " + cn.Config.Name
			}
			button(m, IconPlug, "Connect", tip, ConnectAsked)
		}
	})
}

// connectButton is a ToolButton, a spinner for a nil icon, as wide as its
// widest label, Disconnect, whatever it shows: what it shows is centered
// over that, which takes the room unseen.
func connectButton(ic *ui.SVG, label string, tip func() string) ui.Element {
	b := ui.Button("").Label(label).Tooltip(tip)
	b.Children(func() {
		ui.Row().Style(style.Gap(5), style.Invisible(true)).Children(func() {
			ui.Box().Style(style.Width(IconMedium), style.Height(IconMedium))
			ui.Text("Disconnect").Style(style.FontSize(TextBody))
		})
		ui.Row().Style(style.Position(style.Absolute), style.Left(0), style.Right(0), style.Top(0), style.Bottom(0), style.Gap(5), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
			if ic == nil {
				// A spinner takes more than its font size: in the icon's room.
				ui.Box().Style(style.Width(IconMedium), style.Height(IconMedium), style.Align(style.Center), style.Justify(style.Center)).Children(func() { ui.Spinner().Style(style.FontSize(TextMeta)) })
			} else {
				ui.Icon(ic).Style(style.FontSize(IconMedium)).ContentTransition(ui.ContentTransition{})
			}
			ui.Text(label).Style(style.FontSize(TextBody)).ContentTransition(ui.ContentTransition{})
		})
	})
	return b
}
