package query

import (
	"fmt"
	"slices"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// How an explain's result shows.
const (
	planTree = iota
	planFlame
	planCompare
	planRows
)

// planMetric is how much of the query a step takes: what it took to run,
// else its estimated cost, else one for each step it holds.
func planMetric(p *db.Plan) func(*db.PlanNode) float64 {
	switch {
	case p.Analyzed && p.Root.Time > 0:
		return func(n *db.PlanNode) float64 { return max(n.Time, 0) }
	case p.Root.Cost > 0:
		return func(n *db.PlanNode) float64 { return max(n.Cost, 0) }
	}
	var leaves func(n *db.PlanNode) float64
	leaves = func(n *db.PlanNode) float64 {
		if len(n.Children) == 0 {
			return 1
		}
		sum := 0.0
		for _, c := range n.Children {
			sum += leaves(c)
		}
		return sum
	}
	return leaves
}

// planSummary says what the plan took, or is thought to take.
func planSummary(p *db.Plan) string {
	steps := 0
	p.Root.Walk(func(*db.PlanNode, int) { steps++ })
	switch {
	case p.Analyzed && p.Root.Time >= 0:
		return widgets.Count(steps, "step") + " · ran in " + formatMs(p.Root.Time)
	case p.Root.Cost >= 0:
		return widgets.Count(steps, "step") + " · estimated cost " + formatNumber(p.Root.Cost)
	}
	return widgets.Count(steps, "step")
}

func formatMs(ms float64) string {
	if ms < 1 {
		return fmt.Sprintf("%.3f ms", ms)
	}
	return fmt.Sprintf("%.1f ms", ms)
}

func formatNumber(f float64) string {
	if f == float64(int64(f)) {
		return fmt.Sprint(int64(f))
	}
	return fmt.Sprintf("%.2f", f)
}

// planView shows an explain's plan: its steps as a tree with what they
// take and the advice about them, as a flame graph, beside another plan,
// or the rows as the server gave them.
func (q *Tab) planView(r *result) {
	mode := r.modeSig()
	sel := r.selSig()
	ui.Column().Style(s.Grow(1)).Children(func() {
		widgets.Bar("Plan", func() {
			ui.Segmented(mode, "Plan", "Flame Graph", "Compare", "Rows").Label("Plan view").Style(s.FontSize(widgets.TextBody))
			ui.Show(func() bool { return mode.Get() == planCompare }, func() {
				q.compareBar(r)
			}, func() {
				ui.Text(planSummary(r.plan)).Style(s.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.SingleLine(true), s.Shrink(1), s.Margin(0, 0, 0, 8))
			})
		})
		ui.DynamicOn(mode.Get, func(m int) {
			switch m {
			case planRows:
				r.view.View()
			case planFlame:
				flameView(r)
			case planCompare:
				q.compareView(r)
			default:
				ui.Row().Style(s.Grow(1), s.Align(s.Stretch)).Children(func() {
					ui.ScrollView().Style(s.Grow(1)).Children(func() {
						ui.Column().Style(s.Padding(6, 0)).Children(func() {
							q.adviceView(r.advice, sel)
							treeView(r.plan, sel)
						})
					})
					stepView(r)
				})
			}
		})
	})
}

// adviceView lists the advice about a plan; a click on one chooses its
// step. Advice holding a statement, as the CREATE INDEX it names, shows
// it, to put in the editor or copy: never to run from here.
func (q *Tab) adviceView(advice []db.Advice, sel *ui.Signal[*db.PlanNode]) {
	if len(advice) == 0 {
		return
	}

	ui.Column().Style(s.Padding(4, 12, 8, 12), s.Gap(4)).Children(func() {
		for i, a := range advice {
			a := a
			key := fmt.Sprintf("advice-%p-%d", a.Node, i)
			ui.Column().Key(key).Style(s.Radius(widgets.RadiusMedium), s.Background(widgets.TintNotice(s.Palette.Warning))).Children(func() {
				row := ui.ButtonBase().Key(key+"-text").Style(s.Padding(6, 10), s.Radius(widgets.RadiusMedium)).Label(a.Text)
				row.Children(func() {
					ui.Row().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
						ui.Icon(widgets.IconAlert).Style(s.TextColor(s.Palette.Warning), s.FontSize(widgets.IconMedium))
						ui.Text(a.Text).Style(s.FontSize(widgets.TextBody), s.Grow(1), s.Shrink(1))
					})
				})
				row.OnClick(func() {
					sel.Set(a.Node)
				})
				if a.SQL == "" {
					return
				}
				ui.Row().Style(s.Margin(0, 10, 6, 30), s.Padding(4, 8), s.Gap(8), s.Align(s.Center), s.Radius(widgets.RadiusSmall), s.Background(widgets.EditorBgColor())).Children(func() {
					ui.Text(a.SQL).Style(s.Font(widgets.MonoFont), s.FontSize(widgets.TextSmall), s.Grow(1), s.Shrink(1)).Selectable()
					ui.Button("Insert into Editor").Key(key + "-insert").Style(s.FontSize(widgets.TextSmall)).
						Tooltip("Put the statement after the one at the caret, to look over and run; undo takes it back").OnClick(func() {
						q.insertAfterStatement(a.SQL)
					})
					ui.Button("Copy").Key(key + "-copy").Style(s.FontSize(widgets.TextSmall)).Tooltip("Copy the statement").OnClick(func() {
						q.a.WriteClipboard(a.SQL)
					})
				})
			})
		}
	})
}

