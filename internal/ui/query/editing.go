package query

import (
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/params"
	"dgopher/internal/settings"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
	code "github.com/egoist/mygo/ui/editor"
)

// format formats the selected statements, or all of them.
func (q *Tab) format() {
	d := q.Editor.Dialect
	if start, end := q.Editor.Selection(); start != end {
		text, from, to := sqltext.FormatRange(q.Editor.Text(), start, end, d, SplitOptions(q.a.Settings()))
		q.Editor.SetText(text)
		q.Editor.Select(from, to)
		return
	}
	q.Editor.SetText(sqltext.FormatWith(q.Editor.Text(), d, SplitOptions(q.a.Settings())))
}

// currentStatement is the range of the statement a run would send, for
// the editor to show it; cached until the text or the caret moves.
func (q *Tab) currentStatement() (int, int, bool) {
	start, end := q.Editor.Selection()
	if start != end {
		return 0, 0, false
	}
	text := q.Editor.Text()
	key := [2]int{len(text), end}
	if q.stmtText != text || q.stmtKey != key {
		q.stmtText, q.stmtKey = text, key
		st, ok := sqltext.StatementAtWith(text, end, q.Editor.Dialect, SplitOptions(q.a.Settings()))
		q.stmtRange = [2]int{st.Start, st.End}
		q.stmtOK = ok
		if ok {
			first, _ := q.Editor.LineCol(st.Start)
			last, _ := q.Editor.LineCol(max(st.Start, st.End-1))
			q.Editor.CurrentLines = [2]int{first, last}
		}
	}
	return q.stmtRange[0], q.stmtRange[1], q.stmtOK
}

// ResultEditable reports whether the result in front takes edits now.
func (q *Tab) ResultEditable() bool {
	return q.resultIdx < len(q.results) && q.results[q.resultIdx].view != nil && q.results[q.resultIdx].view.ReadOnly() == ""
}

// SplitOptions is how the user's settings split statements.
func SplitOptions(s *settings.Settings) sqltext.SplitOptions {
	if s.SemicolonOnly {
		return sqltext.SplitOptions{Mode: sqltext.SemicolonOnly}
	}
	return sqltext.SplitOptions{Mode: sqltext.BlankLineAndSemicolon}
}

// target is the range the editor's menu acts on: the selection, else the
// statement at the caret.
func (q *Tab) target() (int, int, bool) {
	if start, end := q.Editor.Selection(); start != end {
		return start, end, true
	}
	return q.currentStatement()
}

// changeCase upper- or lower-cases the selection, or the statement at
// the caret.
func (q *Tab) changeCase(upper bool) {
	if start, end, ok := q.target(); ok {
		q.Editor.SetText(sqltext.ChangeCase(q.Editor.Text(), start, end, q.Editor.Dialect, upper))
		q.Editor.Select(start, end)
	}
}

// toggleComment comments out, or in, the lines of the selection or the
// caret.
func (q *Tab) toggleComment() {
	s, e := q.Editor.Selection()
	text, from, to := sqltext.ToggleComment(q.Editor.Text(), s, e)
	q.Editor.SetText(text)
	q.Editor.Select(from, to)
}

