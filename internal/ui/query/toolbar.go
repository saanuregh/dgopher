package query

import (
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// toolbar is the editor's bar, read as a sentence: where its statements
// run, what runs them, then what ends a transaction and what changes the
// view. Only what runs them gives way to the overflow menu in a narrow
// pane: where a statement runs and how its transaction ends stay in
// sight.
func (q *Tab) toolbar() {
	a := q.a

	ui.Row().Key("editor-bar").Style(s.Align(s.Center), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Toolbar(func() {
			widgets.RunsOn(func() *db.Config {
				a.TrackConn(q.Conn)
				return &q.Conn.Config
			}, "editor")
			widgets.ConnectStatus(q.Conn, func() widgets.ConnectState {
				a.TrackConn(q.Conn)
				return widgets.ConnectState{Connecting: q.Conn.Status == connection.StatusConnecting, Offline: !a.Online(), Compact: true}
			}, func(act widgets.ConnectAction) {
				switch act {
				case widgets.ConnectAsked:
					a.Connect(q.Conn, nil)
				case widgets.DisconnectAsked:
					a.Disconnect(q.Conn)
				case widgets.ConnectDetails:
					a.ShowReport(widgets.ConnectionReport(q.Conn, func() { a.Connect(q.Conn, nil) }, nil))
				}
			})
		}).Label("Connection").Style(s.Padding(4, 0, 4, 8), s.FontSize(widgets.TextBody), s.NoShrink(true))
		ui.Divider().Style(s.Margin(8, 6))
		widgets.Bar("Editor", func() { q.runTools() }).Style(s.Grow(1), s.Padding(4, 0), s.BorderWidth(0, 0, 0, 0))
		ui.Toolbar(func() {
			ui.Show(func() bool {
				a.TrackConn(q.Conn)
				return q.InTx() || cfgManual(q.Conn)
			}, func() {
				q.EndButtons(&q.Conn.Config, q.busyWhy, q.endOpenTx)
				ui.Divider().Style(s.Margin(0, 4))
			})
			widgets.ToggleIconButton(widgets.IconNotebook, "Notebook", q.Notebook).Key("view").Tooltip(func() string {
				keymap.Version()
				if q.Notebook() {
					return keymap.Hint("Show the editor as one script", keymap.ToggleNotebook)
				}
				return keymap.Hint("Show the editor as a notebook of cells, each with its results", keymap.ToggleNotebook)
			}).OnClick(q.ToggleNotebook)
			// The chat opens at the right: its switch is there too.
			widgets.ToggleIconButton(widgets.IconSparkles, "AI Chat", q.ChatOpen).Key("chat").Tooltip(func() string {
				keymap.Version()
				if q.ChatOpen() {
					return keymap.Hint("Hide the AI chat", keymap.ToggleChat)
				}
				return keymap.Hint("Ask an AI agent about this editor", keymap.ToggleChat)
			}).OnClick(func() {
				if q.ChatOpen() {
					q.hideChat()
				} else {
					q.ToggleChat()
				}
			})
		}).Label("View").Style(s.Padding(4, 8, 4, 4), s.FontSize(widgets.TextBody), s.NoShrink(true))
	})
}

// runTools are the buttons that run the editor's text, the most used
// first: the toolbar's overflow menu takes them from the last.
func (q *Tab) runTools() {
	// One button: Run turns to Stop, in place, once a run lasts; a quick
	// one leaves it as it is. A notebook has its own.
	lasted := widgets.Lasted(func() time.Time {
		q.trackRun()
		if q.Running {
			return q.StartedAt
		}
		return time.Time{}
	})
	mode := func() uint8 {
		q.trackNB()
		q.trackRun()
		switch {
		case q.nb != nil:
			return 1
		case q.Running && lasted.Get():
			return 2
		default:
			return 0
		}
	}
	ui.DynamicOn(mode, func(m uint8) {
		switch m {
		case 1:
			q.nb.bar()
		case 2:
			q.stopButton("Stop the running statement")
		default:
			q.runButton("Run", func() string {
				keymap.Version()
				return keymap.Hint("Run statement", keymap.Run)
			}, func() {
				q.Run(RunStatement)
			})
		}
	})
	ui.Show(func() bool { return !q.Notebook() }, func() {
		widgets.ToolButton(widgets.IconLayers, "Run Script", "").Key("run-script").Tooltip(func() string {
			keymap.Version()
			return keymap.Hint("Run all statements", keymap.RunScript)
		}).OnClick(func() {
			q.Run(RunScript)
		})
	})
	// One control: Explain, and beside it its other way, the plan measured
	// by a run.
	explain := ui.SplitButton("") // its label is built below, with its icon
	explain.Group.Key("explain")
	explain.Button.Label("Explain").Tooltip(func() string {
		keymap.Version()
		return keymap.Hint("Explain plan", keymap.Explain)
	}).Children(func() {
		ui.Row().Style(s.Gap(5)).Children(func() {
			ui.Icon(widgets.IconCode).Style(s.FontSize(widgets.IconMedium))
			ui.Text("Explain").Style(s.FontSize(widgets.TextBody))
		})
	})
	explain.Button.OnClick(func() {
		q.Run(RunExplain)
	})
	explain.Arrow.Label("More ways to explain").Tooltip("More ways to explain").Menu(func(m *ui.Menu) {
		keymap.Item(m.Item("Explain Plan"), keymap.Explain).OnClick(func() {
			q.Run(RunExplain)
		})
		keymap.Item(m.Item("Explain Analyze"), keymap.ExplainAnalyze).OnClick(func() {
			q.Run(RunExplainAnalyze)
		})
		m.Separator()
		keymap.Item(m.Item("Preview Changes"), keymap.PreviewChanges).OnClick(func() {
			q.Run(RunPreview)
		})
	})
	widgets.ToolButton(widgets.IconWand, "Format", "").Key("format").Tooltip(func() string {
		keymap.Version()
		return keymap.Hint("Format SQL", keymap.Format)
	}).OnClick(q.format)
	// The database and the schema come once connected: at the end, where
	// their coming moves no button, least of all Run under the pointer
	// that pressed it to connect.
	ui.Spacer()
	q.switcherView()
}

// cfgManual reports whether the connection leaves its transactions to
// end by hand.
func cfgManual(cn *connection.Conn) bool {
	return cn.Config.Engine.Transactions() && cn.Config.ManualCommit()
}

// takeName lets an editor take a name dragged onto it, as a table's or a
// column's from the navigator: written over the selection, at the caret,
// and the editor takes the keys to go on typing. The caret, not the
// pointer, says where: the editor has no way from a point to a place in
// its text.
func (q *Tab) takeName(el ui.Element, ed *editor.Editor) {
	over := ui.NewSignal(false)
	el.Style(s.Dynamic(func() s.Attr {
		if over.Get() {
			return s.Of(s.BorderWidth(1), s.BorderColor(s.Palette.Accent))
		}
		return s.Attr{}
	}))
	el.OnDragOver(func(_ widgets.NameDrag, in bool) {
		over.Set(in)
	})
	el.OnDrop(func(d widgets.NameDrag, _ ui.Point) {
		over.Set(false)
		if d.Text == "" {
			return
		}
		start, end := ed.Selection()
		ed.Replace(start, end, d.Text)
		ed.Focus()
	})
}
