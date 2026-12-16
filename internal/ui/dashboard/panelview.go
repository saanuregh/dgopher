package dashboard

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/keymap"
	"dgopher/internal/lists"
	"dgopher/internal/params"
	"dgopher/internal/project"
	"dgopher/internal/ui/chart"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (t *Tab) View() {
	c := ui.Current()
	if t.lastRun.Peek().IsZero() {
		c.Post(func() {
			if !t.closed && t.lastRun.Peek().IsZero() {
				t.refreshAll(false)
			}
		})
	}
	t.autoRefresh(c)
	root := ui.Column().Style(style.Grow(1))
	keymap.ScopeElement(root, keymap.Grid)
	keymap.OnWhen(keymap.Refresh, func() bool {
		return !t.editing.Peek() && t.h.KeysTo(t)
	}, func() {
		t.refreshAll(true)
	})
	root.Children(func() {
		widgets.Bar("Dashboard", func() {
			widgets.BarTitle(func() {
				ui.Icon(widgets.IconLayers).Style(style.TextColor(widgets.MutedColor()), style.FontSize(widgets.IconMedium))
				ui.Text(t.name).Style(style.FontWeight(style.Bold), style.SingleLine(true))
				// Where every panel runs, once, when that is one place: the
				// panels then leave it out.
				ui.Dynamic(func() {
					t.layoutVer.Get()
					t.whereVer.Get()
					if len(t.d.Panels) == 0 || !t.oneWhere() {
						return
					}
					p0 := t.d.Panels[0]
					cn := t.conn(p0)
					where := t.where(p0)
					ui.Row().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
						if cn != nil {
							widgets.ConnState(cn, host.ConnStatus(t.h, cn))
						}
						ui.Text(where).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true))
					})
				})
				ui.Show(func() bool { return !t.lastRun.Get().IsZero() }, func() {
					ui.Text(func() string {
						return "Read at " + t.lastRun.Get().Format(time.TimeOnly)
					}).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
				})
			})
			ui.Spacer()
			labels := lists.Map(Refreshes, refreshLabel)
			ui.Select(t.refresh, labels).Label("Refresh").Style(style.FontSize(widgets.TextBody)).OnChange(func() {
				t.d.Refresh = Refreshes[max(slices.Index(labels, t.refresh.Peek()), 0)]
				t.refreshSec.Set(t.d.Refresh)
				t.save()
			})
			widgets.ToolButton(widgets.IconRefresh, "Refresh", keymap.Hint("Run every panel again", keymap.Refresh)).OnClick(func() {
				t.refreshAll(true)
			})
			widgets.ToolButton(widgets.IconPlus, "Add Panel", "A panel of a query you write here").OnClick(func() {
				t.addPanel()
			})
			ui.Show(t.editing, func() {
				widgets.ToolButton(widgets.IconCheck, "Done", "Arrange, resize and change the panels").OnClick(func() {
					t.saveIfDirty()
					t.editing.Set(false)
				})
			}, func() {
				widgets.ToolButton(widgets.IconPencil, "Edit", "Arrange, resize and change the panels").OnClick(func() {
					t.editing.Set(true)
				})
			})
		})
		ui.Dynamic(func() {
			t.fieldsVer.Get()
			if len(t.fields) > 0 {
				t.paramsBar()
			}
		})
		ui.Show(func() bool { return t.err.Get() != "" }, func() {
			ui.Row().Style(style.Padding(6, 12), style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Text(t.err).Style(style.TextColor(style.Palette.Danger), style.Grow(1), style.Shrink(1)).Selectable()
				ui.Show(func() bool { return strings.Contains(t.err.Get(), project.ErrChanged.Error()) }, func() {
					ui.Button("Reload").OnClick(t.Reload)
				})
			})
		})
		ui.Show(func() bool {
			t.layoutVer.Get()
			return len(t.panels) == 0
		}, func() {
			ui.Text("No panels yet: Add Panel writes one's query here, or, in an editor, Add to Dashboard puts the statement at its caret here.").
				Style(style.TextColor(widgets.MutedColor()), style.Padding(16))
		}, func() {
			// The canvas as the chrome, so the panels on it come forward.
			ui.ScrollView().Style(style.Grow(1), style.Background(widgets.SidebarColor())).Children(func() {
				ui.Column().Style(style.Padding(12), style.Gap(12)).Children(func() {
					ui.DynamicOn(t.layoutVer.Get, func(uint64) {
						// Panels flow in rows of Columns grid columns.
						for start := 0; start < len(t.d.Panels); {
							end, used := start, 0
							for end < len(t.d.Panels) && used+t.d.Panels[end].Width <= Columns {
								used += t.d.Panels[end].Width
								end++
							}
							end = max(end, start+1)
							first := start
							rowPanels := slices.Clone(t.panels[first:end])
							// A row is as high as its highest panel, every panel of it so.
							rowHeight := func() float32 {
								height := float32(0)
								for _, s := range rowPanels {
									height = max(height, t.panelHeight(s))
								}
								return height
							}
							ui.Row().Key(fmt.Sprint("row-", first)).Style(style.Gap(12)).Children(func() {
								for i := first; i < end; i++ {
									t.panelView(i, t.panels[i], rowHeight)
								}
								if rest := Columns - used; rest > 0 && used > 0 {
									ui.Box().Style(style.Grow(float32(rest)))
								}
							})
							start = end
						}
					})
				})
			})
		})
	})
}

