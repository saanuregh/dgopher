package editor

import (
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	code "github.com/egoist/mygo/ui/editor"
)

// cardHover builds the editor's hover as the app's cards look: the
// problems at the text hovered, each with a bar of its severity's color,
// then the card the owner gave ShowHover.
func cardHover(panel ui.Element, h *code.HoverCard) {
	c := ui.Current()
	ct := h.Theme()
	widgets.CardPanel(panel, false)
	panel.Style(s.Dynamic(func() s.Attr {
		return s.Margin(0, 0, c.Theme().Space(1), 0)
	}))
	widgets.CardScroll().Children(func() {
		if diags := h.Diagnostics(); len(diags) > 0 {
			ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD))).Children(func() {
				for _, d := range diags {
					ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
						ui.Box().Style(s.Width(3), s.Radius(widgets.RadiusRound), s.Background(ct.SeverityColor(d.Severity)), s.AlignSelf(s.Stretch))
						ui.Text(d.Message).Style(s.Shrink(1)).Selectable()
					})
				}
			})
		}
		if text := h.Text(); text != "" {
			ui.Text(text).Style(s.Font(h.Font().Family), s.FontSize(h.Font().Size), s.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD))).Selectable()
		}
		h.Content()
	})
}
