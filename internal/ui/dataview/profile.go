package dataview

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// gridProfilePanel holds the Profile panel's cached column profiles and
// server-side profiling state.
type gridProfilePanel struct {
	// The Profile panel's profiles of the rows read, for profileKey's rows;
	// of every row when profiled on the server, as profileOnServer does.
	profiles        []columnProfile
	profileKey      string
	profileServer   []columnProfile
	profileErr      string
	profiling       bool
	profileOnServer func(then func([]columnProfile, error))
	profileVer      *ui.Signal[uint64]
}

// profileBins is how many bars a histogram of numbers or times has.
const profileBins = 24

// columnProfile is what a column's values are like.
type columnProfile struct {
	name, typ string
	col       int   // in the source's columns, -1 when it has none of the name
	count     int64 // values, NULL included
	nulls     int64
	distinct  int64 // -1 when not known; approximate from the server
	min, max  string
	avg       string // of numbers, "" otherwise
	median    string
	// bins count the numbers or times in equal widths from min to max;
	// top are the most frequent other values.
	bins []int64
	top  []topValue
}

type topValue struct {
	text  string
	count int64
}

// profileRowsCol profiles the columns of the rows read.
func profileRowsCol(src *Source, format func(col int, v any) string) []columnProfile {
	formatNum := func(col int, n float64) string {
		if n == math.Trunc(n) && n >= -9007199254740992 && n <= 9007199254740992 {
			return format(col, int64(n))
		}
		return format(col, n)
	}
	out := make([]columnProfile, len(src.Cols))
	for c, col := range src.Cols {
		p := columnProfile{name: col.Name, typ: col.Type, count: int64(len(src.Rows))}
		counts := map[string]int64{}
		var nums []float64
		var times []time.Time
		other := false // a value neither a number nor a time
		for _, r := range src.Rows {
			v := r[c]
			if v == nil {
				p.nulls++
				continue
			}
			counts[db.Display(v)]++
			switch x := v.(type) {
			case time.Time:
				times = append(times, x)
				continue
			case string, []byte:
				other = true
				continue
			}
			if f, ok := db.Float(v); ok && !math.IsNaN(f) && !math.IsInf(f, 0) {
				nums = append(nums, f)
			} else {
				other = true
			}
		}
		p.distinct = int64(len(counts))
		switch {
		case !other && len(times) == 0 && len(nums) > 0:
			slices.Sort(nums)
			sum := 0.0
			for _, n := range nums {
				sum += n
			}
			avg := sum / float64(len(nums))
			if math.IsInf(sum, 0) || math.IsNaN(sum) {
				avg = 0
				denom := float64(len(nums))
				for _, n := range nums {
					avg += n / denom
				}
			}
			p.min, p.max = formatNum(c, nums[0]), formatNum(c, nums[len(nums)-1])
			p.avg = formatNum(c, avg)
			if m := len(nums) / 2; len(nums)%2 == 1 {
				p.median = formatNum(c, nums[m])
			} else {
				p.median = formatNum(c, nums[m-1]/2+nums[m]/2)
			}
			p.bins = histogram(nums)
		case !other && len(nums) == 0 && len(times) > 0:
			slices.SortFunc(times, func(a, b time.Time) int { return a.Compare(b) })
			p.min, p.max = format(c, times[0]), format(c, times[len(times)-1])
			p.median = format(c, times[len(times)/2])
			secs := lists.Map(times, func(t time.Time) float64 { return float64(t.Unix()) + float64(t.Nanosecond())/1e9 })
			p.bins = histogram(secs)
		default:
			p.top = topValues(counts, 5)
			if len(counts) > 0 {
				texts := make([]string, 0, len(counts))
				for t := range counts {
					texts = append(texts, t)
				}
				p.min, p.max = slices.Min(texts), slices.Max(texts)
			}
		}
		out[c] = p
	}
	return out
}