type refreshSpec struct {
	secs    int
	lastRun time.Time
}

// autoRefresh schedules a refresh once the interval has passed since the
// panels last ran, only while the tab is mounted.
func (t *Tab) autoRefresh(c *ui.Context) {
	var cancel func()
	stop := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	ui.OnCleanup(stop)
	ui.Watch(func() refreshSpec {
		return refreshSpec{secs: t.refreshSec.Get(), lastRun: t.lastRun.Get()}
	}, func(spec, _ refreshSpec) {
		stop()
		if spec.secs == 0 || spec.lastRun.IsZero() {
			return
		}
		next := spec.lastRun.Add(time.Duration(spec.secs) * time.Second)
		wait := max(next.Sub(c.Now()), 0)
		cancel = c.After(wait, func() {
			cancel = nil
			if !t.closed {
				t.refreshAll(false)
			}
		})
	})
}

// paramsBar edits the parameters the panels take, applied on Enter or
// Apply.
func (t *Tab) paramsBar() {
	ui.Row().Style(style.Padding(widgets.PadBarY, widgets.PadBarX), style.Gap(10), style.Wrap(true), style.Align(style.Center), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 1, 0)).Children(func() {
		for i := range t.fields {
			f := &t.fields[i]
			ui.Row().Key("param-"+f.key).Style(style.Gap(4), style.Align(style.Center)).Children(func() {
				ui.Text(f.key).Style(style.Font(widgets.MonoFont), style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
				in := ui.TextInput(f.value).OnSubmit(t.applyParams).Style(style.Width(140), style.FontSize(widgets.TextBody)).Label("Parameter " + f.key)
				keymap.InterceptPending(in)
				ui.Select(f.kind, params.Kinds).Style(style.Width(90)).Label("Kind of " + f.key)
			})
		}
		ui.Button("Apply").OnClick(t.applyParams)
	})
}

// panelHeight is how high a panel draws its view: a single value less
// high than a chart or rows, unless edited.
func (t *Tab) panelHeight(s *panelState) float32 {
	height := float32(panelHeight)
	if s.view.Get() == ViewValue && !t.editing.Get() {
		height = valuePanelHeight
	}
	if s.editSQL.Get() {
		height += 160
	}
	return height
}

type panelBodyKey struct {
	mode   uint8 // 0=empty, 1=connFailed, 2=err, 3=value, 4=table, 5=chart
	cn     *connection.Conn
	failed string
	err    string
	src    *chart.Source // nil for mode 3 so valueView keeps its element across refreshes
}

