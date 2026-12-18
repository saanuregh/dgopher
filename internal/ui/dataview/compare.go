package dataview

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// rowSnapshot is the rows of a result kept to compare with another's.
type rowSnapshot struct {
	title string
	place connection.Place
	cols  []string
	rows  [][]any
	// key names the columns that tell the rows apart, when they are a
	// table's; masked those whose values the grid hid.
	key    []string
	masked []string
}

// snapshot keeps the rows read, which later reads leave as they are.
func (v *Viewer) snapshot() *rowSnapshot {
	s := &rowSnapshot{title: "result", rows: slices.Clone(v.src.Rows)}
	if v.source.Conn != nil {
		s.place = v.source.Conn.PlaceOf(v.source.Database)
	}
	if v.source.Table != nil {
		s.title = v.source.Table.Name
	}
	s.title += " at " + v.a.Now().Format(time.TimeOnly)
	for i, c := range v.src.Cols {
		s.cols = append(s.cols, c.Name)
		if v.grid.isMasked(i) {
			s.masked = append(s.masked, c.Name)
		}
	}
	if key, _, err := v.keyColumns(); err == nil && v.source.Table != nil {
		if !slices.ContainsFunc(key, func(k string) bool { return !slices.Contains(s.cols, k) }) {
			s.key = key
		}
	}
	return s
}

// compareMenu pins the rows to compare, or compares them with those
// pinned.
func (v *Viewer) compareMenu(m *ui.Menu) {
	pinned := v.a.Dialogs().pinned
	widgets.MenuItem(m.Item("Pin These Rows for Comparison"), widgets.When(len(v.src.Cols) == 0, "No rows to pin")).OnClick(func() {
		v.a.Dialogs().pinned = v.snapshot()
		v.a.Toast("Pinned the rows: compare another result with them", "", nil)
	})
	if pinned == nil {
		widgets.MenuItem(m.Item("Compare with Pinned Rows"), "Pin another result's rows first")
		return
	}
	m.Item("Compare with " + pinned.title).OnClick(func() {
		v.a.AddTab(newCompareTab(pinned, v.snapshot()))
	})
	m.Item("Unpin " + pinned.title).OnClick(func() {
		v.a.Dialogs().pinned = nil
	})
}

// Kinds of the rows of a comparison.
const (
	rowSame = iota
	rowChanged
	rowOnlyA
	rowOnlyB
)

// rowDiff is a row of a comparison: of both results, matched, or of one.
// Its values follow the comparison's columns, and diff marks those that
// differ.
type rowDiff struct {
	kind int
	a, b []any
	diff []bool
}

// missing is the value of a column a result does not have.
type missingValue struct{}

var missing = missingValue{}

// compareRows matches the rows of two results by the values of key, or
// by their position without one, and tells how they differ over the
// columns of both, those of one only included.
func compareRows(a, b *rowSnapshot, key []string) (cols []string, diffs []rowDiff) {
	cols = slices.Clone(a.cols)
	for _, c := range b.cols {
		if !slices.Contains(cols, c) {
			cols = append(cols, c)
		}
	}
	align := func(s *rowSnapshot, row []any) []any {
		out := make([]any, len(cols))
		for i, c := range cols {
			out[i] = missing
			if j := slices.Index(s.cols, c); j >= 0 {
				out[i] = row[j]
			}
		}
		return out
	}
	pair := func(x, y []any) rowDiff {
		d := rowDiff{kind: rowSame, a: x, b: y, diff: make([]bool, len(cols))}
		for i := range cols {
			if !sameValue(x[i], y[i]) {
				d.diff[i], d.kind = true, rowChanged
			}
		}
		return d
	}
	keyOf := func(row []any) string {
		parts := make([]string, len(key))
		for i, k := range key {
			parts[i] = fmt.Sprintf("%T:%s", row[slices.Index(cols, k)], db.Display(row[slices.Index(cols, k)]))
		}
		return strings.Join(parts, "\x1f")
	}
	if len(key) == 0 {
		for i := range max(len(a.rows), len(b.rows)) {
			switch {
			case i >= len(b.rows):
				diffs = append(diffs, rowDiff{kind: rowOnlyA, a: align(a, a.rows[i])})
			case i >= len(a.rows):
				diffs = append(diffs, rowDiff{kind: rowOnlyB, b: align(b, b.rows[i])})
			default:
				diffs = append(diffs, pair(align(a, a.rows[i]), align(b, b.rows[i])))
			}
		}
		return cols, diffs
	}
	inB := map[string]int{}
	for i, row := range b.rows {
		inB[keyOf(align(b, row))] = i
	}
	matched := make([]bool, len(b.rows))
	for _, row := range a.rows {
		x := align(a, row)
		if j, ok := inB[keyOf(x)]; ok && !matched[j] {
			matched[j] = true
			diffs = append(diffs, pair(x, align(b, b.rows[j])))
		} else {
			diffs = append(diffs, rowDiff{kind: rowOnlyA, a: x})
		}
	}
	for j, row := range b.rows {
		if !matched[j] {
			diffs = append(diffs, rowDiff{kind: rowOnlyB, b: align(b, row)})
		}
	}
	return cols, diffs
}

