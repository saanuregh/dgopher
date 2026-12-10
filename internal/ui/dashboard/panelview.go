package dashboard

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/lists"
	"dgopher/internal/params"
	"dgopher/internal/project"
	"dgopher/internal/safety"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo/ui"
)

func (t *Tab) View(c *ui.Context) {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	if t.lastRun.IsZero() {
		t.refreshAll(false)
	}
	t.autoRefresh(c)
	ui.Column(c).Grow(1).Children(func() {
		widgets.Bar(c, "Dashboard", func() {
			widgets.BarTitle(c, func() {
				ui.Icon(c, widgets.IconLayers).TextColor(pal.Muted).FontSize(widgets.IconMedium)
				ui.Text(c, t.d.Name).Bold().SingleLine()
				// Where every panel runs, once, when that is one place: the
				// panels then leave it out.
				if len(t.d.Panels) > 0 && t.oneWhere() {
					ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
						if cn := t.conn(t.d.Panels[0]); cn != nil {
							widgets.ConnState(c, cn)
						}
						ui.Text(c, t.where(t.d.Panels[0])).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine()
					})
				}
				if !t.lastRun.IsZero() {
					ui.Text(c, "Read at "+t.lastRun.Format(time.TimeOnly)).FontSize(widgets.TextSmall).TextColor(pal.Muted)
				}
			})
			ui.Spacer(c)
			labels := lists.Map(Refreshes, refreshLabel)
			if ui.Select(c, &t.refresh, labels).Label("Refresh").FontSize(widgets.TextBody).Changed() {
				t.d.Refresh = Refreshes[max(slices.Index(labels, t.refresh), 0)]
				t.save()
			}
			if widgets.ToolButton(c, widgets.IconRefresh, "Refresh", keymap.Hint("Run every panel again", keymap.Refresh)).Clicked() ||
				!t.editing && t.h.KeysTo(t) && keymap.Pressed(c, keymap.Refresh) {
				t.refreshAll(true)
			}
			if widgets.ToolButton(c, widgets.IconPlus, "Add Panel", "A panel of a query you write here").Clicked() {
				t.addPanel()
			}
			label, icon := "Edit", widgets.IconPencil
			if t.editing {
				label, icon = "Done", widgets.IconCheck
			}
			if widgets.ToolButton(c, icon, label, "Arrange, resize and change the panels").Clicked() {
				if t.editing {
					t.saveIfDirty()
				}
				t.editing = !t.editing
			}
		})
		if len(t.fields) > 0 {
			t.paramsBar(c)
		}
		if t.err != "" {
			ui.Row(c).Padding(6, 12).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, t.err).TextColor(th.Danger).Selectable().Grow(1).Shrink(1)
				if strings.Contains(t.err, project.ErrChanged.Error()) && ui.Button(c, "Reload").Clicked() {
					t.Reload()
				}
			})
		}
		if len(t.d.Panels) == 0 {
			ui.Text(c, "No panels yet: Add Panel writes one's query here, or, in an editor, Add to Dashboard puts the statement at its caret here.").TextColor(pal.Muted).Padding(16)
			return
		}
		// The canvas as the chrome, so the panels on it come forward.
		ui.Scroll(c).Grow(1).Background(pal.Sidebar).Children(func() {
			ui.Column(c).Padding(12).Gap(12).Children(func() {
				// Panels flow in rows of Columns grid columns.
				for start := 0; start < len(t.d.Panels); {
					end, used := start, 0
					for end < len(t.d.Panels) && used+t.d.Panels[end].Width <= Columns {
						used += t.d.Panels[end].Width
						end++
					}
					end = max(end, start+1)
					first := start
					// A row is as high as its highest panel, every panel of it so.
					height := float32(0)
					for i := first; i < end; i++ {
						height = max(height, t.panelHeight(i))
					}
					ui.Row(c.Key(fmt.Sprint("row-", first))).Gap(12).Children(func() {
						for i := first; i < end; i++ {
							t.panelView(c, i, height)
						}
						if rest := Columns - used; rest > 0 && used > 0 {
							ui.Box(c).Grow(float32(rest))
						}
					})
					start = end
				}
			})
		})
	})
	// The panels drawn, the changes asked of their list are made.
	for _, change := range t.later {
		change()
	}
	t.later = nil
}

