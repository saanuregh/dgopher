package dataview

import (
	"fmt"
	"sort"

	"dgopher/internal/db"
	"dgopher/internal/settings"
	"dgopher/internal/ui/widgets"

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
	if g.List.DragSelecting() {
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

func (g *Grid) calcPanel(c *ui.Context, src *Source) {
	pal := widgets.PaletteOf(c)
	stats := g.calc(src)
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(10, 12).Gap(6).Children(func() {
			line := func(k, v string) {
				ui.Row(c).Gap(8).AlignItems(ui.Baseline).Children(func() {
					ui.Text(c, k).TextColor(pal.Muted).Width(110)
					ui.Text(c, v).Font(widgets.MonoFont).FontSize(widgets.TextBody).Selectable()
				})
			}
			for _, s := range stats {
				ui.Text(c, src.Cols[s.col].Name+" over the chosen rows").Bold()
				line("Count", fmt.Sprint(s.count))
				line("Distinct", fmt.Sprint(s.distinct))
				line("NULLs", fmt.Sprint(s.nulls))
				if s.numeric && !g.isMasked(s.col) {
					num := func(f float64) string { return settings.GroupDigits(fmt.Sprint(f)) }
					line("Sum", num(s.sum))
					line("Average", num(s.avg))
					line("Minimum", num(s.min))
					line("Maximum", num(s.max))
					line("Median", num(s.median))
				}
				if s.modeCount > 1 && !g.isMasked(s.col) {
					line("Most frequent", fmt.Sprintf("%s (%d)", cellText(s.mode, 40), s.modeCount))
				}
			}
			ui.Text(c, "Choose cells with a click or a drag: ⇧ extends, ⌘ adds rows.").FontSize(widgets.TextSmall).TextColor(pal.Muted)
		})
	})
}
