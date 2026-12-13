package querybuilder

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/widgets"
)

// The aggregates a column of a built query takes, as its select lists
// them; noAggregate, shown for "", is none.
var aggregates = []string{noAggregate, "count", "count distinct", "sum", "avg", "min", "max"}

const noAggregate = "no aggregate"

// qbTable is a table of a built query, and how it joins the tables
// before it.
type qbTable struct {
	schema, name, alias string
	cols                []db.Column
	fks                 []db.ForeignKey
	refs                []db.Reference
	loading             bool
	err                 string
	fkErr               string // a failed read of its foreign keys, either way
	chosen              []bool // its columns chosen, as cols
	left                int    // 1 for a LEFT JOIN, else an inner one
	on                  []qbOn
}

// qbOn is a condition of a join: a column of the table equal to one of a
// table before it, as alias.column.
type qbOn struct {
	column, other string
}

// qbColumn is a column of the query's result: a table's column, as
// alias.column, and its aggregate.
type qbColumn struct {
	label string
	agg   string
}

type qbSort struct {
	label string
	desc  int // 1 for descending
}

// qbCandidate is a table a query may join, and how.
type qbCandidate struct {
	label        string
	schema, name string
	on           []qbOn // nil for a table no key relates: its join is chosen
}

// aliasFor names a table in the query: its name, numbered when another
// is named so.
func (b *Dialog) aliasFor(name string) string {
	alias := name
	for n := 2; slices.ContainsFunc(b.tables, func(t *qbTable) bool { return t.alias == alias }); n++ {
		alias = name + strconv.Itoa(n)
	}
	return alias
}

// labels are the columns of the tables before t, as alias.column; of
// every table for nil.
func (b *Dialog) labels(t *qbTable) []string {
	var out []string
	for _, o := range b.tables {
		if o == t {
			break
		}
		for _, c := range o.cols {
			out = append(out, o.alias+"."+c.Name)
		}
	}
	return out
}

// candidates are the tables the query may join: those the tables chosen
// refer to by a foreign key, or that refer to them; then any of the
// first table's schema, joined as chosen.
func (b *Dialog) candidates() []qbCandidate {
	var out []qbCandidate
	for _, t := range b.tables {
		for _, fk := range t.fks {
			schema := cmp.Or(fk.RefSchema, t.schema)
			c := qbCandidate{label: fmt.Sprintf("%s, which %s.%s refers to", fk.RefTable, t.alias, strings.Join(fk.Columns, ", ")), schema: schema, name: fk.RefTable}
			for i, col := range fk.Columns {
				if i < len(fk.RefColumns) {
					c.on = append(c.on, qbOn{column: fk.RefColumns[i], other: t.alias + "." + col})
				}
			}
			out = append(out, c)
		}
		for _, ref := range t.refs {
			c := qbCandidate{label: fmt.Sprintf("%s, whose %s refers to %s", ref.Table, strings.Join(ref.Columns, ", "), t.alias), schema: ref.Schema, name: ref.Table}
			for i, col := range ref.Columns {
				if i < len(ref.RefColumns) {
					c.on = append(c.on, qbOn{column: col, other: t.alias + "." + ref.RefColumns[i]})
				}
			}
			out = append(out, c)
		}
	}
	for _, o := range b.schemaTables {
		out = append(out, qbCandidate{label: o.Name + ", joined as chosen", schema: o.Schema, name: o.Name})
	}
	return out
}

// find is the table and the column a label, alias.column, names; by the
// labels the tables give, as an alias or a column may hold a dot.
func (b *Dialog) find(label string) (*qbTable, string, bool) {
	for _, t := range b.tables {
		for _, c := range t.cols {
			if t.alias+"."+c.Name == label {
				return t, c.Name, true
			}
		}
	}
	return nil, "", false
}

// expr writes a column, alias.column, as SQL.
func (b *Dialog) expr(label string) (string, bool) {
	t, column, ok := b.find(label)
	if !ok || b.conn.DB() == nil {
		return "", false
	}
	d := b.conn.DB().Dialect
	return d.Quote(t.alias) + "." + d.Quote(column), true
}