// histogram counts sorted finite values in profileBins widths from the
// smallest to the largest.
func histogram(sorted []float64) []int64 {
	bins := make([]int64, profileBins)
	var lo, hi float64
	haveBounds := false
	for _, v := range sorted {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			continue
		}
		if !haveBounds {
			lo, hi, haveBounds = v, v, true
		} else {
			if v < lo {
				lo = v
			}
			if v > hi {
				hi = v
			}
		}
	}
	if !haveBounds {
		return bins
	}
	lo2, hi2 := lo/2, hi/2
	span := hi2 - lo2
	for _, v := range sorted {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			continue
		}
		i := 0
		if span > 0 && !math.IsInf(span, 0) {
			f := (v/2 - lo2) / span * profileBins
			if !math.IsNaN(f) && !math.IsInf(f, 0) {
				i = max(0, min(profileBins-1, int(f)))
			}
		}
		bins[i]++
	}
	return bins
}

// topValues are the n most frequent values, the most first.
func topValues(counts map[string]int64, n int) []topValue {
	out := make([]topValue, 0, len(counts))
	for t, c := range counts {
		out = append(out, topValue{t, c})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].count > out[j].count || out[i].count == out[j].count && out[i].text < out[j].text
	})
	return out[:min(n, len(out))]
}

// serverProfiles reads the rows of db.ProfileSQL.
func serverProfiles(e db.Engine, cols []db.ColumnInfo, names []string, rows [][]any, format func(colName string, v any) string) ([]columnProfile, error) {
	ps, err := db.ReadProfiles(e, cols, names, rows, format)
	if err != nil {
		return nil, err
	}
	return lists.Map(ps, func(p db.ColumnProfile) columnProfile {
		return columnProfile{name: p.Name, typ: p.Type, count: p.Count, nulls: p.Nulls, distinct: p.Distinct,
			min: p.Min, max: p.Max, avg: p.Avg, median: p.Median}
	}), nil
}

// profileSource returns src as edited when pending changes exist, or src
// directly when there are none.
func (g *Grid) profileSource(src *Source) *Source {
	if g.edits == nil || g.edits.count() == 0 {
		return src
	}
	rows := make([][]any, 0, len(src.Rows)+len(g.edits.inserted))
	appendRow := func(r int) {
		row := make([]any, len(src.Cols))
		for c := range src.Cols {
			v := g.plainValue(src, r, c)
			if str, ok := v.(string); ok && g.numericColumn(src, c) {
				if n, err := strconv.ParseFloat(str, 64); err == nil {
					v = n
				}
			}
			row[c] = v
		}
		rows = append(rows, row)
	}
	for r := range src.Rows {
		if !g.edits.deleted[r] {
			appendRow(r)
		}
	}
	for i := range g.edits.inserted {
		appendRow(len(src.Rows) + i)
	}
	return &Source{Cols: src.Cols, Rows: rows}
}

// profilePanel shows every column's profile at once: of the rows read, or
// of every row, from the server; a click chooses the column in the grid.
func (g *Grid) profilePanel(a Host, src *Source) {
	ui.Column().Style(s.Grow(1)).Children(func() {
		ui.Dynamic(func() {
			rowsVer := g.rowsVer.Get()
			editVer := g.editVer.Get()
			g.schemaVer.Get()
			g.profileVer.Get()
			settingsVer := a.TrackSettings()
			vf := a.Settings().ViewFormat
			format := func(col int, v any) string { return cellText(g.formatCell(a, src, col, v), 40) }
			key := fmt.Sprint(g.gen, "/", len(src.Rows), "/", len(src.Cols), "/", rowsVer, "/", editVer, "/", settingsVer, "/", vf)
			if g.profileKey != key {
				g.profileKey, g.profileServer, g.profileErr = key, nil, ""
				g.profiles = withColumnIndexes(profileRowsCol(g.profileSource(src), format), src.Cols)
			}
			profiles := g.profiles
			widgets.Bar("Profile", func() {
				label := fmt.Sprintf("Profile of the %d rows read", len(src.Rows))
				if g.profileServer != nil {
					profiles = g.profileServer
					label = "Profile of every row, made on the server"
				}
				ui.Text(label).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.Grow(1), s.Shrink(1))
				if g.profileOnServer != nil {
					widgets.OnClick(ui.Button("Profile Every Row"), widgets.When(g.profiling, "The rows are being profiled"), func() {
						g.profiling = true
						g.profileVer.Set(g.profileVer.Peek() + 1)
						g.profileOnServer(func(ps []columnProfile, err error) {
							g.profiling = false
							g.profileServer, g.profileErr = withColumnIndexes(ps, src.Cols), ""
							if err != nil {
								g.profileErr = err.Error()
							}
							g.profileVer.Set(g.profileVer.Peek() + 1)
						})
					})
				}
			})
			if g.profileErr != "" {
				ui.Text(g.profileErr).Style(s.TextColor(s.Palette.Danger), s.Padding(widgets.Pad(widgets.SpaceSM))).Selectable()
			}
			ui.ScrollView().Style(s.Grow(1)).Children(func() {
				ui.Column().Style(s.Padding(widgets.Pad(widgets.SpaceSM)), s.Gap(widgets.Space(widgets.SpaceXS))).Children(func() {
					for i, p := range profiles {
						g.profileRow(i, p)
					}
				})
			})
		})
	})
}