// editorMenu is the editor's context menu: running, editing, formatting.
func (q *Tab) editorMenu(m *ui.Menu) {
	m.Submenu("Run", func(m *ui.Menu) {
		keymap.Item(m.Item("Run Statement"), keymap.Run).OnClick(func() {
			q.Run(RunStatement)
		})
		keymap.Item(m.Item("Run in New Tab"), keymap.RunInNewTab).OnClick(func() {
			q.Run(RunNewTab)
		})
		keymap.Item(m.Item("Run Script"), keymap.RunScript).OnClick(func() {
			q.Run(RunScript)
		})
		keymap.Item(m.Item("Explain Plan"), keymap.Explain).OnClick(func() {
			q.Run(RunExplain)
		})
		keymap.Item(m.Item("Explain Analyze"), keymap.ExplainAnalyze).OnClick(func() {
			q.Run(RunExplainAnalyze)
		})
		keymap.Item(m.Item("Preview Changes"), keymap.PreviewChanges).OnClick(func() {
			q.Run(RunPreview)
		})
		m.Separator()
		m.Item("Export from Query…").OnClick(func() {
			q.exportFromQuery()
		})
	})
	m.Separator()
	keymap.Item(m.Item("Find…"), keymap.Find).OnClick(func() {
		q.Editor.State.Run(code.Find)
	})
	keymap.Item(m.Item("Replace…"), keymap.Replace).OnClick(func() {
		q.Editor.State.Run(code.FindReplace)
	})
	keymap.Item(m.Item("Go to Statement…"), keymap.GoToStatement).OnClick(func() {
		q.openOutline()
	})
	keymap.Item(m.Item("Go to Definition"), keymap.GoToDefinition).OnClick(func() {
		q.goToDefinition()
	})
	keymap.Item(m.Item("Find Usages"), keymap.FindUsages).OnClick(func() {
		q.findUsages()
	})
	keymap.Item(m.Item("Rename in File…"), keymap.Rename).OnClick(func() {
		q.askRename()
	})
	m.Separator()
	keymap.Item(m.Item("Save As…"), keymap.SaveAs).OnClick(func() {
		q.a.SaveSQLFile(q, true)
	})
	start, end, ok := q.target()
	noStmt := widgets.When(!ok, "Place the caret on a statement or select text first")
	m.Submenu("Format", func(m *ui.Menu) {
		keymap.Item(m.Item("Format SQL"), keymap.Format).OnClick(func() {
			q.format()
		})
		widgets.MenuItem(m.Item("To Upper Case"), noStmt).OnClick(func() {
			q.changeCase(true)
		})
		widgets.MenuItem(m.Item("To Lower Case"), noStmt).OnClick(func() {
			q.changeCase(false)
		})
		m.Item("Toggle Comment").OnClick(func() {
			q.toggleComment()
		})
	})
	widgets.MenuItem(m.Item("Copy Statement"), noStmt).OnClick(func() {
		q.a.WriteClipboard(q.Editor.Text()[start:end])
	})
	widgets.MenuItem(m.Item("Save as Snippet…"), noStmt).OnClick(func() {
		q.a.AskSnippet(q)
	})
}

// lendSession lends the editor's session to an export of its statement,
// for it to see the editor's schema, temporary tables and transaction:
// once nothing runs there and no result reads rows from it. Without a
// session yet, the export opens its own, which knows as much.
func (q *Tab) lendSession() (sess *db.Session, done func(), why string) {
	if why = q.cursorOpen(); why == "" {
		why = q.sessionBusy(nil)
	}
	sess, done, why = host.LendSession(q.a, q.Session(), why, &q.exports, func(own, inside db.TxState) {
		q.bumpRun()
		if !q.closed {
			q.setTx(own, inside)
		}
	})
	if done != nil {
		q.bumpRun()
	}
	return sess, done, why
}

// exportFromQuery exports the rows of the statement at the caret, or the
// one selected, without showing them first; its parameters are asked as
// a run asks them.
func (q *Tab) exportFromQuery() {
	if q.refuseAnotherConnection() {
		return
	}
	stmts, _ := q.statements(RunStatement)
	if len(stmts) != 1 {
		q.a.ShowError("Which statement?", "Put the caret in one statement, or select only one, to export its rows.")
		return
	}
	stmt := stmts[0]
	q.withParams(stmts, func(values map[string]params.Input) {
		sql, args, _, err := params.Bind(stmt, q.Conn.Config.Engine, q.Editor.Dialect, values)
		if err != nil {
			q.a.ShowReport(widgets.ErrorReportOf("Could not bind the parameters", err))
			return
		}
		dataview.OpenExport(q.a, dataview.ExportSource{Conn: q.Conn, Database: q.Database, Name: "query", SQL: sql, Args: args, OnSession: q.lendSession})
	})
}