// insertAfterStatement puts a statement of its own after the one at the
// caret, or the selection, a blank line between, and a ';' ending the one
// before where it has none; undo takes it back.
func (q *Tab) insertAfterStatement(sql string) {
	text := q.Editor.Text()
	_, at := q.Editor.Selection()
	if _, end, ok := q.currentStatement(); ok {
		at = end
	}
	if rest := strings.TrimLeft(text[at:], " \t"); strings.HasPrefix(rest, ";") {
		at = len(text) - len(rest) + 1
	}
	before := strings.TrimRight(text[:at], " \t\n")
	switch {
	case before == "":
		sql += "\n"
	case strings.HasSuffix(before, ";"):
		sql = "\n\n" + sql
	default:
		sql = ";\n\n" + sql
	}
	q.Editor.Select(at, at)
	q.InsertSQL(sql)
}

// treeView lists a plan's steps, each under the one taking its rows, with
// its rows and its share of the query; a click chooses one.
func treeView(plan *db.Plan, sel *ui.Signal[*db.PlanNode]) {
	c := ui.Current()
	metric := planMetric(plan)
	total := max(metric(plan.Root), 1e-9)
	ui.Row().Style(s.Padding(4, 12), s.Gap(10)).Children(func() {
		ui.Text("Step").Style(s.FontSize(widgets.TextMeta), s.FontWeight(s.Bold), s.TextColor(widgets.MutedColor()), s.Grow(1))
		ui.Text("Rows").Style(s.FontSize(widgets.TextMeta), s.FontWeight(s.Bold), s.TextColor(widgets.MutedColor()), s.Width(140), s.TextAlign(s.End))
		ui.Text("Share").Style(s.FontSize(widgets.TextMeta), s.FontWeight(s.Bold), s.TextColor(widgets.MutedColor()), s.Width(160))
	})
	plan.Root.Walk(func(n *db.PlanNode, depth int) {
		row := ui.ButtonBase().Key(fmt.Sprintf("step-%p", n)).Style(
			s.Padding(4, 12),
			s.Dynamic(func() s.Attr {
				if n == sel.Get() {
					return s.Background(widgets.TintNotice(s.Palette.Accent))
				}
				return s.Hover(s.Background(widgets.PaletteFor(c).Hover))
			}),
		).Label(n.Op)
		row.Children(func() {
			ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Grow(1), s.Shrink(1), s.MinWidth(0), s.PaddingStart(float32(depth)*16), s.Align(s.Baseline)).Children(func() {
					ui.Text(n.Op).Style(s.Font(widgets.MonoFont), s.FontSize(widgets.TextBody), s.FontWeight(s.Bold), s.SingleLine(true), s.NoShrink(true))
					if n.Target != "" && !opNames(n) {
						ui.Text(n.Target).Style(s.FontSize(widgets.TextBody), s.SingleLine(true), s.Shrink(1))
					}
					if n.Detail != "" {
						ui.Text(n.Detail).Style(s.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()), s.SingleLine(true), s.Shrink(1))
					}
				})
				ui.Text(rowsLabel(n)).Style(s.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.Width(140), s.TextAlign(s.End), s.SingleLine(true))
				share := metric(n) / total
				ui.Row().Style(s.Width(160), s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Box().Style(s.Width(100), s.Height(6), s.Radius(3), s.Background(widgets.HoverColor())).Children(func() {
						ui.Box().Style(s.Width(100*float32(min(share, 1))), s.Height(6), s.Radius(3), s.Background(shareColor(c, share)))
					})
					ui.Textf("%.0f%%", share*100).Style(s.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()))
				})
			})
		})
		row.OnClick(func() {
			sel.Set(n)
		})
	})
}

// stepTitle is a step's operation and what it reads, once.
func stepTitle(n *db.PlanNode) string {
	if n.Target == "" || opNames(n) {
		return n.Op
	}
	return n.Op + " " + n.Target
}

// opNames reports whether a step's operation names what it reads, as
// SQLite's "SCAN orders" does.
func opNames(n *db.PlanNode) bool {
	return slices.Contains(strings.Fields(n.Op), n.Target)
}

// rowsLabel is a step's rows: estimated, and found when it ran.
func rowsLabel(n *db.PlanNode) string {
	switch {
	case n.ActualRows >= 0 && n.Rows >= 0:
		return formatNumber(n.Rows) + " → " + formatNumber(n.ActualRows)
	case n.ActualRows >= 0:
		return formatNumber(n.ActualRows)
	case n.Rows >= 0:
		return "~" + formatNumber(n.Rows)
	}
	return ""
}

