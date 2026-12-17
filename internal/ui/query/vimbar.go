package query

import (
	"cmp"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// syncVim gives the editor Vim's keys, or takes them away, as the
// settings say.
func (q *Tab) syncVim() bool {
	changed := false
	switch on := q.a.Settings().Vim; {
	case on && q.Editor.Vim == nil:
		v := editor.NewVim()
		v.ReadClipboard, v.WriteClipboard, v.Save = q.a.ReadClipboard, q.a.WriteClipboard, q.save
		q.Editor.Vim = v
		changed = true
	case !on && q.Editor.Vim != nil:
		q.Editor.Vim = nil
		changed = true
	}
	status := ""
	if v := q.Editor.Vim; v != nil {
		status = cmp.Or(v.Status(), "-- NORMAL --")
	}
	if q.vimStatus != nil && q.vimStatus.Peek() != status {
		q.vimStatus.Set(status)
	}
	return changed
}

// vimBar shows Vim's mode, the command being typed, or what the last
// said, under the editor.
func (q *Tab) vimBar() {
	ui.Show(func() bool { return q.vimStatus.Get() != "" }, func() {
		ui.Row().Style(s.Padding(widgets.PadStatusY, widgets.PadStatusX), s.BorderColor(s.Palette.Border), s.BorderWidth(1, 0, 0, 0)).Children(func() {
			ui.Text(q.vimStatus).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()), s.SingleLine(true))
		})
	})
}
