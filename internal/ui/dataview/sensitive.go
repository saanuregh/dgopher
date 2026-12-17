package dataview

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// MaskedText is what a grid shows of a hidden value.
const MaskedText = "••••••"

var (
	// sensitiveName matches the words of column names whose values are
	// secrets or personal numbers: passwords, tokens, keys, card numbers.
	sensitiveName = regexp.MustCompile(`(^|_)(pass|password|passwd|pwd|secret|token|api_?key|private_?key|salt|otp|ssn|social_security|tax_id|card_?(number|no)|cvv|cvc|iban|pin)($|_)`)
	camelWord     = regexp.MustCompile(`([a-z0-9])([A-Z])`)
)

// looksSensitive reports whether a column's name says its values are
// secrets, in snake_case or camelCase.
func looksSensitive(name string) bool {
	return sensitiveName.MatchString(strings.ToLower(camelWord.ReplaceAllString(name, "${1}_${2}")))
}

// filterWord is a word of a filter, quoted or not, as a column's name may
// be.
var filterWord = regexp.MustCompile(`[\p{L}_][\p{L}\p{N}_$]*`)

// FilterNamesMasked reports whether filter names a column whose values the
// table hides: as its grid hides them, once read, and as the project and
// the settings hide them. Any word counts, a string's too, so a filter
// kept for a later run holds no hidden value.
func (t *TableTab) FilterNamesMasked(filter string) bool {
	v := t.view
	hidden := t.Conn.Project.HiddenValues[tableHistoryKey(t.Conn, t.Object)]
	auto := !v.a.Settings().ShowSensitive
	for _, w := range filterWord.FindAllString(filter, -1) {
		named := func(c string) bool { return strings.EqualFold(c, w) }
		if auto && looksSensitive(w) || slices.ContainsFunc(hidden, named) {
			return true
		}
		for i, c := range v.src.Cols {
			if i < len(v.grid.masked) && v.grid.masked[i] && named(c.Name) {
				return true
			}
		}
	}
	return false
}

// maskColumns works out which columns of the rows hide their values: those
// the project hides for the table, and those that look sensitive unless
// the settings show them; what the user chose in this view comes first.
func (v *Viewer) maskColumns() {
	var listed []string
	if v.source.Table != nil && len(v.source.Conn.Project.HiddenValues) > 0 {
		listed = v.source.Conn.Project.HiddenValues[v.historyKey()]
	}
	show := v.a.Settings().ShowSensitive
	if v.maskValid &&
		v.maskShow == show &&
		len(v.grid.masked) == len(v.src.Cols) &&
		slices.Equal(v.maskCols, v.src.Cols) &&
		slices.Equal(v.maskListed, listed) &&
		maps.Equal(v.maskChosenCache, v.maskChosen) {
		return
	}
	auto := !show
	v.grid.masked = make([]bool, len(v.src.Cols))
	for i, c := range v.src.Cols {
		masked, chosen := v.maskChosen[c.Name]
		if !chosen {
			masked = slices.Contains(listed, c.Name) || auto && looksSensitive(c.Name)
		}
		v.grid.masked[i] = masked
	}
	v.maskValid = true
	v.maskShow = show
	v.maskCols = slices.Clone(v.src.Cols)
	v.maskListed = slices.Clone(listed)
	v.maskChosenCache = maps.Clone(v.maskChosen)
}

// toastMasked tells the user why an action on a masked column was refused.
func (g *Grid) toastMasked(a Host, src *Source, col int, action string) {
	if a != nil && col >= 0 && col < len(src.Cols) {
		a.Toast("Values in "+src.Cols[col].Name+" are hidden — choose Show Values in the column header menu to "+action, "", nil)
	}
}

// SyncSettings refreshes column masking and grid appearance after user
// settings (ShowSensitive, GridFont, ViewFormat) change live.
func (v *Viewer) SyncSettings() {
	v.maskColumns()
	v.grid.invalidateOrder()
	v.grid.bumpRows()
	v.grid.bumpEdit()
}

// MaskedColumns says which columns of a table hide their values, as its
// grid first hides them: those the project hides for the table, and those
// that look sensitive unless the settings show them.
func MaskedColumns(cn *connection.Conn, schema, table string, cols []string, showSensitive bool) []bool {
	hidden := cn.Project.HiddenValues[tableHistoryKey(cn, db.Object{Schema: schema, Name: table})]
	masked := make([]bool, len(cols))
	for i, c := range cols {
		masked[i] = slices.Contains(hidden, c) || !showSensitive && looksSensitive(c)
	}
	return masked
}

// valuesMenu offers to hide a column's values, or show them: for the
// team, in the project's file, when the rows are a table's; else in this
// view only.
func (v *Viewer) valuesMenu(m *ui.Menu, col int) {
	name := v.src.Cols[col].Name
	key := v.historyKey()
	p := v.source.Conn.Project
	listed := key != "" && slices.Contains(p.HiddenValues[key], name)
	if col < len(v.grid.masked) && v.grid.masked[col] {
		m.Item("Show Values").OnClick(func() {
			if listed {
				v.setHiddenValues(name, false)
			} else {
				v.chooseMask(name, false)
			}
		})
		return
	}
	m.Item("Hide Values").OnClick(func() {
		if key != "" && p.Writable() == nil {
			v.setHiddenValues(name, true)
		} else {
			v.chooseMask(name, true)
		}
	})
}

func (v *Viewer) chooseMask(name string, masked bool) {
	if v.maskChosen == nil {
		v.maskChosen = map[string]bool{}
	}
	v.maskChosen[name] = masked
	v.maskValid = false
	v.SyncSettings()
	v.bump()
}

// setHiddenValues adds a column to the table's hidden values in the
// project's file, or takes it out.
func (v *Viewer) setHiddenValues(name string, hide bool) {
	p, key := v.source.Conn.Project, v.historyKey()
	if err := p.Writable(); err != nil {
		v.a.ShowReport(widgets.ErrorReportOf("Could not change the hidden values", err))
		return
	}
	if p.HiddenValues == nil {
		p.HiddenValues = map[string][]string{}
	}
	cols := slices.DeleteFunc(slices.Clone(p.HiddenValues[key]), func(c string) bool { return c == name })
	if hide {
		cols = append(cols, name)
	}
	if len(cols) == 0 {
		delete(p.HiddenValues, key)
	} else {
		p.HiddenValues[key] = cols
	}
	if err := p.Save(v.a.ProjectConfigs(p)); err != nil {
		v.a.ShowReport(widgets.ErrorReportOf("Could not change the hidden values", err))
		return
	}
	delete(v.maskChosen, name)
	v.maskValid = false
	v.SyncSettings()
	v.bump()
	verb := "shown"
	if hide {
		verb = "hidden"
	}
	v.a.Record(&v.source.Conn.Config, audit.Event{Kind: audit.KindConfig, Detail: fmt.Sprintf("values of %s in %s %s on screen", name, key, verb)})
}