// sameValue reports whether two values are equal, as the grid shows them.
func sameValue(x, y any) bool {
	switch {
	case x == missing || y == missing:
		return x == y
	case x == nil || y == nil:
		return x == nil && y == nil
	}
	return compareValues(x, y) == 0
}

// CompareTab shows two results side by side: the rows of both, matched,
// with what differs marked.
type CompareTab struct {
	a, b *rowSnapshot
	// matchBy is "" for the rows' position, else a column or "key"; the
	// select shows its label.
	matchBy    string
	matchLabel *ui.Signal[string]
	// shown is 0 for the differences, 1 for every row.
	shown *ui.Signal[int]
	ver   *ui.Signal[uint64]
	cols  []string
	diffs []rowDiff
	lines []compareLine
	// maskedCol is whether A or B hid the values of cols[i].
	maskedCol                   []bool
	same, changed, onlyA, onlyB int
}

// compareLine is a line of the comparison's table: a row of A or of B,
// or of both when they are the same.
type compareLine struct {
	diff *rowDiff
	side int // 0 both, 1 A, 2 B
}

func newCompareTab(a, b *rowSnapshot) *CompareTab {
	t := &CompareTab{
		a:          a,
		b:          b,
		matchLabel: ui.NewSignal(""),
		shown:      ui.NewSignal(0),
		ver:        ui.NewSignal[uint64](0),
	}
	labels, values := t.matchChoices()
	at := 0
	if len(values) > 1 && values[1] == "key" {
		at = 1 // the key of A, which B has
	}
	t.matchBy = values[at]
	t.matchLabel.Set(labels[at])
	t.compare()
	return t
}

// matchChoices are the ways rows can be matched: by position, by the
// key of A when B has its columns, or by a column of both.
func (t *CompareTab) matchChoices() (labels, values []string) {
	labels, values = []string{"Row position"}, []string{""}
	if len(t.a.key) > 0 && !slices.ContainsFunc(t.a.key, func(k string) bool { return !slices.Contains(t.b.cols, k) }) {
		labels, values = append(labels, "Key ("+strings.Join(t.a.key, ", ")+")"), append(values, "key")
	}
	for _, col := range t.a.cols {
		if slices.Contains(t.b.cols, col) {
			labels, values = append(labels, col), append(values, col)
		}
	}
	return labels, values
}

func (t *CompareTab) compare() {
	var key []string
	switch t.matchBy {
	case "":
	case "key":
		key = t.a.key
	default:
		key = []string{t.matchBy}
	}
	t.cols, t.diffs = compareRows(t.a, t.b, key)
	t.maskedCol = make([]bool, len(t.cols))
	for i, col := range t.cols {
		t.maskedCol[i] = slices.Contains(t.a.masked, col) || slices.Contains(t.b.masked, col)
	}
	t.same, t.changed, t.onlyA, t.onlyB = t.counts()
	t.lay()
}

// lay puts the rows on lines: one for rows the same, two for rows that
// differ, A's first.
func (t *CompareTab) lay() {
	t.lines = t.lines[:0]
	showAll := t.shown.Peek() == 1
	for i := range t.diffs {
		d := &t.diffs[i]
		switch d.kind {
		case rowSame:
			if showAll {
				t.lines = append(t.lines, compareLine{diff: d})
			}
		case rowChanged:
			t.lines = append(t.lines, compareLine{diff: d, side: 1}, compareLine{diff: d, side: 2})
		case rowOnlyA:
			t.lines = append(t.lines, compareLine{diff: d, side: 1})
		case rowOnlyB:
			t.lines = append(t.lines, compareLine{diff: d, side: 2})
		}
	}
	if t.ver != nil {
		t.ver.Set(t.ver.Peek() + 1)
	}
}

func (t *CompareTab) counts() (same, changed, onlyA, onlyB int) {
	for _, d := range t.diffs {
		switch d.kind {
		case rowSame:
			same++
		case rowChanged:
			changed++
		case rowOnlyA:
			onlyA++
		case rowOnlyB:
			onlyB++
		}
	}
	return
}

