package dashboard

import (
	"cmp"
	"slices"
	"strings"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// panelSQLEditor draws the inline query and connection editor for a panel.
func (t *Tab) panelSQLEditor(s *panelState) {
	ui.Column().Style(style.Height(196), style.Padding(widgets.PadBarY, widgets.PadBarX), style.Gap(widgets.Space(widgets.SpaceSM)), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 1, 0)).Children(func() {
		chosen := t.whereView(s)
		area := &s.sqlArea
		area.Label, area.Language, area.FontSize = "Panel query", editor.LanguageSQL, 0
		area.NoLineNumbers, area.NoFolding = true, true
		setDialect := func(cn *connection.Conn, refresh bool) {
			d := db.LexDialect(db.Postgres)
			if cn != nil {
				d = db.LexDialect(cn.Config.Engine)
			}
			if area.Dialect != d {
				area.Dialect = d
				if refresh {
					area.Refresh()
				}
			}
		}
		setDialect(ui.Untrack(chosen), false)
		el := area.View(s.sql)
		el.Style(style.Grow(1))
		s.sqlEl = el
		ui.Watch(chosen, func(cn, _ *connection.Conn) {
			setDialect(cn, true)
		})
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
			ui.Spacer()
			ui.Button("Cancel").OnClick(func() {
				if p := t.panelOf(s); p != nil {
					s.sql.Set(p.SQL)
				}
				s.editSQL.Set(false)
				if s.isNew {
					t.dropNew(s)
				}
			})
			why := func() string {
				return whyNotSaveAndRun(s.sql.Get(), chosen())
			}
			widgets.OnClick(ui.PrimaryButton("Save and Run"), why, func() {
				at := slices.Index(t.panels, s)
				cn := ui.Untrack(chosen)
				if at < 0 || cn == nil {
					return
				}
				p := &t.d.Panels[at]
				p.SQL, s.isNew = s.sql.Peek(), false
				s.editSQL.Set(false)
				p.Connection = strings.TrimPrefix(cn.Config.ID, t.Project.Prefix)
				p.Database = s.database.Peek()
				t.bumpWhere()
				t.save()
				t.syncFields()
				t.runPanel(at, true)
			})
		})
	})
}

// whereView chooses the connection and database a panel's query being
// edited runs on, and returns a reactive getter of the connection chosen,
// nil for none. A connection's other databases list once it is open:
// choosing it opens it.
func (t *Tab) whereView(s *panelState) func() *connection.Conn {
	sqlConns := func() []*connection.Conn {
		var conns []*connection.Conn
		for _, cn := range t.h.ProjectConns(t.Project) {
			if cn.Config.Engine.IsSQL() {
				conns = append(conns, cn)
			}
		}
		return conns
	}
	chosen := func() *connection.Conn {
		id := s.connID.Get()
		for _, cn := range sqlConns() {
			if cn.Config.ID == id {
				return cn
			}
		}
		return nil
	}
	labelFor := func(id string) string {
		conns := sqlConns()
		labels := t.connLabels(conns)
		if i := slices.IndexFunc(conns, func(cn *connection.Conn) bool { return cn.Config.ID == id }); i >= 0 {
			return labels[i]
		}
		return ""
	}
	labelSig := ui.NewSignal(labelFor(s.connID.Peek()))
	ui.Watch(s.connID.Get, func(id, _ string) {
		labelSig.Set(labelFor(id))
	})
	ui.Watch(chosen, func(cn, _ *connection.Conn) {
		if cn != s.picked {
			s.picked = cn
			if cn != nil && cn.Status == connection.StatusIdle {
				t.h.Connect(cn, nil)
			}
		}
	})
	ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
		ui.Text("Runs on").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
		ui.Select(labelSig, func() []string {
			conns := sqlConns()
			for _, cn := range conns {
				t.h.TrackConn(cn)
			}
			return t.connLabels(conns)
		}).Style(style.Width(220)).Label("Panel connection").OnChange(func() {
			conns := sqlConns()
			labels := t.connLabels(conns)
			if i := slices.Index(labels, labelSig.Peek()); i >= 0 {
				s.connID.Set(conns[i].Config.ID)
			}
			s.database.Set("") // the new one's own
		})
		ui.DynamicOn(chosen, func(cn *connection.Conn) {
			if cn == nil || !cn.SwitchesDatabase() {
				return
			}
			dbSig := ui.NewSignal(cmp.Or(s.database.Peek(), cn.Config.Database))
			ui.Watch(s.database.Get, func(dbName, _ string) {
				dbSig.Set(cmp.Or(dbName, cn.Config.Database))
			})
			ui.Select(dbSig, func() []string {
				t.h.TrackConn(cn)
				return cn.Databases
			}).Style(style.Width(200)).Label("Panel database").OnChange(func() {
				database := dbSig.Peek()
				if database == cn.Config.Database {
					s.database.Set("")
				} else {
					s.database.Set(database)
				}
			})
		})
	})
	return chosen
}

