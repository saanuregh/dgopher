package query

import (
	"fmt"
	"slices"

	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/ui/widgets"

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
	for _, o := range options {
		if o.plan == r.compareWith {
			return o, options, true
		}
	}
	r.compareWith = options[0].plan
	return options[0], options, true
}

// compareBar chooses the plan to compare with, and tells how the query
// changed from it.
func (q *Tab) compareBar(c *ui.Context, r *result) {
	before, options, ok := q.comparedWith(r)
	if !ok {
		return
	}
	pal := widgets.PaletteOf(c)
	names := lists.Map(options, func(o planSide) string { return o.name })
	ui.Text(c, "with").FontSize(widgets.TextSmall).TextColor(pal.Muted).Margin(0, 0, 0, 8)
	chosen := before.name
	if ui.Select(c, &chosen, names).Label("Plan to compare with").FontSize(widgets.TextBody).Width(200).Changed() {
		if i := slices.Index(names, chosen); i >= 0 {
			r.compareWith = options[i].plan
		}
	}
	text, better := planChange(before.plan, r.plan)
	col := pal.Muted
	switch {
	case better > 0:
		col = c.Theme().Success
	case better < 0:
		col = c.Theme().Danger
	}
	ui.Text(c, text).FontSize(widgets.TextSmall).TextColor(col).SingleLine().Shrink(1).Margin(0, 0, 0, 8).
		Tooltip("The time when both ran, else the planner's estimated cost, else the steps")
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
func (q *Tab) compareView(c *ui.Context, r *result) {
	pal := widgets.PaletteOf(c)
	before, _, ok := q.comparedWith(r)
	if !ok {
		why := "Change the query or its tables, as with an index, and explain again: the plan before shows beside the new one. A pinned plan result can be compared too."
		if q.nb != nil {
			why = "A notebook keeps no plan before: compare plans in a script's results."
		}
		ui.Column(c).Grow(1).Padding(24).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "No plan to compare with yet").Bold()
			ui.Text(c, why).
				FontSize(widgets.TextBody).TextColor(pal.Muted).TextAlign(ui.Center).MaxWidth(460)
		})
		return
	}
	th := c.Theme()
	side := func(s planSide, sel **db.PlanNode, border bool) {
		col := ui.Scroll(c.Key("compare-" + s.name)).Grow(1).Basis(0)
		if border {
			col.BorderWidth(0, 0, 0, 1).BorderColor(th.Border)
		}
		col.Children(func() {
			ui.Column(c).Padding(6, 0).Children(func() {
				ui.Row(c).Padding(4, 12, 6, 12).Gap(8).AlignItems(ui.Baseline).Children(func() {
					ui.Text(c, s.name).FontSize(widgets.TextBody).Bold().SingleLine().Shrink(1)
					ui.Text(c, planSummary(s.plan)).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine().Shrink(1)
				})
				q.adviceView(c, s.advice, sel)
				treeView(c, s.plan, sel)
			})
		})
	}
	ui.Row(c).Grow(1).AlignItems(ui.Stretch).Children(func() {
		side(before, &r.compareSel, false)
		side(planSide{name: "This explain", plan: r.plan, advice: r.advice}, &r.planSel, true)
	})
}
