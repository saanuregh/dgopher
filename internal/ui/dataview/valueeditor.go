package dataview

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Forms of the value editor besides its text.
const (
	formTree     = "Tree"
	formList     = "List"
	formCalendar = "Calendar"
	formSwitch   = "True or False"
	formText     = "Text"
)

// valueEditor edits a cell's whole value: as text, and in the form its
// type suits, a tree of JSON, the list of an enum's values, a calendar
// for dates, a switch for booleans, which writes the text.
type valueEditor struct {
	open     *ui.Signal[bool]
	g        *Grid
	src      *Source
	gen      int
	row, col int
	text     *ui.Signal[string]
	area     editor.CodeArea // edits text
	editable bool
	info     columnInfo

	forms   *ui.Signal[[]string] // those offered, the text last
	form    *ui.Signal[string]   // the one shown
	formIdx *ui.Signal[int]

	enum    []string
	choice  *ui.Signal[string]    // the enum value chosen
	when    *ui.Signal[time.Time] // the calendar's date and time
	date    dateLayout            // how the value spells its date
	truth   *ui.Signal[int]       // the switch: 0 true, 1 false
	tree    jsonTree
	dismiss widgets.DismissGuard
}

// columnInfo is what the editor needs to know of a column of the rows:
// its type, as the table's catalog says where the column is a table's,
// and the engine.
type columnInfo struct {
	Type   string
	Engine db.Engine
}

func openValueEditor(a Host, g *Grid, src *Source, row, col int) {
	v, _ := g.value(src, row, col)
	editable := g.edits != nil && g.columnReadOnly(col) == "" && !g.isMasked(col)
	text := ""
	switch {
	case v == nil || v == unset || v == db.Default:
	case editable:
		text = PrettyValue(editText(v))
	default:
		text = PrettyValue(a.Settings().ViewFormat.Format(v))
	}
	if g.isMasked(col) {
		text = MaskedText
	}
	e := &valueEditor{
		open:     ui.NewSignal(true),
		g:        g,
		src:      src,
		gen:      g.gen,
		row:      row,
		col:      col,
		text:     ui.NewSignal(text),
		editable: editable,
		info:     columnInfo{Type: src.Cols[col].Type},
		forms:    ui.NewSignalFunc([]string{formText}, slices.Equal),
		form:     ui.NewSignal(formText),
		formIdx:  ui.NewSignal(0),
		choice:   ui.NewSignal(""),
		when:     ui.NewSignal(time.Time{}),
		truth:    ui.NewSignal(0),
	}
	if g.columnInfo != nil {
		e.info = g.columnInfo(col)
	}
	e.offerForms()
	a.Dialogs().valueEdit.set(e)
	if g.enumValues != nil && e.editable && e.form.Peek() == formText {
		g.enumValues(col, func(values []string) {
			if len(values) > 0 && a.Dialogs().valueEdit.peek() == e && e.g.gen == e.gen {
				e.enum = values
				e.choice.Set(e.text.Peek())
				e.forms.Set([]string{formList, formText})
				e.form.Set(formList)
				e.formIdx.Set(0)
			}
		})
	}
}

// offerForms works out the forms the column's type suits, the first
// shown.
func (e *valueEditor) offerForms() {
	typ := strings.ToLower(e.info.Type)
	text := e.text.Peek()
	form := formText
	switch {
	case text == MaskedText:
	case typ == "bool" || typ == "boolean" || typ == "tinyint(1)":
		form = formSwitch
		if t := strings.ToLower(text); t == "false" || t == "0" || t == "f" {
			e.truth.Set(1)
		}
	case dateType(typ) != "":
		d, when, ok := parseDateText(text, dateType(typ) == "datetime")
		if ok {
			form, e.date = formCalendar, d
			e.when.Set(when)
		}
	case isJSONDocument(text):
		form = formTree
	}
	forms := []string{formText}
	if form != formText {
		forms = []string{form, formText}
	}
	e.forms.Set(forms)
	e.form.Set(form)
	e.formIdx.Set(0)
}

