package app

import (
	"strings"

	"dgopher/internal/project"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// snippetForm names the SQL of an editor to keep it as a snippet of its
// project.
type snippetForm struct {
	open    *ui.Signal[bool]
	project *project.Project
	name    *ui.Signal[string]
	keyword *ui.Signal[string]
	sql     string
	err     *ui.Signal[string]
	dismiss widgets.DismissGuard
}

// AskSnippet keeps the selection of an editor, or its statement at the
// caret, as a snippet.
func (a *App) AskSnippet(q *query.Tab) {
	text := q.Editor.SelectedText()
	if text == "" {
		if st, ok := sqltext.StatementAtWith(q.Editor.Text(), q.Editor.Caret(), q.Editor.Dialect, query.SplitOptions(a.Settings())); ok {
			text = st.Text
		}
	}
	if strings.TrimSpace(text) == "" {
		a.ShowError("Nothing to keep", "Select some SQL, or put the caret in a statement.")
		return
	}
	a.dialogSlots.snippetForm.Set(&snippetForm{
		open:    ui.NewSignal(true),
		project: q.Conn.Project,
		sql:     text,
		name:    ui.NewSignal(widgets.OneLine(text, 40)),
		keyword: ui.NewSignal(""),
		err:     ui.NewSignal(""),
	})
}

func (f *snippetForm) view(a *App) *ui.Signal[bool] {
	submit := func() {
		name := strings.TrimSpace(f.name.Peek())
		if name == "" {
			return
		}
		keyword := strings.TrimSpace(f.keyword.Peek())
		if strings.ContainsFunc(keyword, func(r rune) bool { return !query.IsIdentRune(r) }) {
			f.err.Set("A keyword is one word: letters, digits and _.")
			return
		}
		if err := f.project.Writable(); err != nil {
			a.ShowReport(widgets.ErrorReportOf("Could not save the snippet", err))
			return
		}
		replaced := false
		p := f.project
		for i := range p.Snippets {
			if p.Snippets[i].Name == name {
				p.Snippets[i].SQL, p.Snippets[i].Keyword, replaced = f.sql, keyword, true
			}
		}
		if !replaced {
			p.Snippets = append(p.Snippets, project.Snippet{Name: name, SQL: f.sql, Keyword: keyword})
		}
		a.saveProject(p)
		f.dismiss.AllowClose()
		f.open.Set(false)
		a.Toast("Saved snippet "+name, "", nil)
	}
	widgets.Modal(f.open, widgets.DialogMedium, func() {
		ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle("Save as Snippet")
			ui.TextInput(f.name).Placeholder("Name").OnSubmit(submit).AutoFocus().Label("Name")
			ui.TextInput(f.keyword).Placeholder("Keyword that completes to it, as recent").OnSubmit(submit).Label("Keyword").Style(style.Font(widgets.MonoFont))
			ui.ScrollView().Style(style.MaxHeight(200), style.Radius(widgets.RadiusLarge), style.Background(widgets.EditorBgColor())).Children(func() {
				ui.Text(f.sql).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.Padding(widgets.Pad(widgets.SpaceMD)))
			})
			ui.Text("Saved in "+project.File+" of "+f.project.Name+", to share with the project; inserted from the command palette into any of its editors, or by typing its keyword. Fields to fill in are written ${1:default}, $2, and $0 where the caret ends; Tab goes from one to the next.").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
			ui.DynamicOn(f.err.Get, func(msg string) {
				if msg != "" {
					widgets.FormError(msg)
				}
			})
			widgets.DialogFooter(f.open, "Save", submit)
		})
	})
	f.dismiss.Keep(f.open, func() any { return [3]string{f.name.Peek(), f.keyword.Peek(), f.sql} }, nil)
	return f.open
}

func (*snippetForm) onClose(*App) {}

// insertSnippet puts a snippet's SQL at the caret of the editor in front,
// or opens an editor with it.
func (a *App) insertSnippet(s project.Snippet) {
	if q, ok := a.ActiveTab().(*query.Tab); ok {
		q.InsertSnippet(s.SQL)
		return
	}
	if cn := a.activeConn(); cn != nil && cn.Config.Engine.IsSQL() {
		a.newQueryFile(cn, "", "", func(q *query.Tab) { q.InsertSnippet(s.SQL) })
		return
	}
	a.WriteClipboard(query.SnippetText(s.SQL))
	a.Toast("Copied "+s.Name+": no editor is open", "", nil)
}

// snippetItems lists the snippets in the command palette.
func (a *App) snippetItems() []paletteItem {
	var out []paletteItem
	p := a.currentProject()
	if p == nil {
		return nil
	}
	for _, s := range p.Snippets {
		out = append(out, paletteItem{title: s.Name, detail: widgets.OneLine(s.SQL, 60), group: "Snippet", icon: widgets.IconCode, run: func() { a.insertSnippet(s) }})
	}
	return out
}
