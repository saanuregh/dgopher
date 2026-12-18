package query

import (
	"fmt"
	"slices"
	"strings"

	"dgopher/internal/sqltext"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// outlineEntry is a statement of the editor's text, as the outline lists
// it: its line, its first words, and the comment above it.
type outlineEntry struct {
	start   int // byte offset
	line    int // 1-based
	text    string
	comment string
}

// outlineDialog lists the statements of an editor, to go to one.
type outlineDialog struct {
	open    *ui.Signal[bool]
	q       *Tab
	filter  *ui.Signal[string]
	entries []outlineEntry
	sel     *ui.Signal[int]
}

// outline lists the statements of a text: each by its first line of SQL,
// with the comment lines right above it.
func outline(text string, d sqltext.Dialect, o sqltext.SplitOptions) []outlineEntry {
	var out []outlineEntry
	prevEnd := 0
	for _, st := range sqltext.SplitWith(text, d, o) {
		code := strings.Join(strings.Fields(st.Text), " ")
		above := text[min(prevEnd, st.Start):st.Start]
		prevEnd = st.End
		if code == "" {
			continue
		}
		out = append(out, outlineEntry{start: st.Start, line: strings.Count(text[:st.Start], "\n") + 1,
			text: widgets.OneLine(code, 120), comment: widgets.OneLine(commentAbove(above), 80)})
	}
	return out
}

// commentAbove is the text of the -- comment lines that end a gap
// between statements, those right above the next one.
func commentAbove(gap string) string {
	lines := strings.Split(strings.TrimRight(gap, " \t\r\n"), "\n")
	var comment []string
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "--") {
			break
		}
		comment = append([]string{strings.TrimSpace(strings.TrimPrefix(line, "--"))}, comment...)
	}
	return strings.Join(comment, " ")
}

// openOutline lists the editor's statements, the one at the caret chosen.
func (q *Tab) openOutline() {
	entries := outline(q.Editor.Text(), q.Editor.Dialect, SplitOptions(q.a.Settings()))
	sel := 0
	for i, e := range entries {
		if e.start <= q.Editor.Caret() {
			sel = i
		}
	}
	d := &outlineDialog{
		open:    ui.NewSignal(true),
		q:       q,
		filter:  ui.NewSignal(""),
		entries: entries,
		sel:     ui.NewSignal(sel),
	}
	q.a.QueryDialogs().outline.set(d)
}

// shown are the entries the filter keeps.
func (d *outlineDialog) shown() []outlineEntry {
	f := strings.ToLower(strings.TrimSpace(d.filter.Get()))
	if f == "" {
		return d.entries
	}
	var out []outlineEntry
	for _, e := range d.entries {
		if strings.Contains(strings.ToLower(e.text+" "+e.comment), f) {
			out = append(out, e)
		}
	}
	return out
}

func outlineView(d *outlineDialog) {
	shown := ui.NewMemoFunc(d.shown, slices.Equal)
	initKey := -1
	if list := shown.Peek(); len(list) > 0 {
		idx := min(max(d.sel.Peek(), 0), len(list)-1)
		initKey = list[idx].start
	}
	selKey := ui.NewSignal(initKey)

	ui.Watch(d.filter.Get, func(_, _ string) {
		list := shown.Peek()
		if len(list) == 0 {
			d.sel.Set(0)
			selKey.Set(-1)
			return
		}
		idx := min(max(d.sel.Peek(), 0), len(list)-1)
		d.sel.Set(idx)
		selKey.Set(list[idx].start)
	})
	ui.Watch(d.sel.Get, func(idx, _ int) {
		list := shown.Peek()
		if idx >= 0 && idx < len(list) {
			selKey.Set(list[idx].start)
		}
	})
	ui.Watch(selKey.Get, func(k, _ int) {
		if i := slices.IndexFunc(shown.Peek(), func(e outlineEntry) bool { return e.start == k }); i >= 0 {
			d.sel.Set(i)
		}
	})

	jump := func(i int) {
		list := shown.Peek()
		if i < 0 || i >= len(list) {
			return
		}
		d.open.Set(false)
		d.q.GoTo(list[i].start)
	}
	widgets.Picker(d.open, func(panel ui.Element) {
		panel.Label("Go to statement")
		var list *ui.ListElement[outlineEntry, int]
		ui.Row().Style(s.Padding(widgets.PadSectionY, widgets.PadSectionX), s.Gap(widgets.Space(widgets.SpaceSM)), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Icon(widgets.IconSearch).Style(s.TextColor(widgets.MutedColor()), s.FontSize(widgets.IconLarge))
			in := ui.TextInputBase(d.filter).Placeholder(fmt.Sprintf("Go to one of %d statements", len(d.entries)))
			in.AutoFocus().Style(s.Grow(1), widgets.FontSize(widgets.TextTitle)).Label("Filter")
			widgets.ListKeys(in, d.sel, func() int { return len(shown.Peek()) }, func(i int) {
				if entries := shown.Peek(); list != nil && list.Valid() && i >= 0 && i < len(entries) {
					list.ScrollTo(entries[i].start, 0)
				}
			}, 0, func() {
				jump(d.sel.Peek())
			})
		})
		widgets.ChosenRows(func() {
			list = ui.List(shown.Get, func(e outlineEntry) int { return e.start }, func(e outlineEntry, _ ui.ListRow) {
				ui.Row().Style(s.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceLG)), s.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
					ui.Text(fmt.Sprint(e.line)).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()), s.Width(40), s.TextAlign(s.End))
					ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceXXS)), s.Grow(1), s.Shrink(1)).Children(func() {
						ui.Text(e.text).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody), s.SingleLine(true))
						if e.comment != "" {
							ui.Text(e.comment).Style(widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()), s.SingleLine(true))
						}
					})
				})
			}).Select(selKey).OnActivate(func(e outlineEntry) {
				d.open.Set(false)
				d.q.GoTo(e.start)
			})
			list.Style(s.MaxHeight(420)).Label("Statements")
			ui.Show(func() bool { return len(shown.Get()) == 0 }, func() {
				ui.Text("No statement matches.").Style(s.TextColor(widgets.MutedColor()), s.Padding(widgets.Pad(widgets.SpaceLG)))
			})
		})
	})
}