// dateType says whether a type holds dates ("date") or dates and times
// ("datetime"), "" for neither.
func dateType(typ string) string {
	switch {
	case strings.Contains(typ, "timestamp") || strings.Contains(typ, "datetime"):
		return "datetime"
	case typ == "date" || typ == "date32":
		return "date"
	}
	return ""
}

// dateLayout is how a value spells its date and time: the separator
// between them, 0 for a date alone, and what follows the minutes, as
// seconds and a zone, kept as they were.
type dateLayout struct {
	sep  byte
	rest string
}

var dateText = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})(?:([ T])(\d{2}:\d{2})(.*))?$`)

// parseDateText reads a date, with its time when it has one or withTime
// asks for one: an empty value starts today.
func parseDateText(text string, withTime bool) (dateLayout, time.Time, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		now := time.Now()
		d := dateLayout{}
		if withTime {
			d.sep, d.rest = ' ', ":00"
		}
		return d, time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local), true
	}
	m := dateText.FindStringSubmatch(text)
	if m == nil {
		return dateLayout{}, time.Time{}, false
	}
	day, err := time.ParseInLocation("2006-01-02", m[1], time.Local)
	if err != nil {
		return dateLayout{}, time.Time{}, false
	}
	if m[2] == "" {
		return dateLayout{}, day, true
	}
	clock, err := time.Parse("15:04", m[3])
	if err != nil {
		return dateLayout{}, time.Time{}, false
	}
	when := time.Date(day.Year(), day.Month(), day.Day(), clock.Hour(), clock.Minute(), 0, 0, time.Local)
	return dateLayout{sep: m[2][0], rest: m[4]}, when, true
}

// text spells a date and time as the value spelled its own.
func (d dateLayout) text(when time.Time) string {
	if d.sep == 0 {
		return when.Format("2006-01-02")
	}
	return when.Format("2006-01-02") + string(d.sep) + when.Format("15:04") + d.rest
}

// truthText is how an engine's column takes true or false.
func truthText(e db.Engine, typ string, truth bool) string {
	r, ok := db.SQL(e)
	numeric := ok && r.BooleansAreNumbers() || strings.EqualFold(typ, "tinyint(1)")
	switch {
	case numeric && truth:
		return "1"
	case numeric:
		return "0"
	case truth:
		return "true"
	}
	return "false"
}

func valueEditorView(a Host, e *valueEditor) {
	widgets.Modal(e.open, widgets.DialogMedium, func() {
		ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Center)).Children(func() {
				ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Baseline), s.Grow(1)).Children(func() {
					widgets.DialogTitle(e.src.Cols[e.col].Name)
					ui.Text(e.info.Type).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
				})
				ui.Show(func() bool { return len(e.forms.Get()) > 1 }, func() {
					forms := e.forms.Peek()
					ui.Segmented(e.formIdx, forms...).Label("Editor").OnChange(func() {
						at := e.formIdx.Peek()
						if at >= 0 && at < len(forms) {
							e.switchForm(forms[at])
						}
					})
				})
			})
			ui.Column().Style(s.Height(320)).Children(func() {
				ui.DynamicOn(e.form.Get, func(form string) {
					switch form {
					case formTree:
						e.treeView()
					case formList:
						ui.ScrollView().Style(s.Grow(1), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(widgets.RadiusMedium)).Children(func() {
							ui.RadioGroup(func() {
								for _, v := range e.enum {
									ui.Radio(e.choice, v, v).Disabled(!e.editable).Style(s.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceSM))).OnChange(func() {
										e.text.Set(e.choice.Peek())
									})
								}
							}).Label("Values").Style(s.Padding(widgets.Pad(widgets.SpaceXS)))
						})
					case formCalendar:
						ui.Watch(e.when.Get, func(next, _ time.Time) {
							e.text.Set(e.date.text(next))
						})
						ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceLG))).Children(func() {
							ui.Calendar(e.when).Browse().Disabled(!e.editable)
							if e.date.sep != 0 {
								ui.TimeInput(e.when).Label("Time").Disabled(!e.editable)
							}
						})
						ui.Text(e.text).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody), s.TextColor(widgets.MutedColor())).Selectable()
					case formSwitch:
						ui.Watch(e.truth.Get, func(next, _ int) {
							e.text.Set(truthText(e.info.Engine, e.info.Type, next == 0))
						})
						ui.Segmented(e.truth, "True", "False").Label("Value").Disabled(!e.editable)
					default:
						e.area.Label, e.area.Language = "Value", editor.LanguageDetected
						e.area.AutoFocus, e.area.Disabled = true, !e.editable
						e.area.View(e.text).Style(s.Grow(1))
					}
				})
			})
			ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Justify(s.End)).Children(func() {
				widgets.OnClick(ui.Button("Copy"), func() string {
					return widgets.When(e.text.Get() == MaskedText, "The value is hidden: show the column's values to copy it")
				}, func() {
					a.WriteClipboard(e.text.Peek())
				})
				apply := func(v any) {
					e.dismiss.AllowClose()
					e.open.Set(false)
					if e.g.gen != e.gen || e.g.edits == nil {
						return
					}
					e.g.checkpoint()
					e.g.setValue(e.src, e.row, e.col, v)
				}
				if e.editable {
					ui.Button("Set to NULL").OnClick(func() { apply(nil) })
				}
				ui.Button("Cancel").OnClick(func() {
					e.dismiss.AllowClose()
					e.open.Set(false)
				})
				if e.editable {
					widgets.OnConfirm(ui.PrimaryButton("Save"), func() { apply(db.Typed(e.text.Peek())) })
				}
			})
		})
	})
	e.dismiss.Keep(e.open, func() any {
		if !e.editable {
			return nil // a value only shown has none
		}
		return struct {
			text, choice string
			when         time.Time
			truth        int
		}{e.text.Peek(), e.choice.Peek(), e.when.Peek(), e.truth.Peek()}
	}, nil)
}

// switchForm shows another form, which reads the text as it now is.
func (e *valueEditor) switchForm(form string) {
	text := e.text.Peek()
	switch form {
	case formCalendar:
		d, when, ok := parseDateText(text, e.date.sep != 0)
		if !ok {
			// the text is no date the calendar can show: it stays
			e.formIdx.Set(slices.Index(e.forms.Peek(), e.form.Peek()))
			return
		}
		e.date = d
		e.when.Set(when)
	case formTree:
		if !json.Valid([]byte(text)) {
			e.formIdx.Set(slices.Index(e.forms.Peek(), e.form.Peek()))
			return
		}
	case formSwitch:
		truth := 0
		if t := strings.ToLower(text); t == "false" || t == "0" || t == "f" {
			truth = 1
		}
		e.truth.Set(truth)
	case formList:
		e.choice.Set(text)
	}
	e.form.Set(form)
	if idx := slices.Index(e.forms.Peek(), form); idx >= 0 {
		e.formIdx.Set(idx)
	}
}

// valueTreeLines is how many lines of a tree the value editor shows at
// most.
const valueTreeLines = 2000

// treeView shows the JSON value as a tree, its first levels open.
func (e *valueEditor) treeView() {
	e.tree.read(e.text.Peek(), 2)
	if e.tree.node == nil {
		widgets.FormError("Not JSON: " + e.tree.err.Error())
		return
	}
	ui.ScrollView().Style(s.Grow(1), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(widgets.RadiusMedium), s.Padding(widgets.Pad(widgets.SpaceXS))).Children(func() {
		e.tree.view(e.g.SQLOpts.Engine, e.src.Cols[e.col].Name, valueTreeLines)
	})
	ui.Text(func() string {
		if e.tree.truncated(valueTreeLines) {
			return "The document goes on: the Text editor shows it whole."
		}
		return e.tree.hint() + ". The Text editor changes the value."
	}).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
}
