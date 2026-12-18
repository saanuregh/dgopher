package dashboard

import (
	"slices"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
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
					if cn != nil {
						t.h.TrackConn(cn)
					}
					where := t.where(p0)
					ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceXS)), style.Align(style.Center)).Children(func() {
						if cn != nil {
							widgets.ConnState(cn, host.ConnStatus(t.h, cn))
							widgets.EnvBadgeForSafety(host.ConnConfig(t.h, cn))
						}
						ui.Text(where).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true))
					})
				})
				ui.Show(func() bool { return !t.lastRun.Get().IsZero() }, func() {
					ui.Text(func() string {
						return "Read at " + t.lastRun.Get().Format(time.TimeOnly)
					}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
				})
			})
			ui.Spacer()
			labels := lists.Map(Refreshes, refreshLabel)
			ui.Select(t.refresh, labels).Label("Refresh").OnChange(func() {
				t.d.Refresh = Refreshes[max(slices.Index(labels, t.refresh.Peek()), 0)]
				t.refreshSec.Set(t.d.Refresh)
				t.save()
			})
			widgets.ToolButton(widgets.IconRefresh, "Refresh", keymap.HintFn("Run every panel again", keymap.Refresh)).OnClick(func() {
				t.refreshAll(true)
			})
			widgets.ToolButton(widgets.IconPlus, "Add Panel", "A panel of a query you write here").OnClick(func() {
				t.addPanel()
			})
			widgets.MorphToolButton("edit", func() widgets.MorphToolState {
				if t.editing.Get() {
					return widgets.MorphToolState{
						Icon:  widgets.IconCheck,
						Label: "Done",
						Tip:   "Finish editing the panels",
					}
				}
				return widgets.MorphToolState{
					Icon:  widgets.IconPencil,
					Label: "Edit",
					Tip:   "Arrange, resize and change the panels",
				}
			}, func() {
				if t.editing.Peek() {
					t.saveIfDirty()
					t.editing.Set(false)
				} else {
					t.editing.Set(true)
				}
			})
		})
		ui.DynamicOn(t.fieldsVer.Get, func(uint64) {
			if len(t.fields) > 0 {
				t.paramsBar()
			}
		})
		ui.Show(func() bool { return t.err.Get() != "" }, func() {
			ui.Row().Style(style.Padding(widgets.PadBarY, widgets.PadBarX), style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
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
			widgets.EmptyState(
				widgets.IconLayers,
				"No panels yet",
				"Add Panel writes one's query here, or, in an editor, Add to Dashboard puts the statement at its caret here.",
				nil,
			)
		}, func() {
			// The canvas as the chrome, so the panels on it come forward.
			// Keyed ui.For over a CSS Grid reorders and resizes panels in
			// place without remounting open inline SQL editors or scroll state.
			ui.ScrollView().Style(style.Grow(1), style.Background(widgets.SidebarColor())).Children(func() {
				ui.Box().Style(
					style.Columns(style.Repeat(Columns, style.Fr(1))),
					style.Padding(widgets.Pad(widgets.SpaceMD)),
					style.Gap(widgets.Space(widgets.SpaceMD)),
				).Children(func() {
					ui.For(func() []*panelState {
						t.layoutVer.Get()
						return slices.Clone(t.panels)
					}, func(s *panelState) string {
						return s.key
					}, t.panelView)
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
	ui.Row().Style(style.Padding(widgets.PadBarY, widgets.PadBarX), style.Gap(widgets.Space(widgets.SpaceMD)), style.Wrap(true), style.Align(style.Center), style.NoShrink(true), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 1, 0)).Children(func() {
		for i := range t.fields {
			f := &t.fields[i]
			ui.Row().Key("param-"+f.key).Style(style.Gap(widgets.Space(widgets.SpaceXS)), style.Align(style.Center)).Children(func() {
				ui.Text(f.key).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
				in := ui.TextInput(f.value).OnSubmit(t.applyParams).Style(style.Width(140)).Label("Parameter " + f.key)
				keymap.InterceptPending(in)
				ui.Select(f.kind, params.Kinds).Style(style.Width(90)).Label("Kind of " + f.key)
			})
		}
		ui.Button("Apply").OnClick(t.applyParams)
	})
}

// panelFailed reports whether s is currently showing a query or connection
// error, so a short ViewValue card expands to show its full error and actions.
func (t *Tab) panelFailed(s *panelState) bool {
	t.whereVer.Get()
	t.layoutVer.Get()
	if s.err.Get() != "" {
		return true
	}
	p := t.panelOf(s)
	if p == nil {
		return false
	}
	if cn := t.conn(*p); cn != nil {
		t.h.TrackConn(cn)
	}
	_, failed := t.connState(*p)
	return failed != ""
}

// panelHeight is how high a panel draws its view: a single value less
// high than a chart or rows, unless edited or showing an error.
func (t *Tab) panelHeight(s *panelState) float32 {
	height := float32(panelHeight)
	if s.view.Get() == ViewValue && !t.editing.Get() && !t.panelFailed(s) {
		height = valuePanelHeight
	}
	if s.editSQL.Get() {
		height += 160
	}
	return height
}

// panelRowHeight is the height of the grid row containing target: as high as
// its highest panel, every panel of that row matching it.
func (t *Tab) panelRowHeight(target *panelState) float32 {
	t.layoutVer.Get()
	for start := 0; start < len(t.d.Panels); {
		end, used := start, 0
		for end < len(t.d.Panels) && used+t.d.Panels[end].Width <= Columns {
			used += t.d.Panels[end].Width
			end++
		}
		end = max(end, start+1)
		if slices.Contains(t.panels[start:end], target) {
			height := float32(0)
			for _, s := range t.panels[start:end] {
				height = max(height, t.panelHeight(s))
			}
			return height
		}
		start = end
	}
	return t.panelHeight(target)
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
func (t *Tab) panelView(s *panelState) {
	panel := ui.Column().Key(s.key).Style(
		style.ColumnSpan(func() int {
			t.layoutVer.Get()
			if p := t.panelOf(s); p != nil {
				return max(1, min(p.Width, Columns))
			}
			return 1
		}),
		style.Height(func() float32 { return t.panelRowHeight(s) }),
		style.MinWidth(0),
		style.Radius(widgets.RadiusLarge),
		style.Background(style.Palette.Background),
		style.BorderWidth(1),
		style.BorderColor(style.Palette.Border),
		style.Overflow(style.Clip),
		widgets.ShadowCard,
	)
	panel.Children(func() {
		head := ui.Column().Style(
			style.Gap(widgets.Space(widgets.SpaceSM)),
			style.Dynamic(func() style.Attr {
				if t.editing.Get() || s.editSQL.Get() {
					return style.Of(
						style.Padding(widgets.PadBarY, widgets.PadBarX),
						style.BorderWidth(0, 0, 1, 0),
						style.BorderColor(style.Palette.Border),
					)
				}
				return style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD, widgets.SpaceXS))
			}),
		)
		head.Children(func() {
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
				ui.Column().Style(style.Grow(1), style.Shrink(1)).Children(func() {
					ui.Show(t.editing, func() {
						in := ui.TextInputBase(s.title).OnChange(func() {
							if p := t.panelOf(s); p != nil {
								p.Title, t.dirty = strings.TrimSpace(s.title.Peek()), true
							}
						}).Style(
							widgets.InlineEditStyle,
							style.FontWeight(600),
							widgets.FontSize(widgets.TextBody),
						).Label("Panel title")
						keymap.InterceptPending(in)
					}, func() {
						ui.Text(func() string {
							_ = s.title.Get()
							if p := t.panelOf(s); p != nil {
								return p.Title
							}
							return ""
						}).Style(
							widgets.InlineDisplayStyle,
							style.FontWeight(600),
							widgets.FontSize(widgets.TextBody),
							style.SingleLine(true),
						)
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
							ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceXS)), style.Align(style.Center)).Children(func() {
								if cn != nil {
									widgets.ConnState(cn, host.ConnStatus(t.h, cn))
									cfg := host.ConnConfig(t.h, cn)
									widgets.EnvBadgeForSafety(func() *db.Config {
										t.layoutVer.Get()
										t.whereVer.Get()
										if t.oneWhere() {
											return nil
										}
										return cfg()
									})
								}
								ui.Text(func() string {
									t.whereVer.Get()
									t.layoutVer.Get()
									if cn != nil {
										t.h.TrackConn(cn)
									}
									if p := t.panelOf(s); p != nil {
										return t.where(*p)
									}
									return ""
								}).Style(widgets.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Shrink(1))
							})
						})
					})
				})
				ui.Show(func() bool { return s.src.Get() != nil }, func() {
					ui.Text(func() string {
						src := s.src.Get()
						if src == nil {
							return ""
						}
						return widgets.Count(len(src.Rows), "row") + " · " + s.took.Round(time.Millisecond).String()
					}).Style(
						widgets.FontSize(widgets.TextMeta),
						style.FontFeatures("tnum"),
						style.TextColor(widgets.MutedColor()),
						style.SingleLine(true),
						style.NoShrink(true),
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
				widgets.AppearBar(ui.Row().Key("panel-tools").Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Wrap(true), style.Align(style.Center))).Children(func() {
					t.panelTools(s)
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
			case 0:
				active := func() bool {
					if s.running.Get() {
						return true
					}
					t.whereVer.Get()
					t.layoutVer.Get()
					p := t.panelOf(s)
					if p == nil {
						return false
					}
					if cn := t.conn(*p); cn != nil {
						t.h.TrackConn(cn)
					}
					connecting, _ := t.connState(*p)
					return connecting
				}
				ui.Column().Style(widgets.FlexFill, style.Align(style.Center), style.Justify(style.Center)).Children(func() {
					widgets.DelayedSpinner(active, "Running panel", 16)
				})
			case 1:
				widgets.ScrollPane(func() {
					widgets.ErrorBlock(t.h.ConnectionReport(k.cn), t.h.ShowReport)
				})
			case 2:
				widgets.ScrollPane(func() {
					widgets.ErrorBlock(widgets.ErrorReport{Title: "Could not run the panel", Detail: k.err}, t.h.ShowReport)
				})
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
