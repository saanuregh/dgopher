package query

import (
	"fmt"
	"time"

	"dgopher/internal/keymap"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// notifyRun tells of the end of a run by a system notification, when it
// took long and the window is in the background: what ran, where, and
// the first error, without the SQL, which may hold what the screen of
// another app should not.
func (q *Tab) notifyRun(stmts int, results []*result) {
	errText := ""
	for _, r := range results {
		if r.err != "" {
			errText = r.err
			break
		}
	}
	q.notifyRunEnd(stmts, errText, errText != "")
}

// notifyRunEnd tells of the end of a run of stmts statements, failed
// with errText when it is not empty; Run All tells of its end once, for
// every cell.
func (q *Tab) notifyRunEnd(stmts int, errText string, failed bool) {
	if q.nb != nil && !q.nb.allStartedAt.IsZero() {
		return
	}
	what := "Query"
	if stmts > 1 {
		what = "Script"
	}
	title := what + " finished"
	switch {
	case q.stopping:
		title = what + " stopped"
	case failed:
		title = what + " failed"
	}
	q.notify(q.StartedAt, title, errText)
}

// notify tells of the tab's work begun at started: the tab and where it
// ran, how long it took, and the first line of errText, never the SQL.
func (q *Tab) notify(started time.Time, title, errText string) {
	body := host.NoticeBody(q.Name, q.Conn.Config.Name, started, "", errText)
	q.a.Notify(host.Notice{Started: started, Title: title, Body: body, Tab: q})
}

func verbLabel(v string) string {
	if v == "" {
		return "OK"
	}
	return v
}

func affectedLabel(n int64) string {
	if n < 0 {
		return "done"
	}
	return widgets.Count(n, "row") + " affected"
}

func (q *Tab) note(text, sql string, isErr bool) { q.noteDetail(text, "", sql, isErr) }

// noteDetail notes a short sentence, with more of it shown on hover.
func (q *Tab) noteDetail(text, detail, sql string, isErr bool) {
	q.messages = append(q.messages, message{at: time.Now(), text: text, detail: detail, sql: sql, err: isErr})
	if isErr {
		q.resultIdx = len(q.results)
	}
}

// refuse says why nothing ran: in Output, and where the user looks, as a
// toast; not for each cell Run All goes past.
func (q *Tab) refuse(why string) {
	q.note(why, "", true)
	if q.nb == nil || !q.nb.fromRunAll {
		q.a.Toast(why, "", nil)
	}
}

func (q *Tab) messagesView(c *ui.Context) {
	t := c.Theme()
	pal := widgets.PaletteOf(c)
	if len(q.messages) == 0 {
		// Nothing ran yet: what to press, in the middle of where its
		// results will show.
		ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
			for _, k := range []struct{ what, id string }{{"Run a statement", keymap.Run}, {"Run the script", keymap.RunScript}} {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, k.what).FontSize(widgets.TextBody).TextColor(pal.Muted)
					if key := keymap.First(k.id); key != "" {
						widgets.Keycap(c, key)
					}
				})
			}
		})
		return
	}
	lead := q.outcome()
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(8, 12).Gap(8).Children(func() {
			if lead >= 0 {
				q.outcomeView(c, q.messages[lead])
			}
			for i := len(q.messages) - 1; i >= 0; i-- {
				if i == lead {
					continue
				}
				m := q.messages[i]
				ui.Column(c).Gap(2).Children(func() {
					ui.Row(c).Gap(8).Children(func() {
						ui.Text(c, m.at.Format("15:04:05")).FontSize(widgets.TextMeta).TextColor(pal.Muted).Font(widgets.MonoFont)
						ui.Column(c).Grow(1).Shrink(1).Gap(2).Children(func() {
							txt := ui.Text(c, m.text).Selectable()
							if m.err {
								txt.TextColor(t.Danger)
							}
							if m.detail != "" {
								txt.Tooltip(m.detail)
							}
							// A server's message may carry a link, as a
							// notice's: opened only when clicked.
							if link := widgets.FirstLink(m.text); link != "" && !m.err {
								widgets.ServerLink(c.Key(fmt.Sprintf("link-%d", i)), link)
							}
						})
					})
					if m.sql != "" {
						ui.Text(c, widgets.OneLine(m.sql, 160)).Font(widgets.MonoFont).FontSize(widgets.TextMeta).TextColor(pal.Muted).SingleLine()
					}
				})
			}
		})
	})
}

// outcome is the message the Output leads with: what the last statement
// to end did, unless an error came after it, which is then the news; -1
// for none.
func (q *Tab) outcome() int {
	for i := len(q.messages) - 1; i >= 0; i-- {
		switch m := q.messages[i]; {
		case m.err:
			return -1
		case m.head != "":
			return i
		}
	}
	return -1
}

// outcomeView is the Output's headline: what a statement did, to read at
// a glance, as a statement that returns no rows shows nothing else.
func (q *Tab) outcomeView(c *ui.Context, m message) {
	t := c.Theme()
	pal := widgets.PaletteOf(c)
	ui.Row(c).Gap(10).Padding(6, 0, 10, 0).AlignItems(ui.Start).BorderWidth(0, 0, 1, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, widgets.IconCheck).FontSize(widgets.IconLarge).TextColor(t.Success).Margin(3, 0, 0, 0)
		ui.Column(c).Gap(2).Grow(1).Shrink(1).Children(func() {
			ui.Text(c, m.head).FontSize(widgets.TextTitle).Bold().Selectable()
			ui.Text(c, m.meta+" · "+m.at.Format("15:04:05")).FontSize(widgets.TextSmall).TextColor(pal.Muted).Selectable()
			if m.sql != "" {
				ui.Text(c, widgets.OneLine(m.sql, 160)).Font(widgets.MonoFont).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine()
			}
		})
	})
}
