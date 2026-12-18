package query

import (
	"fmt"
	"slices"

	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// previousPlanName names the plan of the explain a run last replaced.
const previousPlanName = "Previous explain"

// planSide is a plan to compare, with the advice about it, by the name
// its choice shows.
type planSide struct {
	name   string
	plan   *db.Plan
	advice []db.Advice
}

// keepPreviousPlan remembers the plan of the last of the results a run
// drops, those not pinned, to compare the next with; a notebook, whose
// cells each have their results, keeps none.
func (q *Tab) keepPreviousPlan(results []*result) {
	if q.nb != nil {
		return
	}
	for _, r := range results {
		if r.plan != nil && !r.pinned {
			q.previousPlan = &planSide{name: previousPlanName, plan: r.plan, advice: r.advice}
		}
	}
}

// compareOptions are the plans a result's can be compared with: the
// previous explain's, then those of the tab's other results; none in a
// notebook.
func (q *Tab) compareOptions(r *result) []planSide {
	if q.nb != nil {
		return nil
	}
	var out []planSide
	if p := q.previousPlan; p != nil && p.plan != r.plan {
		out = append(out, *p)
	}
	names := resultNames(q.results)
	for i, o := range q.results {
		if o != r && o.plan != nil {
			out = append(out, planSide{name: names[i], plan: o.plan, advice: o.advice})
		}
	}
	return out
}

// comparedWith is the plan a result's is compared with: the one chosen
// while it is there, else the first; false when there is none.
func (q *Tab) comparedWith(r *result) (planSide, []planSide, bool) {
	options := q.compareOptions(r)
	if len(options) == 0 {
		return planSide{}, nil, false
	}
	cw := r.compareWithSig()
	cur := cw.Peek()
	for _, o := range options {
		if o.plan == cur {
			return o, options, true
		}
	}
	return options[0], options, true
}

// compareBar chooses the plan to compare with, and tells how the query
// changed from it.
func (q *Tab) compareBar(r *result) {
	c := ui.Current()
	cw := r.compareWithSig()
	type compareState struct {
		ok      bool
		before  planSide
		options []planSide
		names   []string
	}
	state := ui.NewMemoFunc(func() compareState {
		q.trackResults()
		q.trackNB()
		_ = cw.Get()
		before, options, ok := q.comparedWith(r)
		if !ok {
			return compareState{}
		}
		return compareState{
			ok:      true,
			before:  before,
			options: options,
			names:   lists.Map(options, func(o planSide) string { return o.name }),
		}
	}, func(a, b compareState) bool {
		if a.ok != b.ok || a.before.plan != b.before.plan || a.before.name != b.before.name || len(a.options) != len(b.options) {
			return false
		}
		for i := range a.options {
			if a.options[i].plan != b.options[i].plan || a.options[i].name != b.options[i].name {
				return false
			}
		}
		return true
	})
	initial := ""
	if st := state.Peek(); st.ok {
		initial = st.before.name
	}
	chosen := ui.NewSignal(initial)
	ui.Watch(func() string {
		if st := state.Get(); st.ok {
			return st.before.name
		}
		return ""
	}, func(name, _ string) {
		if chosen.Peek() != name {
			chosen.Set(name)
		}
	})
	type changeState struct {
		text   string
		better int
	}
	change := ui.NewMemo(func() changeState {
		st := state.Get()
		if !st.ok {
			return changeState{}
		}
		text, better := planChange(st.before.plan, r.plan)
		return changeState{text: text, better: better}
	})
	ui.Show(func() bool { return state.Get().ok }, func() {
		ui.Text("with").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.Margin(0, 0, 0, 8))
		ui.Select(chosen, func() []string { return state.Get().names }).Label("Plan to compare with").Style(style.Width(200)).OnChange(func() {
			st := state.Peek()
			if i := slices.Index(st.names, chosen.Peek()); i >= 0 {
				cw.Set(st.options[i].plan)
			}
		})
		colFn := func() style.Color {
			switch b := change.Get().better; {
			case b > 0:
				return style.Palette.Success
			case b < 0:
				return style.Palette.Danger
			default:
				return widgets.PaletteFor(c).Muted
			}
		}
		ui.Text(func() string { return change.Get().text }).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(colFn), style.SingleLine(true), style.Shrink(1), style.Margin(0, 0, 0, 8)).
			Tooltip("The time when both ran, else the planner's estimated cost, else the steps")
	})
}

