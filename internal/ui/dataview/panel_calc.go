package dataview

import (
	"fmt"
	"sort"

	"dgopher/internal/db"
	"dgopher/internal/settings"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// calcStats are DBeaver's Calc of a chosen column over the chosen rows.
type calcStats struct {
	col                    int
	count, distinct, nulls int
	numeric                bool
	sum, avg, min, max     float64
	median                 float64
	mode                   string
	modeCount              int
}

// calc works out the Calc of every column of the chosen block, again only
// when the choice or the rows changed.
func (g *Grid) calc(src *Source) []calcStats {
	if g.dragSelecting() {
		return g.stats.calc // as the status bar's sums: once the drag ends
	}
	cols := g.selectedCols(src)
	if key := g.statsKey(src, cols); key != g.stats.calcKey {
		rows := g.selectedRows(src)
		out := make([]calcStats, 0, len(cols))
		for _, col := range cols {
			out = append(out, g.calcColumn(src, rows, col))
		}
		g.stats.calcKey, g.stats.calc = key, out
	}
	return g.stats.calc
}

func (g *Grid) calcColumn(src *Source, rows []int, col int) calcStats {
	s := calcStats{col: col}
	seen := map[string]int{}
	var nums []float64
	s.numeric = true
	for _, r := range rows {
		v, _ := g.value(src, r, col)
		if v == nil || v == unset || v == db.Default {
			s.nulls++
			continue
		}
		s.count++
		text := db.Display(v)
		seen[text]++
		if seen[text] > s.modeCount {
			s.mode, s.modeCount = text, seen[text]
		}
		var f float64
		if _, err := fmt.Sscan(text, &f); err != nil || !db.IsNumeric(v) {
			s.numeric = false
			continue
		}
		nums = append(nums, f)
	}
	s.distinct = len(seen)
	if !s.numeric || len(nums) == 0 {
		s.numeric = false
		return s
	}
	sort.Float64s(nums)
	s.min, s.max = nums[0], nums[len(nums)-1]
	for _, n := range nums {
		s.sum += n
	}
	s.avg = s.sum / float64(len(nums))
	if m := len(nums) / 2; len(nums)%2 == 1 {
		s.median = nums[m]
	} else {
		s.median = (nums[m-1] + nums[m]) / 2
	}
	return s
}

func (g *Grid) calcPanel(src *Source) {
	ui.ScrollView().Style(style.Grow(1)).Children(func() {
		ui.Column().Style(style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)), style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
			ui.Dynamic(func() {
				g.selKey.Get()
				g.selection.Len()
				g.cells.Get()
				g.rowsVer.Get()
				g.editVer.Get()
				g.schemaVer.Get()
				stats := g.calc(src)
				line := func(k, v string) {
					ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Baseline)).Children(func() {
						ui.Text(k).Style(style.TextColor(widgets.MutedColor()), style.Width(110))
						ui.Text(v).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody)).Selectable()
					})
				}
				for _, st := range stats {
					ui.Text(src.Cols[st.col].Name + " over the chosen rows").Style(style.FontWeight(style.Bold))
					line("Count", fmt.Sprint(st.count))
					line("Distinct", fmt.Sprint(st.distinct))
					line("NULLs", fmt.Sprint(st.nulls))
					if st.numeric && !g.isMasked(st.col) {
						num := func(f float64) string { return settings.GroupDigits(fmt.Sprint(f)) }
						line("Sum", num(st.sum))
						line("Average", num(st.avg))
						line("Minimum", num(st.min))
						line("Maximum", num(st.max))
						line("Median", num(st.median))
					}
					if st.modeCount > 1 && !g.isMasked(st.col) {
						line("Most frequent", fmt.Sprintf("%s (%d)", cellText(st.mode, 40), st.modeCount))
					}
				}
				ui.Text("Choose cells with a click or a drag: ⇧ extends, ⌘ adds rows.").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
			})
		})
	})
}
