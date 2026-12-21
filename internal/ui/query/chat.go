package query

import (
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/ui/chart"
	"dgopher/internal/ui/chat"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// editorChat is an editor's AI chat, beside it: open is whether it
// shows, inst the chat once created.
type editorChat struct {
	*chat.Chat
	open *ui.Signal[bool]
	inst *ui.Signal[*chat.Chat]
}

// The chat's width, unless the user drags it to another, and the least
// it and the editor keep.
const (
	chatWidth     = 400
	chatMinWidth  = 300
	editorMinWide = 320
)

// ChatOpen reports whether the editor's AI chat shows.
func (q *Tab) ChatOpen() bool { return q.chat.inst.Get() != nil && q.chat.open.Get() }

// chatHasFocus reports whether the AI chat is open and holds keyboard focus.
func (q *Tab) chatHasFocus() bool {
	return q.chat.Chat != nil && q.chat.open.Peek() && q.chat.HasFocus()
}

// Chat is the editor's AI chat, nil before it first opened.
func (q *Tab) Chat() *chat.Chat { return q.chat.Chat }

// ChatState is the editor's chat as a workspace keeps it: its agent, its
// session, to continue, and whether it shows; "" provider for none.
func (q *Tab) ChatState() (provider, session string, open bool) {
	if q.chat.Chat == nil {
		return "", "", false
	}
	return q.chat.Provider(), q.chat.SessionID(), q.chat.open.Get()
}

// RestoreChat brings back the editor's chat as a workspace kept it: its
// conversation shows again, and continues with the next message. A
// workspace can come from a shared project, so an agent the user has not
// allowed does not come back.
func (q *Tab) RestoreChat(provider, session string, open bool) {
	if !chat.Available(q.a.Settings(), provider) {
		return
	}
	q.newChat(provider)
	q.chat.Resume(session)
	q.chat.open.Set(open)
}

// newChat makes the editor's chat, with an agent, always working in the
// app's private chat folder rather than the project directory.
func (q *Tab) newChat(provider string) {
	ch := chat.New(q.a, q, provider, q.a.ChatDir())
	ch.OnHide = q.hideChat
	q.chat.Chat = ch
	q.chat.inst.Set(ch)
}

// ToggleChat shows the editor's AI chat with the keys in its message
// field; showing with the keys, it hides it, the keys going back to the
// editor.
func (q *Tab) ToggleChat() {
	if q.chat.Chat == nil {
		provider := q.a.Settings().ChatProvider
		if !chat.Available(q.a.Settings(), provider) {
			provider = chat.Providers[0].Name // none chosen, or an ACP agent gone
		}
		q.newChat(provider)
	}
	switch {
	case !q.chat.open.Peek():
		q.chat.open.Set(true)
		q.chat.Focus()
	case !q.chat.HasFocus():
		q.chat.Focus()
	default:
		q.hideChat()
	}
}

// hideChat hides the editor's chat, which keeps its conversation, the
// keys going back to the editor.
func (q *Tab) hideChat() {
	q.chat.open.Set(false)
	q.Editor.Focus()
}

// EditorContext is what the editor shows, for its chat.
func (q *Tab) EditorContext() chat.EditorContext {
	q.trackFile()
	q.trackEnv()
	q.trackResults()
	q.Editor.State.Version()
	q.Editor.State.Selection()
	e := chat.EditorContext{File: q.Title(), Database: q.Database, Text: q.FileText()}
	text := q.Editor.Text()
	lines := func(start, end int) (int, int) {
		first, last := lineSpan(q.Editor, start, end)
		return first + 1, last + 1
	}
	if start, end := q.Editor.Selection(); start != end {
		e.Selection = text[start:end]
		e.From, e.To = lines(start, end)
	} else if start, end, ok := q.currentStatement(); ok {
		e.Statement = text[start:end]
		e.From, e.To = lines(start, end)
	}
	if n := len(q.messages); n > 0 && q.messages[n-1].err {
		e.LastError = q.messages[n-1].text
	}
	return e
}

// InsertSQL puts SQL in place of the selection, or at the caret, as a
// change undo takes back, with the keys in the editor to run it.
func (q *Tab) InsertSQL(sql string) {
	start, end := q.Editor.Selection()
	q.Editor.Replace(start, end, sql)
	q.Editor.Focus()
	q.landed(q.Editor, start, start+len(sql))
}

// landed tints a moment the lines of ed where the chat's SQL went, bytes
// from to to.
func (q *Tab) landed(ed *editor.Editor, from, to int) {
	first, last := lineSpan(ed, from, to)
	q.landedIn, q.landedLines = ed, [2]int{first, last}
	q.flash.Start(q.a.Now())
	bumpVer(q.flashVer)
}

// lineSpan is the first and last lines, from 0, of the bytes of ed from
// from to to.
func lineSpan(ed *editor.Editor, from, to int) (first, last int) {
	first, _ = ed.LineCol(from)
	last, _ = ed.LineCol(max(from, to-1))
	return first, last
}

// chartAsk is a chart the AI chat asked for: the next run's rows drawn
// as settings say, which done is told of.
type chartAsk struct {
	settings chart.Settings
	done     func(chat.ChartResult)
}

// chartPurpose is why the audit log says a chart's read ran.
const chartPurpose = "a chart the AI chat asked for, as the user allowed"

// ChartSQL puts a read at the end of the script, selected, or in a new
// cell after the focused one, runs it as Run does, and shows its rows as
// a chart drawn as settings say. It returns why it does not, "" when it
// does.
func (q *Tab) ChartSQL(sql string, settings chart.Settings, done func(chat.ChartResult)) string {
	switch {
	case q.Running:
		return "a statement is running in the editor: try once it ends"
	case q.InTx():
		return "a transaction is open in the editor: the chart would show its uncommitted changes"
	case q.resultsWork() != "":
		return q.resultsWork()
	case q.anotherConnection() != "":
		return q.anotherConnection()
	case q.pendingCount() > 0:
		return "the editor's results have changes not applied, which the run would ask about: apply or discard them first"
	}
	q.chartSkipped() // a chart asked before whose run never came
	sql = strings.TrimSpace(sql)
	if nb := q.nb; nb != nil {
		at := len(nb.cells)
		if f := nb.focused; f != nil {
			at = nb.index(f) + 1
		}
		cl := nb.addCell(at, false, sql)
		cl.ed.Select(0, 0)
		q.landed(cl.ed, 0, len(sql))
	} else {
		text := q.script.Text()
		sep := "\n\n"
		switch {
		case strings.TrimSpace(text) == "", strings.HasSuffix(text, "\n\n"):
			sep = ""
		case strings.HasSuffix(text, "\n"):
			sep = "\n"
		}
		start := len(text) + len(sep)
		q.script.Replace(len(text), len(text), sep+sql+"\n")
		q.script.Select(start, start+len(sql))
		q.landed(q.script, start, start+len(sql))
	}
	q.chartAsk = &chartAsk{settings: settings, done: done}
	q.chartRun = true
	q.Run(RunStatement)
	q.chartRun = false
	return ""
}

// chartRunEnded charts the rows of the run that ended, as the AI chat
// asked, and tells it of them.
func (q *Tab) chartRunEnded() {
	ask := q.chartAsk
	if ask == nil {
		return
	}
	q.chartAsk = nil
	var res chat.ChartResult
	// Only the bound cell's: the run that ended is its.
	for _, r := range q.results {
		if r.err != "" {
			res.Err = r.err
			break
		}
		if r.rowsMode && r.view != nil {
			r.view.ShowChart(ask.settings)
			res.Columns = lists.Map(r.view.Columns(), func(c db.ColumnInfo) string { return c.Name })
			res.Rows = r.view.Rows()
			q.showResults()
			break
		}
	}
	if res.Err == "" && res.Columns == nil {
		res.Err = "the statement returned no rows"
	}
	ask.done(res)
}

// chartSkipped tells the AI chat that the run it asked for a chart did
// not happen.
func (q *Tab) chartSkipped() {
	if ask := q.chartAsk; ask != nil {
		q.chartAsk = nil
		ask.done(chat.ChartResult{Err: "the statement did not run"})
	}
}

// chatPanel splits the tab: body, and the chat beside it when it shows,
// as wide as it was last dragged to, whatever the window's width.
func (q *Tab) chatPanel(body func()) {
	l := q.a.Layout()
	initW := l.ChatWidth.Peek()
	if initW <= 0 {
		initW = chatWidth
	}
	chatW := ui.NewSignal(initW)
	var synced bool
	ui.Watch(chatW.Get, func(w, prev float32) {
		if synced && w != prev {
			l.ChatWidth.Set(w)
		}
		synced = true
	})
	ui.Watch(l.ChatWidth.Get, func(w, _ float32) {
		if w > 0 && w != chatW.Peek() {
			chatW.Set(w)
		}
	})
	ui.Split(chatW, func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(body)
	}, func() {
		ui.Column().Key("chat").Style(
			s.Width(s.Fill), s.Height(s.Fill),
			s.Background(widgets.SidebarColor()),
			s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 0, 1),
		).Children(func() {
			ui.DynamicOn(q.chat.inst.Get, func(ch *chat.Chat) {
				if ch != nil {
					ch.View()
				}
			})
		})
	}).Second().
		Limits(ui.SplitLimits{FirstMin: editorMinWide, SecondMin: chatMinWidth}).
		Collapsed(func() bool { return !q.ChatOpen() }).
		Key("chat-split").
		Style(s.Grow(1))
}
