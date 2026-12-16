package designer

import (
	"slices"

	"dgopher/internal/db"

	"github.com/egoist/mygo/ui"
)

type columnRow struct {
	id         int
	base       db.ColumnDesign
	name       *ui.Signal[string]
	typ        *ui.Signal[string]
	nullable   *ui.Signal[bool]
	def        *ui.Signal[string]
	primaryKey *ui.Signal[bool]
	autoInc    *ui.Signal[bool]
	comment    *ui.Signal[string]
}

func (r *columnRow) design() db.ColumnDesign {
	out := r.base
	out.Name = r.name.Get()
	out.Type = r.typ.Get()
	out.Nullable = r.nullable.Get()
	out.Default = r.def.Get()
	out.PrimaryKey = r.primaryKey.Get()
	out.AutoIncrement = r.autoInc.Get()
	out.Comment = r.comment.Get()
	return out
}

type indexRow struct {
	id      int
	base    db.IndexDesign
	name    *ui.Signal[string]
	columns *ui.Signal[[]string]
	unique  *ui.Signal[bool]
}

func (r *indexRow) design() db.IndexDesign {
	out := r.base
	if out.Read {
		out.Columns = nonEmpty(out.Columns)
		return out
	}
	out.Name = r.name.Get()
	out.Columns = nonEmpty(r.columns.Get())
	out.Unique = r.unique.Get()
	return out
}

type fkRow struct {
	id         int
	base       db.ForeignKeyDesign
	name       *ui.Signal[string]
	columns    *ui.Signal[[]string]
	refTable   *ui.Signal[string]
	refColumns *ui.Signal[[]string]
	onDelete   *ui.Signal[string]
	onUpdate   *ui.Signal[string]
}

func (r *fkRow) design() db.ForeignKeyDesign {
	out := r.base
	if out.Read {
		out.Columns = nonEmpty(out.Columns)
		out.RefColumns = nonEmpty(out.RefColumns)
		return out
	}
	out.Name = r.name.Get()
	out.Columns = nonEmpty(r.columns.Get())
	out.RefTable = r.refTable.Get()
	out.RefColumns = nonEmpty(r.refColumns.Get())
	out.OnDelete = actionOf(r.onDelete.Get())
	out.OnUpdate = actionOf(r.onUpdate.Get())
	return out
}

type checkRow struct {
	id         int
	base       db.CheckDesign
	name       *ui.Signal[string]
	expression *ui.Signal[string]
}

func (r *checkRow) design() db.CheckDesign {
	out := r.base
	if out.Read {
		return out
	}
	out.Name = r.name.Get()
	out.Expression = r.expression.Get()
	return out
}

func (d *Designer) newColumnRow(c db.ColumnDesign) *columnRow {
	d.nextID++
	return &columnRow{
		id:         d.nextID,
		base:       c,
		name:       ui.NewSignal(c.Name),
		typ:        ui.NewSignal(c.Type),
		nullable:   ui.NewSignal(c.Nullable),
		def:        ui.NewSignal(c.Default),
		primaryKey: ui.NewSignal(c.PrimaryKey),
		autoInc:    ui.NewSignal(c.AutoIncrement),
		comment:    ui.NewSignal(c.Comment),
	}
}

func (d *Designer) newIndexRow(ix db.IndexDesign) *indexRow {
	d.nextID++
	ix.Columns = nonEmpty(ix.Columns)
	return &indexRow{
		id:      d.nextID,
		base:    ix,
		name:    ui.NewSignal(ix.Name),
		columns: ui.NewSignalFunc(slices.Clone(ix.Columns), slices.Equal),
		unique:  ui.NewSignal(ix.Unique),
	}
}

func (d *Designer) newFKRow(fk db.ForeignKeyDesign) *fkRow {
	d.nextID++
	fk.Columns = nonEmpty(fk.Columns)
	fk.RefColumns = nonEmpty(fk.RefColumns)
	return &fkRow{
		id:         d.nextID,
		base:       fk,
		name:       ui.NewSignal(fk.Name),
		columns:    ui.NewSignalFunc(slices.Clone(fk.Columns), slices.Equal),
		refTable:   ui.NewSignal(fk.RefTable),
		refColumns: ui.NewSignalFunc(slices.Clone(fk.RefColumns), slices.Equal),
		onDelete:   ui.NewSignal(actionLabel(fk.OnDelete)),
		onUpdate:   ui.NewSignal(actionLabel(fk.OnUpdate)),
	}
}

func (d *Designer) newCheckRow(ch db.CheckDesign) *checkRow {
	d.nextID++
	return &checkRow{
		id:         d.nextID,
		base:       ch,
		name:       ui.NewSignal(ch.Name),
		expression: ui.NewSignal(ch.Expression),
	}
}

func (d *Designer) load(start db.TableDesign) {
	d.name.Set(start.Name)
	d.comment.Set(start.Comment)
	cols := make([]*columnRow, len(start.Columns))
	for i, c := range start.Columns {
		cols[i] = d.newColumnRow(c)
	}
	d.cols.Set(cols)
	indexes := make([]*indexRow, len(start.Indexes))
	for i, ix := range start.Indexes {
		indexes[i] = d.newIndexRow(ix)
	}
	d.indexes.Set(indexes)
	fks := make([]*fkRow, len(start.ForeignKeys))
	for i, fk := range start.ForeignKeys {
		fks[i] = d.newFKRow(fk)
	}
	d.fks.Set(fks)
	chks := make([]*checkRow, len(start.Checks))
	for i, ch := range start.Checks {
		chks[i] = d.newCheckRow(ch)
	}
	d.chks.Set(chks)
}

func (d *Designer) design() db.TableDesign {
	out := d.base
	out.Name = d.name.Get()
	out.Comment = d.comment.Get()
	if rows := d.cols.Get(); len(rows) > 0 {
		out.Columns = make([]db.ColumnDesign, len(rows))
		for i, r := range rows {
			out.Columns[i] = r.design()
		}
	}
	if rows := d.indexes.Get(); len(rows) > 0 {
		out.Indexes = make([]db.IndexDesign, len(rows))
		for i, r := range rows {
			out.Indexes[i] = r.design()
		}
	}
	if rows := d.fks.Get(); len(rows) > 0 {
		out.ForeignKeys = make([]db.ForeignKeyDesign, len(rows))
		for i, r := range rows {
			out.ForeignKeys[i] = r.design()
		}
	}
	if rows := d.chks.Get(); len(rows) > 0 {
		out.Checks = make([]db.CheckDesign, len(rows))
		for i, r := range rows {
			out.Checks[i] = r.design()
		}
	}
	return out
}

func nonEmpty[T any](v []T) []T {
	if len(v) == 0 {
		return nil
	}
	return slices.Clone(v)
}

func appendRow[T any](sig *ui.Signal[[]T], item T) {
	sig.Set(append(slices.Clone(sig.Peek()), item))
}

func deleteRow[T comparable](sig *ui.Signal[[]T], target T) {
	cur := sig.Peek()
	i := slices.Index(cur, target)
	if i < 0 {
		return
	}
	sig.Set(slices.Delete(slices.Clone(cur), i, i+1))
}