// shareColor is the color of a step taking that share of the query.
func shareColor(c *ui.Context, share float64) func() s.Color {
	return func() s.Color {
		th := c.Theme()
		switch {
		case share >= 0.5:
			return th.Danger
		case share >= 0.2:
			return th.Warning
		}
		return th.Accent
	}
}

// stepView shows everything the engine tells of the step chosen.
func stepView(r *result) {
	sel := r.selSig()
	ui.ScrollView().Style(s.Width(340), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 0, 1)).Children(func() {
		ui.Column().Style(s.Padding(10, 12), s.Gap(6)).Children(func() {
			ui.DynamicOn(sel.Get, func(n *db.PlanNode) {
				if n == nil {
					ui.Text("Choose a step to see what the server tells of it.").Style(s.FontSize(widgets.TextBody), s.TextColor(widgets.MutedColor()))
					return
				}
				ui.Text(n.Op).Style(s.Font(widgets.MonoFont), s.FontWeight(s.Bold))
				for _, p := range n.Props {
					ui.Column().Style(s.Gap(1)).Children(func() {
						ui.Text(p[0]).Style(s.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()))
						ui.Text(p[1]).Style(s.Font(widgets.MonoFont), s.FontSize(widgets.TextSmall)).Selectable()
					})
				}
			})
		})
	})
}

// flameBarColors returns an opaque background fill, border, and WCAG AA
// contrasting text ink for a flame-graph bar in th.
func flameBarColors(th *ui.Theme, share float64, selected bool) (fill, border, ink s.Color) {
	tone := th.Accent
	switch {
	case share >= 0.5:
		tone = th.Danger
	case share >= 0.2:
		tone = th.Warning
	}
	tone = th.Resolve(tone)
	bg := th.Resolve(th.Background)
	if selected {
		fill = tone
		border = th.Resolve(th.Text)
	} else {
		fill = bg.Mix(tone, 0.22)
		border = bg.Mix(tone, 0.45)
	}
	ink = widgets.LabelInk(th.Resolve(th.Text), fill)
	return fill, border, ink
}

// flameView draws the plan as an icicle: each step as wide as its share
// of the query, under the step taking its rows.
func flameView(r *result) {
	c := ui.Current()
	sel := r.selSig()
	metric := planMetric(r.plan)
	const rowH = 26
	depth := 0
	r.plan.Root.Walk(func(_ *db.PlanNode, d int) { depth = max(depth, d+1) })
	ui.Column().Style(s.Grow(1)).Children(func() {
		ui.Text("Each step's width shows its share of the plan; click a step to inspect it.").
			Style(s.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.Padding(6, 12))
		ui.ScrollView().Style(s.Grow(1)).Children(func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(float32(depth*rowH+8)), s.Padding(0, 12)).Children(func() {
				var lay func(n *db.PlanNode, d int, from, to float64)
				lay = func(n *db.PlanNode, d int, from, to float64) {
					if to-from < 0.15 {
						return // too narrow to show, or to click
					}
					total := max(metric(n), 1e-9)
					self := total
					for _, ch := range n.Children {
						self -= metric(ch)
					}
					share := max(self, 0) / max(metric(r.plan.Root), 1e-9)
					box := ui.ButtonBase().Key(fmt.Sprintf("flame-%p", n)).Style(
						s.Position(s.Absolute),
						s.Left(s.Percent(float32(from))),
						s.Right(s.Percent(float32(100-to))),
						s.Top(float32(d*rowH)),
						s.Height(rowH-2),
						s.Radius(widgets.RadiusSmall),
						s.Padding(0, 6),
						s.Overflow(s.ClipX),
						s.Dynamic(func() s.Attr {
							fill, border, ink := flameBarColors(c.Theme(), share, n == sel.Get())
							return s.Of(s.Background(fill), s.BorderWidth(1), s.BorderColor(border), s.TextColor(ink))
						}),
					).Label(n.Op).Tooltip(stepTitle(n))
					box.Children(func() {
						ui.Text(stepTitle(n)).Style(
							s.FontSize(widgets.TextMeta),
							s.SingleLine(true),
						)
					})
					box.OnClick(func() {
						sel.Set(n)
					})
					at := from
					for _, ch := range n.Children {
						w := (to - from) * metric(ch) / total
						lay(ch, d+1, at, at+w)
						at += w
					}
				}
				lay(r.plan.Root, 0, 0, 100)
			})
		})
		ui.DynamicOn(sel.Get, func(n *db.PlanNode) {
			if n == nil {
				return
			}
			ui.Row().Style(s.Padding(widgets.PadBarY, widgets.PadBarX), s.Gap(10), s.BorderColor(s.Palette.Border), s.BorderWidth(1, 0, 0, 0)).Children(func() {
				ui.Text(n.Op).Style(s.Font(widgets.MonoFont), s.FontWeight(s.Bold))
				if n.Target != "" {
					ui.Text(n.Target).Style(s.SingleLine(true), s.Shrink(1))
				}
				if rows := rowsLabel(n); rows != "" {
					ui.Text(rows+" rows").Style(s.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
				}
				if n.Time >= 0 {
					ui.Text(formatMs(n.Time)).Style(s.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
				}
			})
		})
	})
}