// autoRefresh runs the panels again when the interval has passed since
// they last ran, and asks for a frame then; only while the tab shows.
func (t *Tab) autoRefresh(c *ui.Context) {
	if t.d.Refresh == 0 || t.lastRun.IsZero() {
		return
	}
	next := t.lastRun.Add(time.Duration(t.d.Refresh) * time.Second)
	if wait := time.Until(next); wait > 0 {
		c.After(wait)
		return
	}
	t.refreshAll(false)
}

// paramsBar edits the parameters the panels take, applied on Enter or
// Apply.
func (t *Tab) paramsBar(c *ui.Context) {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	ui.Row(c).Padding(widgets.PadBarY, widgets.PadBarX).Gap(10).Wrap().AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(th.Border).Children(func() {
		submitted := false
		for i := range t.fields {
			f := &t.fields[i]
			ui.Row(c.Key("param-" + f.key)).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Text(c, f.key).Font(widgets.MonoFont).FontSize(widgets.TextSmall).TextColor(pal.Muted)
				if ui.TextInput(c, &f.value).Width(140).FontSize(widgets.TextBody).Label("Parameter " + f.key).Submitted() {
					submitted = true
				}
				ui.Select(c, &f.kind, params.Kinds).Width(90).Label("Kind of " + f.key)
			})
		}
		if ui.Button(c, "Apply").Clicked() || submitted {
			t.applyParams()
		}
	})
}

// panelHeight is how high a panel draws its view: a single value less
// high than a chart or rows, unless edited.
func (t *Tab) panelHeight(i int) float32 {
	height := float32(panelHeight)
	if t.d.Panels[i].View == ViewValue && !t.editing {
		height = valuePanelHeight
	}
	if t.panels[i].editSQL {
		height += 160
	}
	return height
}

