package dataview

import (
	"context"
	"slices"
	"strings"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/sqltext"
)

// bindTable wires what needs the rows' table: its row colors, its SQL
// and the rows that refer to its rows.
func (v *Viewer) bindTable() {
	cn := v.source.Conn
	v.grid.referencesOf = v.referencingRows
	v.grid.hasRefPreview, v.grid.fillRefPreview = v.refKeyColumn, v.refPreviewCard
	v.grid.fillHeaderCard = v.headerColumnCard
	v.grid.colorRules = rowColorRules(cn.Project, v.historyKey())
	v.grid.colorsChanged = func(rules []colorRule) { saveRowColors(cn.Project, v.historyKey(), rules) }
	v.grid.SQLOpts = SQLOptionsFor(cn, v.source.Table.Schema, v.source.Table.Name)
}

// BindTable gives a query's rows the table they were found to be read
// from, with its columns and foreign keys, for them to edit as the
// table's, with its table tab's filters, row colors and virtual key.
func (v *Viewer) BindTable(obj db.Object, cols []db.Column, fks []db.ForeignKey) {
	v.source.Table, v.source.ReadOnly = &obj, ""
	v.bindTable()
	v.SetColumns(cols, fks)
}

// SetColumns gives the Viewer the table's columns and foreign keys once
// they are read.
func (v *Viewer) SetColumns(cols []db.Column, fks []db.ForeignKey) {
	v.columns, v.fks = cols, fks
	v.bindColumns()
	v.bump()
}

// bindColumns finds the table's column each column of the rows holds, and
// the key's columns among them. A query's column binds only when its
// statement reads a column as it is, by its name or a *: one computed,
// renamed, or whose name another shares, cannot be edited.
func (v *Viewer) bindColumns() {
	v.bound, v.keyMissing = make([]string, len(v.src.Cols)), ""
	v.grid.keyCols, v.grid.readOnlyCols = map[int]bool{}, nil
	if v.columns == nil {
		return
	}
	names := map[string]int{}
	for _, c := range v.src.Cols {
		names[c.Name]++
	}
	var items []sqltext.SelectItem
	star := false
	if v.source.Wrap {
		items, _ = sqltext.SelectItems(v.source.Statement, db.LexDialect(v.source.Conn.Config.Engine))
		star = slices.ContainsFunc(items, func(it sqltext.SelectItem) bool { return it.Star })
	}
	for i, c := range v.src.Cols {
		why := ""
		switch it := v.selectItem(items, star, i); {
		case names[c.Name] > 1:
			why = "Another column of the result is also named " + c.Name + "."
		case !v.source.Wrap || it == nil && star:
			v.bound[i] = v.tableColumn(c.Name)
		case it == nil || it.Column == "":
			why = c.Name + " is computed by the statement."
		case !strings.EqualFold(it.Column, it.Name):
			why = c.Name + " is renamed from " + it.Column + "."
		default:
			v.bound[i] = v.tableColumn(it.Column)
		}
		if why == "" && v.bound[i] == "" {
			why = c.Name + " is not a column of " + v.source.Table.Name + "."
		}
		if why != "" && v.source.Wrap {
			if v.grid.readOnlyCols == nil {
				v.grid.readOnlyCols = map[int]string{}
			}
			v.grid.readOnlyCols[i] = why
		}
	}
	key, _, err := v.keyColumns()
	if err != nil {
		return
	}
	for i, name := range v.bound {
		if slices.Contains(key, name) {
			v.grid.keyCols[i] = true
		}
	}
	for _, k := range key {
		if v.source.Wrap && !slices.Contains(v.bound, k) {
			v.keyMissing = "The key column " + k + " is not among the result's columns."
			return
		}
	}
}

// selectItem is the item of the statement's list column i of the rows
// comes from: by place when no * moves the places, else the item named
// as the column; nil for a column a * gives, or none found.
func (v *Viewer) selectItem(items []sqltext.SelectItem, star bool, i int) *sqltext.SelectItem {
	if !star && len(items) == len(v.src.Cols) {
		return &items[i]
	}
	for j := range items {
		if !items[j].Star && strings.EqualFold(items[j].Name, v.src.Cols[i].Name) {
			return &items[j]
		}
	}
	return nil
}

// tableColumn is the table's column named name: by its exact name, else
// the one alone to match it but for case, as unquoted names do.
func (v *Viewer) tableColumn(name string) string {
	found := ""
	for _, c := range v.columns {
		if c.Name == name {
			return c.Name
		}
	}
	for _, c := range v.columns {
		if strings.EqualFold(c.Name, name) {
			if found != "" {
				return ""
			}
			found = c.Name
		}
	}
	return found
}

// columnInfo is a column of the rows as the value editor needs it: with
// the type the table's catalog gives, where the column is the table's.
func (v *Viewer) columnInfo(col int) columnInfo {
	info := columnInfo{Type: v.src.Cols[col].Type, Engine: v.source.Conn.Config.Engine}
	if name := v.tableName(col); col < len(v.bound) && v.bound[col] != "" {
		if i := slices.IndexFunc(v.columns, func(c db.Column) bool { return c.Name == name }); i >= 0 {
			info.Type = v.columns[i].Type
		}
	}
	return info
}

// enumValues reads the values a column's enum type may hold, none for
// another type.
func (v *Viewer) enumValues(col int, then func([]string)) {
	typ := v.columnInfo(col).Type
	poolOf := v.source.Conn.PoolFor(v.source.Database)
	v.a.Background(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var values []string
		if d, err := poolOf(ctx); err == nil {
			values, _ = db.EnumValues(ctx, d, typ) // without them, the text editor stays
		}
		return func() {
			if v.released {
				return
			}
			then(values)
		}
	})
}
