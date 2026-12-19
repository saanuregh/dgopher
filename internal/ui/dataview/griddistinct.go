package dataview

import (
	"fmt"
	"slices"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// distinctValue is a value of a column and how many rows hold it.
type distinctValue struct {
	v       any
	count   int64
	checked *ui.Signal[bool]
}

// distinctForm lists a column's values to filter on by ticking them.
type distinctForm struct {
	open    *ui.Signal[bool]
	name    string
	isKey   bool
	values  []distinctValue
	loading bool
	err     string
	search  *ui.Signal[string]
	ver     *ui.Signal[uint64]
	apply   func(rowCond)
	col     int
	dismiss widgets.DismissGuard
}

func (f *distinctForm) bump() { f.ver.Set(f.ver.Peek() + 1) }

// maxDistinct is how many values the distinct-values filter lists.
const maxDistinct = 1000

func openDistinct(a Host, g *Grid, src *Source, col int, apply func(rowCond)) {
	if g.isMasked(col) {
		g.toastMasked(a, src, col, "view distinct values")
		return
	}
	f := &distinctForm{
		open:    ui.NewSignal(true),
		name:    src.Cols[col].Name,
		isKey:   g.isKeyCol(col),
		apply:   apply,
		col:     col,
		loading: true,
		search:  ui.NewSignal(""),
		ver:     ui.NewSignal[uint64](0),
	}
	a.Dialogs().distinct.set(f)
	done := func(vals []distinctValue, err error) {
		for i := range vals {
			if vals[i].checked == nil {
				vals[i].checked = ui.NewSignal(false)
			}
		}
		f.loading, f.values = false, vals
		f.dismiss.Used() // the values read are the dialog's; none can be ticked before
		if err != nil {
			f.err = err.Error()
		}
		f.bump()
	}
	if g.distinctOf != nil {
		g.distinctOf(col, done)
		return
	}
	var vals []distinctValue
	at := map[string]int{}
	for _, row := range src.Rows {
		key := fmt.Sprintf("%T:%v", row[col], db.Display(row[col]))
		if i, ok := at[key]; ok {
			vals[i].count++
			continue
		}
		if len(vals) == maxDistinct {
			continue
		}
		at[key] = len(vals)
		vals = append(vals, distinctValue{v: row[col], count: 1})
	}
	slices.SortStableFunc(vals, func(x, y distinctValue) int { return int(y.count - x.count) })
	done(vals, nil)
}

func distinctView(a Host, f *distinctForm) {
	c := ui.Current()
	shown := func(track bool) []int {
		if track {
			f.ver.Get()
		}
		raw := f.search.Peek()
		if track {
			raw = f.search.Get()
		}
		q := strings.ToLower(raw)
		var out []int
		for i, v := range f.values {
			if q == "" || strings.Contains(strings.ToLower(db.Display(v.v)), q) {
				out = append(out, i)
			}
		}
		return out
	}
	chosenValues := func(track bool) []any {
		if track {
			f.ver.Get()
		}
		var out []any
		for _, v := range f.values {
			on := v.checked.Peek()
			if track {
				on = v.checked.Get()
			}
			if on {
				out = append(out, v.v)
			}
		}
		return out
	}
	widgets.Modal(f.open, widgets.DialogMedium, func() {
		ui.Column().Style(widgets.FlexFill, style.Height(widgets.ModalMaxHeight(520)), style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
			widgets.DialogTitle("Filter " + f.name + " by its values").Style(style.NoShrink(true))
			ui.Row().Style(style.NoShrink(true)).Children(func() { widgets.SearchBox(f.search, "Find a value", 0).AutoFocus() })
			ui.DynamicOn(f.ver.Get, func(uint64) {
				switch {
				case f.loading:
				case f.err != "":
					widgets.FormError(f.err).Selectable()
				default:
					ui.List(func() []int { return shown(true) }, func(idx int) int { return idx }, func(idx int, _ ui.ListRow) {
						v := &f.values[idx]
						ui.Row().Style(style.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceSM)), style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
							ui.Checkbox(v.checked, "")
							text := ui.Text(func() string {
								a.TrackSettings()
								return cellText(a.Settings().ViewFormat.FormatColumn(v.v, f.name, f.isKey), 80)
							}).Style(style.Grow(1), style.Shrink(1), style.SingleLine(true))
							if v.v == nil {
								text.Style(style.TextColor(func() style.Color { return widgets.PaletteFor(c).Null }), style.Italic(true))
							}
							ui.Text(fmt.Sprint(v.count)).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
						})
					}).Style(style.Grow(1), style.MinHeight(0), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Radius(widgets.RadiusMedium))
					if len(f.values) == maxDistinct {
						ui.Textf("The %d most frequent values.", maxDistinct).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.NoShrink(true))
					}
				}
			})
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.NoShrink(true)).Children(func() {
				ui.Button("All").OnClick(func() {
					for _, i := range shown(false) {
						f.values[i].checked.Set(true)
					}
				})
				ui.Button("None").OnClick(func() {
					for i := range f.values {
						f.values[i].checked.Set(false)
					}
				})
				ui.Spacer()
				ui.Button("Cancel").OnClick(func() {
					f.dismiss.AllowClose()
					f.open.Set(false)
				})
				widgets.OnConfirmUnless(ui.PrimaryButton("Filter"), func() string {
					return widgets.When(len(chosenValues(true)) == 0, "Choose a value first")
				}, func() {
					chosen := chosenValues(false)
					f.dismiss.AllowClose()
					f.open.Set(false)
					f.apply(rowCond{col: f.col, op: "in", vals: chosen})
				})
			})
		})
	})
	f.dismiss.Keep(f.open, func() any {
		checked := make([]bool, len(f.values))
		for i, v := range f.values {
			checked[i] = v.checked.Peek()
		}
		return checked
	}, nil)
}