// panelView draws a panel: its title and state, its result as its view
// says, and, in edit mode, its settings.
func (t *Tab) panelView(c *ui.Context, i int, height float32) {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	p, s := &t.d.Panels[i], t.panels[i]
	_, failed := t.connState(*p)
	cn := t.conn(*p)
	// Where a panel runs, when the panels run in more than one place or it
	// is not connected: otherwise the same line on every panel.
	showWhere := t.editing || !t.oneWhere() || cn == nil || cn.Status != connection.StatusConnected
	panel := ui.Column(c.Key(s.key)).Grow(float32(p.Width)).Basis(0).Height(height).Radius(widgets.RadiusLarge).Background(th.Background).Border(1, th.Border).Clip()
	panel.Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.08))
	panel.Children(func() {
		head := ui.Column(c).Padding(8, 12, 4, 12).Gap(6)
		if t.editing || s.editSQL {
			head.PaddingY(8).BorderWidth(0, 0, 1, 0).BorderColor(th.Border)
		}
		head.Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).Shrink(1).Children(func() {
					if t.editing {
						if ui.TextInput(c, &s.title).FontSize(widgets.TextBody).Label("Panel title").Changed() {
							p.Title, t.dirty = strings.TrimSpace(s.title), true
						}
					} else {
						ui.Text(c, p.Title).FontWeight(600).FontSize(widgets.TextBody).SingleLine()
					}
					if showWhere {
						ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
							if cn != nil {
								widgets.ConnState(c, cn)
							}
							ui.Text(c, t.where(*p)).FontSize(widgets.TextMeta).TextColor(pal.Muted).SingleLine().Shrink(1)
						})
					}
				})
				switch {
				case s.src != nil:
					// How much and how fast, on every panel: there when
					// pointed at, as a detail.
					stats := ui.Text(c, widgets.Count(len(s.src.Rows), "row")+" · "+s.took.Round(time.Millisecond).String()).FontSize(widgets.TextMeta).FontFeatures("tnum").TextColor(pal.Muted).Tooltip("Read at " + s.at.Format(time.TimeOnly))
					shown := float32(0)
					if panel.Hovered() || t.editing {
						shown = 1
					}
					stats.Opacity(stats.AnimateTo("shown", shown, ui.Animation{Duration: 120 * time.Millisecond}))
				}
			})
			// Under the title, wrapping in a narrow panel.
			if t.editing {
				widgets.AppearBar(ui.Row(c.Key("panel-tools")).Gap(6).Wrap().AlignItems(ui.Center)).Children(func() { t.panelTools(c, i) })
			}
		})
		if s.editSQL {
			ui.Column(c).Height(196).Padding(widgets.PadBarY, widgets.PadBarX).Gap(6).BorderWidth(0, 0, 1, 0).BorderColor(th.Border).Children(func() {
				cn := t.whereView(c, s)
				area := &s.sqlArea
				area.Label, area.Language, area.FontSize = "Panel query", editor.LanguageSQL, 12
				area.Dialect = safety.Dialect(db.Postgres)
				if cn != nil {
					area.Dialect = safety.Dialect(cn.Config.Engine)
				}
				area.NoLineNumbers, area.NoFolding = true, true
				el, _ := area.View(c, &s.sql)
				el.Grow(1)
				ui.Row(c).Gap(6).Children(func() {
					ui.Spacer(c)
					if ui.Button(c, "Cancel").Clicked() {
						s.sql, s.editSQL = p.SQL, false
						if s.isNew {
							t.later = append(t.later, func() { t.dropNew(s) })
						}
					}
					why := whyNotSaveAndRun(s.sql, cn)
					if widgets.Unavailable(ui.PrimaryButton(c, "Save and Run"), why).Clicked() && why == "" {
						p.SQL, s.editSQL, s.isNew = s.sql, false, false
						p.Connection, p.Database = strings.TrimPrefix(cn.Config.ID, t.Project.Prefix), s.database
						t.save()
						t.syncFields()
						t.runPanel(i, true)
					}
				})
			})
		}
		switch {
		case failed != "":
			widgets.ErrorBlock(c, t.h.ConnectionReport(cn), t.h.ShowReport)
		case s.err != "":
			widgets.ErrorBlock(c, widgets.ErrorReport{Title: "Could not run the panel", Detail: s.err}, t.h.ShowReport)
		case s.src == nil:
		case p.View == ViewValue:
			valueView(c, s)
		case p.View == ViewTable:
			tableView(c, s)
		default:
			t.chartView(c, p, s)
		}
	})
}

// oneWhere reports whether the panels all run in one place.
func (t *Tab) oneWhere() bool {
	for _, p := range t.d.Panels[min(1, len(t.d.Panels)):] {
		if t.where(p) != t.where(t.d.Panels[0]) {
			return false
		}
	}
	return true
}

// where is where a panel runs, as its header shows it: its connection,
// and its database when not the connection's own; the ID of a connection
// the project lacks.
func (t *Tab) where(p Panel) string {
	cn := t.conn(p)
	switch {
	case cn == nil:
		return p.Connection
	case p.Database != "" && p.Database != cn.Config.Database:
		return cn.Config.Name + " · " + p.Database
	}
	return cn.Config.Name
}