// panelView draws a panel: its title and state, its result as its view
// says, and, in edit mode, its settings.
func (t *Tab) panelView(i int, s *panelState, rowHeight func() float32) {
	p := &t.d.Panels[i]
	hovered := ui.NewSignal(false)
	panel := ui.Column().Key(s.key).Style(
		style.Grow(float32(p.Width)),
		style.Basis(0),
		style.Height(rowHeight),
		style.Radius(widgets.RadiusLarge),
		style.Background(style.Palette.Background),
		style.BorderWidth(1),
		style.BorderColor(style.Palette.Border),
		style.Overflow(style.Clip),
		style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: style.RGBA(0, 0, 0, 0.08)}),
	).OnHover(func(in bool) { hovered.Set(in) })
	panel.Children(func() {
		head := ui.Column().Style(
			style.Gap(6),
			style.Dynamic(func() style.Attr {
				if t.editing.Get() || s.editSQL.Get() {
					return style.Of(
						style.Padding(8, 12),
						style.BorderWidth(0, 0, 1, 0),
						style.BorderColor(style.Palette.Border),
					)
				}
				return style.Padding(8, 12, 4, 12)
			}),
		)
		head.Children(func() {
			ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Column().Style(style.Grow(1), style.Shrink(1)).Children(func() {
					ui.Show(t.editing, func() {
						in := ui.TextInput(s.title).OnChange(func() {
							if p := t.panelOf(s); p != nil {
								p.Title, t.dirty = strings.TrimSpace(s.title.Peek()), true
							}
						}).Style(style.FontSize(widgets.TextBody)).Label("Panel title")
						keymap.InterceptPending(in)
					}, func() {
						ui.Text(func() string {
							_ = s.title.Get()
							if p := t.panelOf(s); p != nil {
								return p.Title
							}
							return ""
						}).Style(style.FontWeight(600), style.FontSize(widgets.TextBody), style.SingleLine(true))
					})
					// Where a panel runs, when the panels run in more than one place or it
					// is not connected: otherwise the same line on every panel.
					ui.Show(func() bool {
						t.whereVer.Get()
						t.layoutVer.Get()
						p := t.panelOf(s)
						if p == nil {
							return false
						}
						cn := t.conn(*p)
						if cn == nil {
							return true
						}
						t.h.TrackConn(cn)
						return t.editing.Get() || !t.oneWhere() || cn.Status != connection.StatusConnected
					}, func() {
						ui.DynamicOn(func() *connection.Conn {
							t.whereVer.Get()
							t.layoutVer.Get()
							if p := t.panelOf(s); p != nil {
								return t.conn(*p)
							}
							return nil
						}, func(cn *connection.Conn) {
							ui.Row().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
								if cn != nil {
									widgets.ConnState(cn, host.ConnStatus(t.h, cn))
								}
								ui.Text(func() string {
									t.whereVer.Get()
									t.layoutVer.Get()
									if p := t.panelOf(s); p != nil {
										return t.where(*p)
									}
									return ""
								}).Style(style.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Shrink(1))
							})
						})
					})
				})
				ui.Show(func() bool { return s.src.Get() != nil }, func() {
					// How much and how fast, on every panel: there when
					// pointed at, as a detail.
					shown := ui.AnimateTo(func() float32 {
						if hovered.Get() || t.editing.Get() {
							return 1
						}
						return 0
					}, ui.Animation{Duration: 120 * time.Millisecond})
					ui.Text(func() string {
						src := s.src.Get()
						if src == nil {
							return ""
						}
						return widgets.Count(len(src.Rows), "row") + " · " + s.took.Round(time.Millisecond).String()
					}).Style(
						style.FontSize(widgets.TextMeta),
						style.FontFeatures("tnum"),
						style.TextColor(widgets.MutedColor()),
						ui.LiveOpacity(shown),
					).Tooltip(func() string {
						if s.src.Get() == nil {
							return ""
						}
						return "Read at " + s.at.Format(time.TimeOnly)
					})
				})
			})
			// Under the title, wrapping in a narrow panel.
			ui.Show(t.editing, func() {
				widgets.AppearBar(ui.Row().Key("panel-tools").Style(style.Gap(6), style.Wrap(true), style.Align(style.Center))).Children(func() {
					t.panelTools(i, s)
				})
			})
		})
		ui.Show(s.editSQL, func() {
			t.panelSQLEditor(s)
		})
		ui.DynamicOn(func() panelBodyKey {
			t.whereVer.Get()
			t.layoutVer.Get()
			p := t.panelOf(s)
			if p == nil {
				return panelBodyKey{}
			}
			cn := t.conn(*p)
			if cn != nil {
				t.h.TrackConn(cn)
			}
			if _, failed := t.connState(*p); failed != "" {
				return panelBodyKey{mode: 1, cn: cn, failed: failed}
			}
			if errText := s.err.Get(); errText != "" {
				return panelBodyKey{mode: 2, err: errText}
			}
			src := s.src.Get()
			if src == nil {
				return panelBodyKey{}
			}
			switch s.view.Get() {
			case ViewValue:
				return panelBodyKey{mode: 3}
			case ViewTable:
				return panelBodyKey{mode: 4, src: src}
			default:
				return panelBodyKey{mode: 5, src: src}
			}
		}, func(k panelBodyKey) {
			switch k.mode {
			case 1:
				widgets.ErrorBlock(t.h.ConnectionReport(k.cn), t.h.ShowReport)
			case 2:
				widgets.ErrorBlock(widgets.ErrorReport{Title: "Could not run the panel", Detail: k.err}, t.h.ShowReport)
			case 3:
				valueView(s)
			case 4:
				tableView(k.src)
			case 5:
				t.chartView(s, k.src)
			}
		})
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
