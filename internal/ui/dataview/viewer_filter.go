package dataview

import (
	"errors"
	"slices"
	"strings"

	"dgopher/internal/safety"
)

// checkFilter refuses a filter that is not one condition that reads: it
// is sent to the server as typed, inside a SELECT.
func (v *Viewer) checkFilter(w string) error {
	if strings.TrimSpace(w) == "" {
		return nil
	}
	err := safety.CheckRead(&v.source.Conn.Config, "SELECT * FROM t WHERE "+w)
	if err == nil {
		return nil
	}
	var r *safety.ReadRefusal
	if !errors.As(err, &r) {
		return err
	}
	switch r.Kind {
	case safety.NotOneStatement:
		return errors.New("the filter is one condition, without ';'")
	case safety.PolicyBlocks:
		// What the connection's policy refuses, as leaving read-only mode.
		return errors.New(r.Verdict.Blocked)
	default:
		return errors.New("the filter must only read")
	}
}

// tableFilter is a condition the Filter menu put on a column.
type tableFilter struct {
	col  int
	sql  string
	cond rowCond // for the filter builder to show
}

// addFilter adds a condition of the Filter menu to the table's filter,
// read on the server.
func (v *Viewer) addFilter(c rowCond) {
	f := tableFilter{col: c.col, cond: c, sql: condSQL(v.dialect(), v.source.Conn.Config.Engine, v.src.Cols[c.col].Name, c)}
	v.setFilter(func() {
		v.menuFilters = append(slices.Clip(v.menuFilters), f)
		v.joinFilters()
	})
}

// clearFilters drops the menu's conditions on a column, or every filter
// for -1.
func (v *Viewer) clearFilters(col int) {
	v.setFilter(func() {
		if col < 0 {
			v.typedWhere, v.menuFilters = "", nil
		} else {
			v.menuFilters = slices.DeleteFunc(slices.Clone(v.menuFilters), func(f tableFilter) bool { return f.col == col })
		}
		v.joinFilters()
	})
}

// filterOn is the filter the server ran that is on a column: the Filter
// menu's conditions on it, and the filter typed when it names the column;
// all of the filter for -1.
func (v *Viewer) filterOn(col int) string {
	if col < 0 {
		return strings.TrimSpace(v.where)
	}
	var parts []string
	if typed := strings.TrimSpace(v.typedWhere); typed != "" && v.where != "" && namesColumn(typed, v.src.Cols[col].Name) {
		parts = append(parts, typed)
	}
	for _, f := range v.menuFilters {
		if f.col == col {
			parts = append(parts, f.sql)
		}
	}
	return strings.Join(parts, " AND ")
}

// namesColumn reports whether a filter typed names a column: as a word
// of its own, in any case, quoted or not.
func namesColumn(filter, column string) bool {
	filter, column = strings.ToLower(filter), strings.ToLower(column)
	word := func(r byte) bool { return r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 0x80 }
	for at := 0; column != ""; {
		i := strings.Index(filter[at:], column)
		if i < 0 {
			return false
		}
		start, end := at+i, at+i+len(column)
		if (start == 0 || !word(filter[start-1])) && (end == len(filter) || !word(filter[end])) {
			return true
		}
		at = start + 1
	}
	return false
}

// setFilter changes the filter by change, then reads the rows under it;
// Cancel on the question about pending changes puts back the filter, and
// the box shows it.
func (v *Viewer) setFilter(change func()) {
	where, typed, menu, count := v.where, v.typedWhere, v.menuFilters, v.count
	change()
	v.syncBuilder()
	v.grid.bumpFilter()
	v.bump()
	if v.applying {
		v.reloadAgain = true // read under the new filter once the changes are written
		return
	}
	v.CheckPending(v.refresh, func() {
		v.where, v.typedWhere, v.menuFilters, v.count = where, typed, menu, count
		v.whereIn.Set(where)
		v.syncBuilder()
		v.grid.bumpFilter()
		v.bump()
	})
}

// syncBuilder refreshes an open filter builder when the table's filter
// changed elsewhere (e.g. via the Filter menu or clearing filters).
func (v *Viewer) syncBuilder() {
	if b := v.builder.Peek(); b != nil && b.from != v.where {
		v.builder.Set(v.newFilterBuilder())
	}
}

// joinFilters makes the filter of the one typed and the menu's.
func (v *Viewer) joinFilters() {
	var parts []string
	if w := strings.TrimSpace(v.typedWhere); w != "" {
		parts = append(parts, "("+w+")")
	}
	for _, f := range v.menuFilters {
		parts = append(parts, f.sql)
	}
	v.where = strings.Join(parts, " AND ")
	if len(parts) == 1 && strings.TrimSpace(v.typedWhere) != "" {
		v.where = v.typedWhere
	}
	v.whereIn.Set(v.where)
	v.count = -1
}