// qbOutput is a column of the result as SQL, with the name it gets, ""
// when it keeps the column's.
type qbOutput struct {
	expr, name string
	aggregate  bool
}

// outputs are the result's columns as SQL, each named apart: an
// aggregate as agg_column, a name two of them share with the alias of
// its table before it, and a number after should that be taken too.
func (b *Dialog) outputs() ([]qbOutput, error) {
	out := make([]qbOutput, len(b.columns))
	names := make([]string, len(b.columns))
	count := map[string]int{}
	for i, col := range b.columns {
		_, column, _ := b.find(col.label)
		e, ok := b.expr(col.label)
		if !ok {
			return nil, fmt.Errorf("%s is no column of the tables chosen", col.label)
		}
		names[i] = column
		switch col.agg {
		case "":
		case "count distinct":
			e, names[i] = "COUNT(DISTINCT "+e+")", "distinct_"+column
		default:
			e, names[i] = strings.ToUpper(col.agg)+"("+e+")", col.agg+"_"+column
		}
		out[i] = qbOutput{expr: e, aggregate: col.agg != ""}
		count[names[i]]++
	}
	taken := map[string]bool{}
	for i, col := range b.columns {
		name := names[i]
		if count[name] > 1 {
			t, _, _ := b.find(col.label)
			name = t.alias + "_" + name
		}
		for n, base := 2, name; taken[name]; n++ {
			name = fmt.Sprint(base, "_", n)
		}
		taken[name] = true
		if name != names[i] || out[i].aggregate {
			out[i].name = name
		}
	}
	return out, nil
}

// sql writes the query as the choices make it.
func (b *Dialog) sql() (string, error) {
	if b.conn.DB() == nil {
		return "", errors.New(b.conn.Config.Name + " is not connected")
	}
	d, e := b.conn.DB().Dialect, b.conn.Config.Engine
	if len(b.tables) == 0 {
		return "", errors.New("choose a table")
	}
	var sb strings.Builder
	sb.WriteString("SELECT ")
	if b.distinct {
		sb.WriteString("DISTINCT ")
	}
	var outs, groups []string
	aggregated := false
	cols, err := b.outputs()
	if err != nil {
		return "", err
	}
	for _, o := range cols {
		expr := o.expr
		if o.aggregate {
			aggregated = true
		} else {
			groups = append(groups, o.expr)
		}
		if o.name != "" {
			expr += " AS " + d.Quote(o.name)
		}
		outs = append(outs, expr)
	}
	if len(outs) == 0 {
		outs = []string{"*"}
	}
	sb.WriteString(strings.Join(outs, ",\n       "))
	for i, t := range b.tables {
		table := db.QualifiedName(d, t.schema, t.name) + " AS " + d.Quote(t.alias)
		if i == 0 {
			sb.WriteString("\nFROM " + table)
			continue
		}
		if len(t.on) == 0 {
			return "", fmt.Errorf("choose how %s joins the tables before it", t.alias)
		}
		var on []string
		for _, o := range t.on {
			mine, ok1 := b.expr(t.alias + "." + o.column)
			other, ok2 := b.expr(o.other)
			if !ok1 || !ok2 {
				return "", fmt.Errorf("choose the columns %s joins on", t.alias)
			}
			on = append(on, mine+" = "+other)
		}
		join := "\nJOIN "
		if t.left == 1 {
			join = "\nLEFT JOIN "
		}
		sb.WriteString(join + table + " ON " + strings.Join(on, " AND "))
	}
	if len(b.conds) > 0 {
		where, err := dataview.CondsSQL(e, b.any == 1, b.conds, b.expr)
		if err != nil {
			return "", err
		}
		sb.WriteString("\nWHERE " + where)
	}
	if aggregated && len(groups) > 0 {
		sb.WriteString("\nGROUP BY " + strings.Join(groups, ", "))
	}
	if len(b.sorts) > 0 {
		var order []string
		for _, s := range b.sorts {
			expr, err := b.sortExpr(s.label)
			if err != nil {
				return "", err
			}
			if s.desc == 1 {
				expr += " DESC"
			}
			order = append(order, expr)
		}
		sb.WriteString("\nORDER BY " + strings.Join(order, ", "))
	}
	if limit := strings.TrimSpace(b.limit); limit != "" {
		n, err := strconv.Atoi(limit)
		if err != nil || n < 1 {
			return "", errors.New("the limit is a number of rows, 1 or more")
		}
		return db.LimitSQL(e, sb.String(), "\n", n), nil
	}
	return sb.String(), nil
}

