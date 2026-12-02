package app

import (
	"strings"

	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// The connection sheet's parts: the engine list at its left, the route
// panel at its right, and the room around their content.
const (
	engineListWidth = 216
	routePanelWidth = 308
	sheetPadX       = widgets.DialogPad
	sheetPadY       = widgets.PadSectionY + 2
	// sheetMaxHeight is the sheet's height in a window that has the room.
	sheetMaxHeight = 780
	// Under these window widths the route panel, then the engine list,
	// are not built: the form keeps its room.
	sheetPanelMinWindow = 1000
	sheetListMinWindow  = 760
)

// gridCell is a part of a fieldRow: span of its 12 columns, and what
// build puts there.
type gridCell struct {
	span  int
	build func()
}

// span is a cell of n of a fieldRow's 12 columns.
func span(n int, build func()) gridCell { return gridCell{n, build} }

// fieldRow lays fields out side by side on a row of 12 columns, each
// cell spanning its own; a cell of nil build leaves its columns empty.
func fieldRow(c *ui.Context, cells ...gridCell) {
	ui.Grid(c).Columns(12).GapX(12).AlignItems(ui.Start).Children(func() {
		for _, cell := range cells {
			col := ui.Column(c).ColumnSpan(cell.span).MinWidth(0)
			if cell.build != nil {
				col.Children(cell.build)
			}
		}
	})
}

// sectionHeading is a section's name in small capitals, over a rule to
// its end, with trailing after the rule: a choice of the section's, as a
// topology, or a summary.
func sectionHeading(c *ui.Context, label string, trailing func()) ui.Element {
	return ui.Row(c).Gap(10).AlignItems(ui.Center).MinHeight(22).Children(func() {
		ui.Text(c, strings.ToUpper(label)).Label(label).SingleLine().Shrink(0).
			FontSize(widgets.TextMeta).FontWeight(600).LetterSpacing(0.6).TextColor(widgets.PaletteOf(c).Muted)
		ui.Box(c).Height(1).Grow(1).Background(c.Theme().Border)
		if trailing != nil {
			trailing()
		}
	})
}

// sheetField is a ui.Field whose label has an info mark after it that
// shows tip, and trailing at the end of the label's line, as the menu of
// where a password comes from. It returns the field, for its Error and
// Description.
func sheetField(c *ui.Context, label, tip string, trailing func(), fn func()) ui.Element {
	var field ui.Element
	ui.Column(c).Children(func() {
		field = ui.Field(c, label, fn)
		if tip != "" {
			field.Tooltip(tip)
			w, _ := c.MeasureText(0, ui.Span{Text: label, Size: c.Theme().FontSize, Weight: 500})
			ui.Icon(c, widgets.IconInfo).FontSize(widgets.IconSmall).TextColor(widgets.PaletteOf(c).Muted).
				Absolute().Left(w + 5).Top(3).Tooltip(tip)
		}
		if trailing != nil {
			ui.Row(c).Absolute().Right(0).Top(-1).AlignItems(ui.Center).Children(trailing)
		}
	})
	return field
}

// fieldNote is a short line under a field, in col, saying more in its
// tooltip.
func fieldNote(c *ui.Context, text, tip string, col ui.Color) ui.Element {
	n := ui.Text(c, text).FontSize(widgets.TextSmall).TextColor(col)
	if tip != "" {
		n.Tooltip(tip)
	}
	return n
}

// cellError shows msg, why in's value is refused, under it on one line
// that may run past a narrow cell, as a port's does under its neighbour,
// rather than wrapping in it.
func cellError(c *ui.Context, in ui.Element, msg string) {
	if msg == "" {
		return
	}
	in.Invalid(true)
	var text ui.Element
	// The line keeps its height in the cell; the text, placed on it, takes
	// the width it needs.
	ui.Box(c).Height(16).Children(func() {
		w, _ := c.MeasureText(0, ui.Span{Text: msg, Size: widgets.TextSmall})
		text = ui.Text(c, msg).FontSize(widgets.TextSmall).TextColor(c.Theme().Danger).SingleLine().Absolute().Left(0).Top(0).Width(w + 1)
	})
	in.ErrorMessage(text)
}

// portCell is the Port field of a fieldRow cell, typed in port, with why
// it is refused, as what, under it; label names it for a screen reader
// where "Port" alone does not.
func (f *connForm) portCell(c *ui.Context, field formField, port *string, placeholder, label, what string) {
	var in ui.Element
	ui.Field(c, "Port", func() {
		in = ui.TextInput(c, port).Placeholder(placeholder)
		if label != "" {
			in.Label(label)
		}
		f.focusIf(field, in)
	})
	cellError(c, in, f.showError(field, portProblem(*port, what)))
}

// focusIf gives in the focus when the form asks it for field, once.
func (f *connForm) focusIf(field formField, in ui.Element) ui.Element {
	if field != fieldNone && f.focus == field {
		in.Focus()
		f.focus = fieldNone
	}
	return in
}

// showError is the error a field shows: live, what its value says now,
// else the refusal about it.
func (f *connForm) showError(field formField, live string) string {
	if live != "" {
		if f.errField == field && f.err != "" {
			f.errShown = true
		}
		return sentence(live)
	}
	return f.fieldError(field)
}