// withColumnIndexes records where each profile's column is among cols.
func withColumnIndexes(ps []columnProfile, cols []db.ColumnInfo) []columnProfile {
	for i := range ps {
		ps[i].col = slices.IndexFunc(cols, func(c db.ColumnInfo) bool { return c.Name == ps[i].name })
	}
	return ps
}

// profileRow shows a column's profile: its name and type, its histogram
// or most frequent values, and its figures.
func (g *Grid) profileRow(i int, p columnProfile) {
	row := widgets.RowButton("Column "+p.name, func() bool { return p.col == g.selCol() }).Key("profile-" + strconv.Itoa(i))
	row.Children(func() {
		ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceXS)), s.Grow(1)).Children(func() {
			ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
				ui.Text(p.name).Style(s.FontWeight(s.Bold), s.SingleLine(true), s.Shrink(1))
				ui.Text(p.typ).Style(widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()), s.SingleLine(true), s.Shrink(1))
				ui.Spacer()
				if p.count > 0 {
					ui.Textf("%.0f%% NULL", float64(p.nulls)/float64(p.count)*100).Style(widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()))
				}
			})
			masked := g.isMasked(p.col)
			if masked {
				// Its figures and frequent values would show what it hides.
				p.min, p.max, p.avg, p.median, p.top = "", "", "", "", nil
			}
			if len(p.bins) > 0 && !masked {
				drawHistogram(p.bins)
			}
			figures := []string{widgets.Count(p.count-p.nulls, "value")}
			if p.distinct >= 0 {
				figures = append(figures, fmt.Sprintf("%d distinct", p.distinct))
			}
			if p.min != "" || p.max != "" {
				figures = append(figures, p.min+" … "+p.max)
			}
			if p.avg != "" {
				figures = append(figures, "avg "+p.avg)
			}
			if p.median != "" {
				figures = append(figures, "median "+p.median)
			}
			ui.Text(strings.Join(figures, " · ")).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()))
			for _, t := range p.top {
				ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
					ui.Text(t.text).Style(widgets.FontSize(widgets.TextMeta), s.SingleLine(true), s.Grow(1), s.Shrink(1))
					ui.Text(strconv.FormatInt(t.count, 10)).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()))
				})
			}
		})
	})
	row.OnClick(func() {
		if p.col >= 0 {
			g.setCursorCol(p.col)
		}
	})
}

// drawHistogram draws bars of counts, as high as the most.
func drawHistogram(bins []int64) {
	most := slices.Max(bins)
	ui.Box().Style(s.Width(s.Fill), s.Height(28)).Role(ui.RoleImage).
		Label(fmt.Sprintf("Distribution of the values, in %d bins", len(bins))).
		Draw(func(p *ui.Painter, r ui.Rect) {
			col := p.Theme().Accent.Alpha(0.75)
			w := r.W / float32(len(bins))
			for i, n := range bins {
				if n == 0 || most == 0 {
					continue
				}
				h := max(1, r.H*float32(n)/float32(most))
				p.Fill(ui.Rect{X: r.X + float32(i)*w + 0.5, Y: r.Y + r.H - h, W: max(1, w-1), H: h}, col, 1)
			}
		})
}
