package dataview

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/safety"
	"dgopher/internal/ui/widgets"
)

// CheckPending runs then once no change is pending: as DBeaver does, it
// asks first whether to apply the changes, then runs after they are
// written, or to discard them; cancel, if set, undoes what asked. then
// must read the rows again: the rows shown hold the values from before
// the changes. While changes are being written it asks nothing: what
// asked is undone, or dropped, and what runs after the apply stays.
func (v *Viewer) CheckPending(then, cancel func()) {
	if v.applying {
		if cancel != nil {
			cancel()
		}
		return
	}
	v.grid.commitOpenEdit(&v.src)
	n := v.grid.edits.count()
	if n == 0 {
		then()
		return
	}
	if cancel == nil {
		cancel = func() {}
	}
	v.a.AskPending(n, func() {
		v.afterApply = then
		v.reviewChanges()
	}, func() {
		v.discard()
		then()
	}, cancel)
}

// Discard drops the pending changes, as a disconnect does.
func (v *Viewer) Discard() { v.discard() }

// discard drops the pending changes; undo brings them back until the
// rows are read again.
func (v *Viewer) discard() {
	v.grid.checkpoint()
	v.grid.edits.clear()
	v.grid.setEditing(nil)
	v.grid.invalidateOrder()
	v.grid.bumpRows()
	v.grid.bumpEdit()
	v.bump()
}

// changeStatements turns the pending edits into the database's changes,
// and gives the same statements as they show and are audited: masked
// columns' values as MaskedText, as the grid shows them.
func (v *Viewer) changeStatements() (stmts, shown []db.Statement, err error) {
	key, _, err := v.keyColumns()
	if err != nil {
		return nil, nil, err
	}
	colIndex := map[string]int{}
	for i, name := range v.bound {
		if name != "" && v.grid.readOnlyCols[i] == "" {
			colIndex[name] = i
		}
	}
	for _, k := range key {
		if _, ok := colIndex[k]; !ok {
			return nil, nil, fmt.Errorf("the key column %s is not among the rows read: refresh the table", k)
		}
	}
	// A column the table does not have takes no value: an added or
	// duplicated row may hold one.
	editable := func(col int) bool { return col < len(v.bound) && v.bound[col] != "" && v.grid.readOnlyCols[col] == "" }
	keyValues := func(row int) []any {
		return lists.Map(key, func(k string) any { return v.src.Rows[row][colIndex[k]] })
	}
	edits := v.grid.edits
	// Deletes first, then updates, then inserts: a row deleted and added
	// again with its key, or given a key another row gave up, applies.
	var changes []db.Change
	for _, r := range slices.Sorted(maps.Keys(edits.deleted)) {
		changes = append(changes, db.Change{Kind: db.ChangeDelete, Key: keyValues(r)})
	}
	for _, r := range slices.Sorted(maps.Keys(edits.updates)) {
		if edits.deleted[r] || len(edits.updates[r]) == 0 {
			continue
		}
		values := map[string]any{}
		for col, value := range edits.updates[r] {
			if editable(col) {
				values[v.bound[col]] = value
			}
		}
		if len(values) == 0 {
			continue
		}
		changes = append(changes, db.Change{Kind: db.ChangeUpdate, Key: keyValues(r), Values: values})
	}
	for _, row := range edits.inserted {
		values := map[string]any{}
		for col, value := range row {
			if value != unset && editable(col) {
				values[v.bound[col]] = value
			}
		}
		changes = append(changes, db.Change{Kind: db.ChangeInsert, Values: values})
	}
	target := &db.EditTarget{Dialect: v.dialect(), Schema: v.source.Table.Schema, Table: v.source.Table.Name, Columns: v.columns, Key: key}
	if stmts, err = target.Statements(changes); err != nil {
		return nil, nil, err
	}
	masked := map[string]bool{}
	for col, name := range v.bound {
		if name != "" && v.grid.isMasked(col) {
			masked[name] = true
		}
	}
	if len(masked) == 0 {
		return stmts, stmts, nil
	}
	mask := func(name string, value any) any {
		if value == nil || !masked[name] {
			return value
		}
		return MaskedText
	}
	hidden := lists.Map(changes, func(ch db.Change) db.Change {
		values := make(map[string]any, len(ch.Values))
		for name, value := range ch.Values {
			values[name] = mask(name, value)
		}
		ch.Values = values
		ch.Key = slices.Clone(ch.Key)
		for i, k := range key {
			if i < len(ch.Key) {
				ch.Key[i] = mask(k, ch.Key[i])
			}
		}
		return ch
	})
	if shown, err = target.Statements(hidden); err != nil {
		return nil, nil, err
	}
	return stmts, shown, nil
}

// Review shows the statements of the pending edits before applying them;
// once they are applied and the rows read again, then runs, if set.
func (v *Viewer) Review(then func()) {
	v.afterApply = nil
	if then != nil {
		v.afterApply = func() {
			v.afterRead = then
			v.reload()
		}
	}
	v.reviewChanges()
}

// reviewChanges is Review, keeping what runs after the apply.
func (v *Viewer) reviewChanges() {
	if !v.applying {
		v.grid.commitOpenEdit(&v.src)
	}
	if v.grid.edits.count() == 0 || v.applying {
		return
	}
	if why := v.readOnlyReason(); why != "" {
		v.a.ShowError("These rows cannot be changed", why)
		return
	}
	if why := v.sessionBusy(); why != "" {
		v.a.ShowError("The changes cannot be applied now", why)
		return
	}
	if len(v.grid.edits.deleted) > 0 && v.refs == nil {
		// Read first which tables point at this one: deleting rows they
		// reference fails, or cascades to them.
		v.loadRefs(v.reviewChanges)
		return
	}
	stmts, shown, err := v.changeStatements()
	if err != nil {
		v.a.ShowReport(widgets.ErrorReportOf("Could not prepare the changes", err))
		return
	}
	var previews []string
	sqls := make([]string, len(stmts))
	for i, s := range stmts {
		previews = append(previews, shown[i].Preview())
		sqls[i] = s.SQL
	}
	verdict := safety.ReviewSQL(&v.source.Conn.Config, safety.Analyze(&v.source.Conn.Config, sqls))
	if verdict.Blocked != "" {
		v.a.RecordBlocked(v.source.Conn, verdict.Blocked, strings.Join(previews, "\n"))
		v.a.ShowError("Not allowed", verdict.Blocked)
		return
	}
	verdict.Reasons = append([]string{widgets.OneRowEach}, verdict.Reasons...)
	if _, virtual, _ := v.keyColumns(); virtual {
		verdict.Reasons = append(verdict.Reasons, "Rows are found by a virtual key, which the database does not hold unique: a statement that matches other rows too is rolled back.")
	}
	if len(v.grid.edits.deleted) > 0 {
		for _, r := range v.refs {
			verdict.Reasons = append(verdict.Reasons, fmt.Sprintf("%s.%s points at these rows (%s → %s): the database refuses the delete, or deletes or changes its rows too, as its foreign key says.",
				r.Schema, r.Table, strings.Join(r.Columns, ", "), strings.Join(r.RefColumns, ", ")))
		}
	}
	verdict.ManyRows(&v.source.Conn.Config, db.ExistingRowChanges(stmts), v.a.Settings().ChangeLimit)
	title := fmt.Sprintf("Apply %d change%s to %s?", len(stmts), widgets.Plural(len(stmts)), v.source.Table.Name)
	v.a.AskConfirm(v.source.Conn, verdict, title, "Apply", strings.Join(previews, "\n"), func() { v.apply(stmts, shown) })
}
