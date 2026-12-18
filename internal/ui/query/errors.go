package query

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// goToLatestError puts the caret where the statement of the error in
// front failed, else that of the last result that failed.
func (q *Tab) goToLatestError() {
	if r := q.current(); r != nil && r.err != "" {
		q.goToFailed(r)
		return
	}
	for i := len(q.results) - 1; i >= 0; i-- {
		if r := q.results[i]; r.err != "" {
			q.resultIdx = i
			q.bumpResults()
			q.showResults()
			q.goToFailed(r)
			return
		}
	}
}

// goToFailed puts the caret where r's statement failed, or at its start
// when the server did not say where, as SQLite does not.
func (q *Tab) goToFailed(r *result) {
	if errorOffset(r.sql, r.start, r.skip, r.errInfo) >= 0 || q.nb != nil {
		q.goToError(r)
		return
	}
	q.Editor.Select(r.start, r.start)
	q.Editor.Focus()
}

// errorOffset is where in the editor an error points: from the
// statement's start, by the position the database gave, else by its line
// and column, else by the line and the text it quoted. skip is the length
// in bytes of what the app put before the editor's text, which the
// database counts too. It returns -1 when the error says nothing of where.
func errorOffset(stmt string, start, skip int, info db.ErrorInfo) int {
	if start < 0 {
		return -1
	}
	skip = min(skip, len(stmt))
	skipped := skip
	if !info.Bytes {
		skipped = utf8.RuneCountInString(stmt[:skip])
	}
	body := stmt[skip:]
	// past is the byte offset n of the database's units of body after from.
	past := func(from, n int) int {
		if info.Bytes {
			return min(from+max(n, 0), len(body))
		}
		for ; n > 0 && from < len(body); n-- {
			_, size := utf8.DecodeRuneInString(body[from:])
			from += size
		}
		return min(from, len(body))
	}
	switch {
	case info.Position > 0:
		return start + past(0, info.Position-1-skipped)
	case info.Line > 0:
		line := 1
		i := 0
		for ; i < len(body) && line < info.Line; i++ {
			if body[i] == '\n' {
				line++
			}
		}
		if line < info.Line {
			return -1
		}
		switch {
		case info.Column > 0 && info.Line == 1:
			i = past(i, info.Column-1-skipped)
		case info.Column > 0:
			i = past(i, info.Column-1)
		case info.Near != "":
			if at := strings.Index(body[i:], info.Near); at >= 0 {
				i += at
			}
		}
		return start + min(i, len(body))
	}
	return -1
}

// goToError puts the caret where the error points, and selects the word
// there.
func (q *Tab) goToError(r *result) {
	at := errorOffset(r.sql, r.start, r.skip, r.errInfo)
	if at < 0 {
		return
	}
	if nb := q.nb; nb != nil {
		if cl := nb.cellOf(r); cl != nil && !cl.markdown {
			nb.focusCell(cl) // its start is in its cell's text
		}
	}
	text := q.Editor.Text()
	end := at
	for end < len(text) {
		ch, size := utf8.DecodeRuneInString(text[end:])
		if !unicode.IsLetter(ch) && !unicode.IsDigit(ch) && ch != '_' {
			break
		}
		end += size
	}
	if end == at && end < len(text) {
		_, size := utf8.DecodeRuneInString(text[end:])
		end += size
	}
	q.Editor.Select(at, end)
	q.Editor.Focus()
}

// errorPanel shows what the database said of a failed statement.
// runErrorHint is the hint of a run's error when the connection failed, ""
// otherwise; a statement timeout is not the connect timeout it would read as.
func runErrorHint(err error, timedOut bool) string {
	if timedOut {
		return ""
	}
	return db.ClassifyConnectError(err).Hint()
}

func (q *Tab) errorPanel(r *result) {
	info := r.errInfo
	if info.Message == "" {
		info.Message = r.err
	}
	hint := q.cloudOffCard(r, &info)
	ui.ScrollView().Style(s.Grow(1)).Children(func() {
		ui.Column().Style(s.Padding(widgets.Pad(widgets.SpaceLG, widgets.SpaceXL)), s.Gap(widgets.Space(widgets.SpaceMD)), s.MaxWidth(900)).Children(func() {
			ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
				ui.Icon(widgets.IconAlert).Style(s.TextColor(s.Palette.Danger), s.FontSize(widgets.IconLarge))
				ui.Text(info.Message).Style(widgets.FontSize(widgets.TextTitle), s.FontWeight(s.Bold), s.Grow(1), s.Shrink(1)).Selectable()
			})
			hintText := func() string {
				q.trackResults()
				if hint != "" {
					return hint
				}
				return r.errHint
			}
			ui.Show(func() bool { return hintText() != "" }, func() {
				ui.Text(hintText).Style(widgets.FontSize(widgets.TextBody), s.TextColor(widgets.MutedColor())).Selectable()
			})
			field := func(label, value string) {
				if value == "" {
					return
				}
				ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
					ui.Text(label).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.Width(70))
					v := ui.Text(value).Style(widgets.FontSize(widgets.TextBody), s.Grow(1), s.Shrink(1)).Selectable()
					// A detail that points with a caret needs its columns.
					if strings.Contains(value, "\n") {
						v.Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall))
					}
				})
			}
			field("Code", info.Code)
			field("Detail", info.Detail)
			field("Hint", info.Hint)
			where := ""
			if at := errorOffset(r.sql, r.start, r.skip, info); at >= 0 {
				line, col := q.Editor.LineCol(at)
				where = fmt.Sprintf("line %d, column %d", line+1, col+1)
			}
			field("Where", where)
			ui.Text(r.sql).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), s.Padding(widgets.Pad(widgets.SpaceMD)), s.Radius(widgets.RadiusMedium), s.Background(widgets.EditorBgColor())).Selectable()
			type errorActionKey struct {
				label string
				tip   string
				has   bool
			}
			ui.DynamicOn(func() errorActionKey {
				q.trackResults()
				q.trackEnv()
				q.a.TrackConn(q.Conn)
				q.a.TrackSettings()
				label, tip, run := q.errorAction(r)
				return errorActionKey{label: label, tip: tip, has: run != nil}
			}, func(k errorActionKey) {
				_, _, fixRun := q.errorAction(r)
				ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
					// One main button: the panel's own fix when it has one.
					if where != "" {
						var goTo ui.Element
						if fixRun != nil {
							goTo = ui.Button("Go to Error")
						} else {
							goTo = ui.PrimaryButton("Go to Error")
						}
						goTo.Tooltip(keymap.HintFn("Put the caret where the statement failed", keymap.GoToError)).OnClick(func() {
							q.goToError(r)
						})
					}
					ui.Button("Copy Error").OnClick(func() {
						text := info.Message
						for _, f := range [][2]string{{"Code", info.Code}, {"Detail", info.Detail}, {"Hint", info.Hint}, {"Where", where}} {
							if f[1] != "" {
								text += "\n" + f[0] + ": " + f[1]
							}
						}
						q.a.WriteClipboard(text + "\n\n" + r.sql)
					})
					if fixRun != nil {
						ui.PrimaryButton(k.label).Tooltip(k.tip).OnClick(fixRun)
					}
				})
			})
		})
	})
}