func (t *CompareTab) Title() string                { return t.a.title + " ↔ " + t.b.title }
func (t *CompareTab) Connection() *connection.Conn { return nil }
func (t *CompareTab) Places() []connection.Place {
	var out []connection.Place
	if t.a != nil && t.a.place.Conn != nil {
		out = append(out, t.a.place)
	}
	if t.b != nil && t.b.place.Conn != nil {
		out = append(out, t.b.place)
	}
	return out
}
func (t *CompareTab) CloseReason() string { return "" }
func (t *CompareTab) Close()              {}

func (t *CompareTab) View() {
	c := ui.Current()
	ui.Column().Style(style.Grow(1)).Children(func() {
		widgets.Bar("Comparison", func() {
			widgets.BarTitle(func() {
				ui.Text("A: "+t.a.title+"   B: "+t.b.title).Style(style.FontWeight(style.Bold), style.SingleLine(true), style.Shrink(1))
				ui.Text(func() string {
					t.ver.Get()
					return fmt.Sprintf("%d the same · %d changed · %d only in A · %d only in B", t.same, t.changed, t.onlyA, t.onlyB)
				}).Style(style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Shrink(1))
			}).Style(style.Grow(1))
			labels, values := t.matchChoices()
			ui.Text("Match rows by").Style(style.TextColor(widgets.MutedColor()))
			ui.Select(t.matchLabel, labels).Label("Match rows by").OnChange(func() {
				if by := values[max(0, slices.Index(labels, t.matchLabel.Peek()))]; by != t.matchBy {
					t.matchBy = by
					t.compare()
				}
			})
			ui.Segmented(t.shown, "Differences", "All Rows").Label("Rows shown").OnChange(func() {
				t.lay()
			})
		})
		ui.DynamicOn(t.ver.Get, func(uint64) {
			if len(t.lines) == 0 {
				widgets.EmptyState(widgets.IconTable, "The rows are the same.", "", nil)
				return
			}
			cols := []ui.TableColumn{{Title: "", ID: "side", Width: 34, Fixed: true}}
			for _, name := range t.cols {
				cols = append(cols, ui.TableColumn{Title: name, Width: 150})
			}
			rows := make([]int, len(t.lines))
			for i := range rows {
				rows[i] = i
			}
			ui.Table(rows, func(r int) int { return r }, cols, func(r, col int) {
				line := t.lines[r]
				d := line.diff
				if col == 0 {
					marks := []string{"=", "A", "B"}
					box := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center), style.Justify(style.Center))
					if d.kind == rowOnlyA || d.kind == rowOnlyB {
						box.Draw(func(p *ui.Painter, r ui.Rect) {
							pal := widgets.PaletteIn(p)
							fill := pal.Inserted
							if d.kind == rowOnlyA {
								fill = pal.Deleted
							}
							widgets.PaintTableCellFill(p, r, fill, style.Color{})
						})
					}
					box.Children(func() {
						ui.Text(marks[line.side]).Style(widgets.FontSize(widgets.TextMeta), style.FontWeight(style.Bold), style.TextColor(widgets.MutedColor()))
					})
					return
				}
				i := col - 1
				values := d.a
				if line.side == 2 {
					values = d.b
				}
				box := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Justify(style.Center), style.Padding(widgets.Pad(0, widgets.SpaceXXS)))
				box.Draw(func(p *ui.Painter, r ui.Rect) {
					pal := widgets.PaletteIn(p)
					var fill, bar style.Color
					switch {
					case d.kind == rowOnlyA:
						fill = pal.Deleted
					case d.kind == rowOnlyB:
						fill = pal.Inserted
					case d.diff != nil && d.diff[i]:
						fill = pal.Modified
						bar = widgets.ModifiedBarColor(pal)
					default:
						return
					}
					widgets.PaintTableCellFill(p, r, fill, bar)
				})
				masked := t.maskedCol[i]
				box.Children(func() {
					switch v := values[i]; {
					case v == missing:
						ui.Text("—").Style(style.TextColor(widgets.MutedColor()))
					case v == nil:
						ui.Text("NULL").Style(style.TextColor(func() style.Color { return widgets.PaletteFor(c).Null }), style.Italic(true))
					case masked:
						ui.Text(MaskedText).Style(style.TextColor(widgets.MutedColor()))
					default:
						ui.Text(cellText(db.Display(v), 120)).Style(style.SingleLine(true))
					}
				})
			}).Style(style.Grow(1)).Label("Compared rows")
		})
	})
}