// whereView chooses the connection and database a panel's query being
// edited runs on, and returns the connection chosen, nil for none. A
// connection's other databases list once it is open: choosing it opens it.
func (t *Tab) whereView(c *ui.Context, s *panelState) *connection.Conn {
	var conns []*connection.Conn
	for _, cn := range t.h.ProjectConns(t.Project) {
		if cn.Config.Engine.IsSQL() {
			conns = append(conns, cn)
		}
	}
	labels := t.connLabels(conns)
	var chosen *connection.Conn
	label := ""
	if i := slices.IndexFunc(conns, func(cn *connection.Conn) bool { return cn.Config.ID == s.connID }); i >= 0 {
		chosen, label = conns[i], labels[i]
	}
	ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "Runs on").FontSize(widgets.TextSmall).TextColor(widgets.PaletteOf(c).Muted)
		if ui.Select(c, &label, labels).Width(220).Label("Panel connection").Changed() {
			if i := slices.Index(labels, label); i >= 0 {
				s.connID = conns[i].Config.ID
			}
			s.database = "" // the new one's own
		}
		if chosen != s.picked {
			s.picked = chosen
			if chosen != nil && chosen.Status == connection.StatusIdle {
				t.h.Connect(chosen, nil)
			}
		}
		if chosen == nil {
			return
		}
		if chosen.SwitchesDatabase() {
			database := cmp.Or(s.database, chosen.Config.Database)
			if ui.Select(c, &database, chosen.Databases).Width(200).Label("Panel database").Changed() {
				s.database = database
				if database == chosen.Config.Database {
					s.database = ""
				}
			}
		}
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
// its place, its query, and its removal. Changes of the list of panels
// wait for the panels to be drawn.
func (t *Tab) panelTools(c *ui.Context, i int) {
	p, s := &t.d.Panels[i], t.panels[i]
	if ui.Select(c, &s.view, Views).Width(90).Label("Panel view").Changed() {
		p.View = s.view
		t.save()
	}
	// Icons, each named by its tooltip, in three groups: the panel's
	// size, its place, and its query and removal. As bare signs ("−",
	// "+", "←", "→") they said nothing, and with the words beside them
	// they wrapped in a narrow panel.
	tool := func(ic *ui.SVG, label, tip, why string) bool {
		return widgets.Clicked(widgets.IconButton(c, ic, label).Tooltip(tip), why)
	}
	divider := func() { ui.Divider(c).Margin(4, 2) }
	divider()
	if tool(widgets.IconMinus, "Narrower", "Make the panel narrower", widgets.When(p.Width <= 1, "The panel is as narrow as it gets")) {
		p.Width--
		t.save()
	}
	if tool(widgets.IconPlus, "Wider", "Make the panel wider", widgets.When(p.Width >= Columns, "The panel is as wide as the dashboard")) {
		p.Width++
		t.save()
	}
	divider()
	if tool(widgets.IconArrowLeft, "Earlier", "Move the panel earlier", widgets.When(i == 0, "The panel is the first")) {
		t.later = append(t.later, func() { t.swap(s, -1) })
	}
	if tool(widgets.IconArrowRight, "Later", "Move the panel later", widgets.When(i == len(t.d.Panels)-1, "The panel is the last")) {
		t.later = append(t.later, func() { t.swap(s, 1) })
	}
	divider()
	if widgets.ToggleIconButton(c, widgets.IconPencil, "SQL", s.editSQL).Tooltip("Change the panel's query, and where it runs").Clicked() {
		s.editSQL, s.sql, s.connID, s.database, s.picked = !s.editSQL, p.SQL, "", p.Database, nil
		if cn := t.conn(*p); cn != nil {
			s.connID = cn.Config.ID
		}
	}
	if cn := t.conn(*p); cn != nil && tool(widgets.IconCode, "Editor", "Open the panel's query in an editor", "") {
		t.h.NewQueryTab(cn, p.Database, p.SQL)
	}
	if tool(widgets.IconTrash, "Remove", "Remove the panel from the dashboard", "") {
		t.later = append(t.later, func() { t.remove(s) })
	}
}

// swap moves a panel by one place, earlier or later.
func (t *Tab) swap(s *panelState, by int) {
	i := slices.Index(t.panels, s)
	j := i + by
	if i < 0 || j < 0 || j >= len(t.panels) {
		return
	}
	t.d.Panels[i], t.d.Panels[j] = t.d.Panels[j], t.d.Panels[i]
	t.panels[i], t.panels[j] = t.panels[j], t.panels[i]
	t.save()
}

// remove removes a panel, which the toast's Undo puts back.
func (t *Tab) remove(s *panelState) {
	i := slices.Index(t.panels, s)
	if i < 0 {
		return
	}
	removed := t.d.Panels[i]
	t.d.Panels = slices.Delete(t.d.Panels, i, i+1)
	t.panels = slices.Delete(t.panels, i, i+1)
	t.save()
	t.syncFields()
	t.h.Toast("Removed "+removed.Title, "Undo", func() {
		if t.closed {
			return
		}
		at := min(i, len(t.d.Panels))
		t.d.Panels = slices.Insert(t.d.Panels, at, removed)
		t.panels = slices.Insert(t.panels, at, s)
		t.save()
		t.syncFields()
	})
}