// connLabels name connections by their names, a name two share with
// their IDs in the project too.
func (t *Tab) connLabels(conns []*connection.Conn) []string {
	out := make([]string, len(conns))
	for i, cn := range conns {
		out[i] = cn.Config.Name
		if slices.ContainsFunc(conns, func(o *connection.Conn) bool { return o != cn && o.Config.Name == cn.Config.Name }) {
			out[i] += " (" + strings.TrimPrefix(cn.Config.ID, t.Project.Prefix) + ")"
		}
	}
	return out
}

// panelTools are a panel's settings in edit mode: its view, its width,
// its place, its query, and its removal.
func (t *Tab) panelTools(s *panelState) {
	ui.Select(s.view, Views).Style(style.Width(90)).Label("Panel view").OnChange(func() {
		if p := t.panelOf(s); p != nil {
			p.View = s.view.Peek()
			t.save()
		}
	})
	// Icons, each named by its tooltip, in three groups: the panel's
	// size, its place, and its query and removal. As bare signs ("−",
	// "+", "←", "→") they said nothing, and with the words beside them
	// they wrapped in a narrow panel.
	tool := func(ic *ui.SVG, label, tip string, why func() string, fn func()) {
		widgets.OnClickTip(widgets.IconButton(ic, label), tip, why, fn)
	}
	divider := func() { ui.Divider().Style(style.Margin(4, 2)) }
	divider()
	tool(widgets.IconMinus, "Narrower", "Make the panel narrower", func() string {
		t.layoutVer.Get()
		p := t.panelOf(s)
		return widgets.When(p == nil || p.Width <= 1, "The panel is as narrow as it gets")
	}, func() {
		if p := t.panelOf(s); p != nil && p.Width > 1 {
			p.Width--
			t.bumpLayout()
			t.save()
		}
	})
	tool(widgets.IconPlus, "Wider", "Make the panel wider", func() string {
		t.layoutVer.Get()
		p := t.panelOf(s)
		return widgets.When(p == nil || p.Width >= Columns, "The panel is as wide as the dashboard")
	}, func() {
		if p := t.panelOf(s); p != nil && p.Width < Columns {
			p.Width++
			t.bumpLayout()
			t.save()
		}
	})
	divider()
	tool(widgets.IconArrowLeft, "Earlier", "Move the panel earlier", func() string {
		t.layoutVer.Get()
		return widgets.When(slices.Index(t.panels, s) <= 0, "The panel is the first")
	}, func() {
		t.swap(s, -1)
	})
	tool(widgets.IconArrowRight, "Later", "Move the panel later", func() string {
		t.layoutVer.Get()
		i := slices.Index(t.panels, s)
		return widgets.When(i < 0 || i >= len(t.panels)-1, "The panel is the last")
	}, func() {
		t.swap(s, 1)
	})
	divider()
	widgets.ToggleIconButton(widgets.IconPencil, "SQL", s.editSQL).Tooltip("Change the panel's query, and where it runs").OnClick(func() {
		p := t.panelOf(s)
		if p == nil {
			return
		}
		next := !s.editSQL.Peek()
		s.sql.Set(p.SQL)
		if cn := t.conn(*p); cn != nil {
			s.connID.Set(cn.Config.ID)
		} else {
			s.connID.Set("")
		}
		s.database.Set(p.Database)
		s.picked = nil
		s.editSQL.Set(next)
	})
	ui.Show(func() bool {
		t.whereVer.Get()
		t.layoutVer.Get()
		p := t.panelOf(s)
		return p != nil && t.conn(*p) != nil
	}, func() {
		widgets.IconButton(widgets.IconCode, "Editor").Tooltip("Open the panel's query in an editor").OnClick(func() {
			if p := t.panelOf(s); p != nil {
				if cn := t.conn(*p); cn != nil {
					t.h.NewQueryTab(cn, p.Database, p.SQL)
				}
			}
		})
	})
	widgets.IconButton(widgets.IconTrash, "Remove").Tooltip("Remove the panel from the dashboard").OnClick(func() {
		t.remove(s)
	})
}