// planChange tells how a query changed from one plan to another: in time
// when both ran, else in estimated cost, else in steps; better is 1 when
// it fell, -1 when it rose, 0 otherwise.
func planChange(before, after *db.Plan) (text string, better int) {
	steps := func(p *db.Plan) float64 {
		n := 0
		p.Root.Walk(func(*db.PlanNode, int) { n++ })
		return float64(n)
	}
	var from, to float64
	var format func(float64) string
	switch {
	case before.Analyzed && after.Analyzed && before.Root.Time >= 0 && after.Root.Time >= 0:
		from, to, format = before.Root.Time, after.Root.Time, formatMs
		text = "ran in "
	case before.Root.Cost >= 0 && after.Root.Cost >= 0:
		from, to, format = before.Root.Cost, after.Root.Cost, formatNumber
		text = "estimated cost "
	default:
		return fmt.Sprintf("%s → %s steps", formatNumber(steps(before)), formatNumber(steps(after))), 0
	}
	text += format(from) + " → " + format(to)
	if from > 0 && from != to {
		text += fmt.Sprintf(" (%+.1f%%)", (to-from)/from*100)
	}
	switch {
	case to < from:
		better = 1
	case to > from:
		better = -1
	}
	return text, better
}

// compareView shows the plan chosen to compare with beside the result's,
// each with its advice and steps.
func (q *Tab) compareView(r *result) {
	cw := r.compareWithSig()
	ui.Watch(func() *db.Plan {
		q.trackResults()
		q.trackNB()
		before, _, ok := q.comparedWith(r)
		if !ok {
			return nil
		}
		return before.plan
	}, func(want, _ *db.Plan) {
		if want != nil && cw.Peek() != want {
			cw.Set(want)
		}
	})
	ui.Column().Style(style.Grow(1)).Children(func() {
		ui.Dynamic(func() {
			q.trackResults()
			q.trackNB()
			_ = cw.Get()
			before, _, ok := q.comparedWith(r)
			if !ok {
				why := "Change the query or its tables, as with an index, and explain again: the plan before shows beside the new one. A pinned plan result can be compared too."
				if q.nb != nil {
					why = "A notebook keeps no plan before: compare plans in a script's results."
				}
				ui.Column().Style(style.Grow(1), style.Padding(widgets.Pad(widgets.SpaceXXL)), style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
					ui.Text("No plan to compare with yet").Style(style.FontWeight(style.Bold))
					ui.Text(why).
						Style(widgets.FontSize(widgets.TextBody), style.TextColor(widgets.MutedColor()), style.TextAlign(style.Center), style.MaxWidth(460))
				})
				return
			}

			side := func(s planSide, sel *ui.Signal[*db.PlanNode], border bool) {
				col := ui.ScrollView().Key("compare-"+s.name).Style(style.Grow(1), style.Basis(0))
				if border {
					col.Style(style.BorderWidth(0, 0, 0, 1), style.BorderColor(style.Palette.Border))
				}
				col.Children(func() {
					ui.Column().Style(style.Padding(widgets.Pad(widgets.SpaceSM, 0))).Children(func() {
						ui.Row().Style(style.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceMD, widgets.SpaceSM)), style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Baseline)).Children(func() {
							ui.Text(s.name).Style(widgets.FontSize(widgets.TextBody), style.FontWeight(style.Bold), style.SingleLine(true), style.Shrink(1))
							ui.Text(planSummary(s.plan)).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Shrink(1))
						})
						q.adviceView(s.advice, sel)
						treeView(s.plan, sel)
					})
				})
			}
			ui.Row().Style(style.Grow(1), style.Align(style.Stretch)).Children(func() {
				side(before, r.compareSelSig(), false)
				side(planSide{name: "This explain", plan: r.plan, advice: r.advice}, r.selSig(), true)
			})
		})
	})
}