// sortChoices are what the rows may be sorted by: the result's columns,
// one named by its name, else every column of the tables.
func (b *Dialog) sortChoices() []string {
	if len(b.columns) == 0 {
		return b.labels(nil)
	}
	cols, err := b.outputs()
	if err != nil {
		return nil
	}
	out := make([]string, len(b.columns))
	for i, col := range b.columns {
		out[i] = col.label
		if cols[i].name != "" {
			out[i] = cols[i].name
		}
	}
	return out
}

// sortExpr writes what the rows are sorted by: a column named in the
// result by its name, else as alias.column.
func (b *Dialog) sortExpr(choice string) (string, error) {
	cols, err := b.outputs()
	if err != nil {
		return "", err
	}
	for i, col := range b.columns {
		if cols[i].name != "" && cols[i].name == choice {
			return b.conn.DB().Dialect.Quote(cols[i].name), nil
		}
		if cols[i].name == "" && col.label == choice {
			return cols[i].expr, nil
		}
	}
	if expr, ok := b.expr(choice); ok && len(b.columns) == 0 {
		return expr, nil
	}
	return "", fmt.Errorf("the rows are sorted by %s, which the query does not have", choice)
}

// pruneSorts drops the orders by what the result no longer has, as a
// column taken out, or renamed by its aggregate.
func (b *Dialog) pruneSorts(choices []string) {
	if slices.ContainsFunc(b.tables, func(t *qbTable) bool { return t.loading }) {
		return
	}
	widgets.DeleteRowsFunc(&b.sorts, &b.sortKeys, func(s qbSort) bool { return !slices.Contains(choices, s.label) })
}

// setChosen adds a table's column to the result, or takes it out.
func (b *Dialog) setChosen(label string, on bool) {
	i := slices.IndexFunc(b.columns, func(c qbColumn) bool { return c.label == label })
	switch {
	case on && i < 0:
		widgets.AppendRow(&b.columns, &b.colKeys, qbColumn{label: label})
	case !on && i >= 0:
		widgets.DeleteRow(&b.columns, &b.colKeys, i)
	}
}

// addCond adds a condition on the rows.
func (b *Dialog) addCond(c dataview.FilterCond) {
	widgets.AppendRow(&b.conds, &b.condKeys, c)
}

// addSort sorts the rows by one more column.
func (b *Dialog) addSort(s qbSort) {
	widgets.AppendRow(&b.sorts, &b.sortKeys, s)
}

// removeTable takes a table out, and what refers to it: the columns,
// conditions and joins of its alias, and the tables joined only to it.
func (b *Dialog) removeTable(t *qbTable) {
	i := slices.Index(b.tables, t)
	if i <= 0 {
		return
	}
	// Found by their labels while t is still among the tables.
	mine := func(label string) bool {
		owner, _, ok := b.find(label)
		return ok && owner == t
	}
	widgets.DeleteRowsFunc(&b.columns, &b.colKeys, func(c qbColumn) bool { return mine(c.label) })
	widgets.DeleteRowsFunc(&b.conds, &b.condKeys, func(c dataview.FilterCond) bool { return mine(c.Column) })
	widgets.DeleteRowsFunc(&b.sorts, &b.sortKeys, func(s qbSort) bool { return mine(s.label) })
	later := slices.Clone(b.tables[i+1:])
	for _, o := range later {
		o.on = slices.DeleteFunc(o.on, func(on qbOn) bool { return mine(on.other) })
	}
	b.tables = slices.Delete(b.tables, i, i+1)
	for _, o := range later {
		if len(o.on) == 0 {
			b.removeTable(o)
		}
	}
}
