package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/datagen"
	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/safety"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

const (
	// fillLimit is how many rows one fill makes at most.
	fillLimit = 1_000_000
	// referenceLimit is how many values of a column referred to a fill
	// chooses from.
	referenceLimit  = 10_000
	fillPreviewRows = 5
)

// fillDialog fills a table with generated rows.
type fillDialog struct {
	open     *ui.Signal[bool]
	conn     *connection.Conn
	database string
	obj      db.Object

	count   *ui.Signal[string] // the rows to make, as typed
	cols    []fillColumn
	colsVer *ui.Signal[uint64]
	loading *ui.Signal[bool]
	// run marks this fill's unique text, apart from earlier fills'.
	run  string
	seed *ui.Signal[uint64] // the sample's

	running *ui.Signal[bool]
	cancel  context.CancelFunc
	done    *ui.Signal[int64]
	err     *ui.Signal[string]
	dismiss widgets.DismissGuard
}

func (x *fillDialog) keepAlive() bool { return x.running.Get() }

// inputs are what the user set in the dialog (DismissGuard): the count,
// and how each column's values are made.
func (x *fillDialog) inputs() any {
	type column struct{ kind, from, to, values, nulls string }
	cols := make([]column, len(x.cols))
	for i, fc := range x.cols {
		cols[i] = column{fc.kind.Peek(), fc.from.Peek(), fc.to.Peek(), fc.values.Peek(), fc.nulls.Peek()}
	}
	return struct {
		count string
		cols  []column
	}{x.count.Peek(), cols}
}

// fillColumn is a column of the table and how its values are made.
type fillColumn struct {
	col       db.Column
	canonical string
	gen       datagen.Generator
	kind      *ui.Signal[string] // the generator's kind, as its select shows it
	from      *ui.Signal[string] // range/sequence start
	to        *ui.Signal[string] // range end
	values    *ui.Signal[string] // OneOf's choices, as typed, one per comma
	nulls     *ui.Signal[string] // the share of NULLs, in percent, as typed
	refTo     string             // the table and column a foreign key refers to
	// suggested is values as suggested: while it is, the choices are
	// gen.Values as they are, commas in them included.
	suggested string
	unique    bool   // the column's values must differ
	note      string // why the generator suggested may still fail
}

func (a *App) openFill(cn *connection.Conn, database string, obj db.Object) {
	if cn.Config.ReadOnly {
		a.ShowError("No rows generated", cn.Config.Name+" is read-only.")
		return
	}
	x := &fillDialog{
		open:     ui.NewSignal(true),
		conn:     cn,
		database: database,
		obj:      obj,
		count:    ui.NewSignal("100"),
		colsVer:  ui.NewSignal[uint64](0),
		loading:  ui.NewSignal(true),
		run:      fillRunMark(),
		seed:     ui.NewSignal(rand.Uint64()),
		running:  ui.NewSignal(false),
		done:     ui.NewSignal[int64](0),
		err:      ui.NewSignal(""),
	}
	a.dialogSlots.filling.Set(x)
	poolOf := cn.PoolFor(database)
	cfg := cn.Config
	engine := cfg.Engine
	// The values the fill reads of the tables' rows are audited: they are
	// the user's data, though no statement text comes back from the read.
	record := func(detail string, rows int64, took time.Duration, err error) {
		a.Record(&cfg, audit.Event{Kind: audit.KindStatement, Database: database, Detail: detail, Rows: rows,
			DurationMS: took.Milliseconds(), Err: err})
	}
	host.BackgroundResetOnPanic(a, func() { x.loading.Set(false) }, func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		cols, err := readFillColumns(ctx, poolOf, engine, obj, record)
		return func() {
			untouched := !x.dismiss.Edited(x.inputs())
			x.loading.Set(false)
			if err != nil {
				x.err.Set(err.Error())
				return
			}
			x.cols = cols
			x.colsVer.Set(x.colsVer.Peek() + 1)
			if untouched {
				x.dismiss.Used() // the columns read are the dialog's, not the user's
			}
		}
	})
}

// fillRunMark is a short text unique to a fill, as far as matters.
func fillRunMark() string {
	const letters = "abcdefghijkmnpqrstuvwxyz23456789"
	b := make([]byte, 4)
	for i := range b {
		b[i] = letters[rand.IntN(len(letters))]
	}
	return string(b)
}

// readFillColumns reads a table's columns with what suggests their
// generators: keys, unique indexes, enums, foreign keys and the values
// they may take, where new keys start. record tells each read of a table's
// rows: what it read, the rows it got, and how it went.
func readFillColumns(ctx context.Context, poolOf func(context.Context) (*db.DB, error), engine db.Engine, obj db.Object,
	record func(detail string, rows int64, took time.Duration, err error)) ([]fillColumn, error) {
	d, err := poolOf(ctx)
	if err != nil {
		return nil, err
	}
	q := d.Catalog()
	cols, err := d.Dialect.Columns(ctx, q, obj.Schema, obj.Name)
	if err != nil {
		return nil, err
	}
	indexes, err := d.Dialect.Indexes(ctx, q, obj.Schema, obj.Name)
	if err != nil {
		return nil, err
	}
	fks, err := d.Dialect.ForeignKeys(ctx, q, obj.Schema, obj.Name)
	if err != nil {
		return nil, err
	}
	var keys []string
	for _, c := range cols {
		if c.PrimaryKey {
			keys = append(keys, c.Name)
		}
	}
	// A key of several columns is unique where any of them is: each one
	// continues from its highest.
	unique := func(name string) bool {
		return slices.Contains(keys, name) || slices.ContainsFunc(indexes, func(ix db.Index) bool {
			return ix.Unique && len(ix.Columns) == 1 && ix.Columns[0] == name
		})
	}
	inSeveral := func(name string) bool {
		return len(keys) > 1 && slices.Contains(keys, name) || slices.ContainsFunc(indexes, func(ix db.Index) bool {
			return ix.Unique && len(ix.Columns) > 1 && slices.Contains(ix.Columns, name)
		})
	}
	now := time.Now()
	out := make([]fillColumn, len(cols))
	for i, c := range cols {
		fc := fillColumn{col: c, canonical: db.CanonicalType(engine, c.Type)}
		enum, err := db.EnumValues(ctx, d, c.Type)
		if err != nil {
			return nil, err
		}
		fk := slices.IndexFunc(fks, func(fk db.ForeignKey) bool { return len(fk.Columns) == 1 && fk.Columns[0] == c.Name })
		partOfFK := slices.ContainsFunc(fks, func(fk db.ForeignKey) bool { return len(fk.Columns) > 1 && slices.Contains(fk.Columns, c.Name) })
		fc.unique = unique(c.Name)
		fc.gen = datagen.Suggest(datagen.Column{Name: c.Name, Type: c.Type, Canonical: fc.canonical, Nullable: c.Nullable,
			AutoIncrement: c.AutoIncrement, Generated: c.Generated, PartOfForeignKey: partOfFK, Unique: fc.unique, Enum: enum, References: fk >= 0}, now)
		k := fc.gen.Kind
		switch {
		case partOfFK:
			fc.note = "Part of a foreign key of several columns, whose values together must be another table's."
		case inSeveral(c.Name) && k != datagen.Sequence && k != datagen.UUID && !(fc.gen.Unique && k.Textual()):
			fc.note = "Part of a key of several columns: a combination made twice stops the fill."
		}
		switch fc.gen.Kind {
		case datagen.Reference:
			ref := fks[fk]
			schema := cmp.Or(ref.RefSchema, obj.Schema)
			fc.refTo = ref.RefTable + "." + ref.RefColumns[0]
			start := time.Now()
			fc.gen.Values, err = db.DistinctValues(ctx, d, schema, ref.RefTable, db.Column{Name: ref.RefColumns[0], Type: c.Type}, referenceLimit)
			record("read the values of "+fc.refTo+" to fill "+obj.Name, int64(len(fc.gen.Values)), time.Since(start), err)
			if err != nil {
				return nil, err
			}
			if len(fc.gen.Values) == 0 && c.Nullable {
				fc.gen.Kind = datagen.Null
			}
		case datagen.Sequence:
			start := time.Now()
			next, err := db.NextNumber(ctx, d, obj.Schema, obj.Name, c.Name)
			record("read the highest "+obj.Name+"."+c.Name+" to continue its keys", -1, time.Since(start), err)
			if err != nil {
				return nil, err
			}
			fc.gen.From = strconv.FormatInt(next, 10)
		}
		fc.kind = ui.NewSignal(fc.gen.Kind.Label())
		fc.from = ui.NewSignal(fc.gen.From)
		fc.to = ui.NewSignal(fc.gen.To)
		vals := strings.Join(fc.gen.Values, ", ")
		fc.values = ui.NewSignal(vals)
		fc.suggested = vals
		fc.nulls = ui.NewSignal("0")
		out[i] = fc
	}
	return out, nil
}

// generator is the column's generator as the dialog now says.
func (fc *fillColumn) generator() (datagen.Generator, error) {
	g := fc.gen
	kind := fc.kind.Peek()
	for _, k := range datagen.Kinds {
		if k.Label() == kind {
			g.Kind = k
		}
	}
	g.From = fc.from.Peek()
	g.To = fc.to.Peek()
	values := fc.values.Peek()
	if g.Kind == datagen.OneOf && values != fc.suggested {
		g.Values = nil
		for _, v := range strings.Split(values, ",") {
			if v = strings.TrimSpace(v); v != "" {
				g.Values = append(g.Values, v)
			}
		}
	}
	if fc.col.Nullable && g.Kind != datagen.Default && g.Kind != datagen.Null {
		n, err := strconv.Atoi(strings.TrimSpace(fc.nulls.Peek()))
		if err != nil {
			return g, errors.New("the share of NULLs is a whole percentage")
		}
		g.NullPercent = n
	}
	return g, nil
}

// fillPlan is what a fill makes: the columns it fills, their types as
// the values are written, and how their values are made.
type fillPlan struct {
	cols      []db.Column
	canonical []string
	values    []datagen.Values
}

func (x *fillDialog) plan() (fillPlan, error) {
	var p fillPlan
	for i := range x.cols {
		fc := &x.cols[i]
		g, err := fc.generator()
		if err != nil {
			return p, fmt.Errorf("%s: %w", fc.col.Name, err)
		}
		if g.Kind == datagen.Default {
			if c := fc.col; !c.Nullable && !c.HasDefault && !c.AutoIncrement {
				return p, fmt.Errorf("%s: it has no default and takes no NULL: choose how its values are made", c.Name)
			}
			continue
		}
		values, err := g.Prepare(x.run)
		if err != nil {
			return p, fmt.Errorf("%s: %w", fc.col.Name, err)
		}
		p.cols = append(p.cols, fc.col)
		p.canonical = append(p.canonical, fc.canonical)
		p.values = append(p.values, values)
	}
	if len(p.cols) == 0 {
		return p, errors.New("every column is left to its default: choose one to generate")
	}
	return p, nil
}

// rows makes the rows from..to (excluded) of a plan, as an INSERT into an
// engine takes them.
func (p fillPlan) rows(r *rand.Rand, e db.Engine, from, to int) [][]any {
	out := make([][]any, 0, to-from)
	for i := from; i < to; i++ {
		row := make([]any, len(p.cols))
		for j, values := range p.values {
			v := values(r, i)
			if s, ok := v.(string); ok && p.canonical[j] == "BLOB" {
				// Words made for a column of bytes go as their bytes: as
				// text, Oracle reads a RAW's or a BLOB's hex digits.
				v = []byte(s)
			}
			row[j] = db.InsertValue(e, v, p.canonical[j])
		}
		out = append(out, row)
	}
	return out
}

func (x *fillDialog) rowCount() (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(x.count.Peek()))
	if err != nil || n < 1 || n > fillLimit {
		return 0, fmt.Errorf("make from 1 to %s rows", widgets.HumanCount(fillLimit))
	}
	return n, nil
}

// startFill fills the table, once the policy agrees.
func (a *App) startFill(x *fillDialog) {
	n, err := x.rowCount()
	if err == nil {
		_, err = x.plan()
	}
	if err != nil {
		x.err.Set(err.Error())
		return
	}
	cn := x.conn
	if cn.DB() == nil {
		x.err.Set(cn.Config.Name + " is not connected.")
		return
	}
	insert := "INSERT INTO " + db.QualifiedName(cn.DB().Dialect, x.obj.Schema, x.obj.Name) + " …"
	v := safety.ReviewSQL(&cn.Config, safety.Analyze(&cn.Config, []string{insert}))
	if v.Blocked != "" {
		a.RecordBlocked(cn, v.Blocked, insert)
		x.err.Set(v.Blocked)
		return
	}
	if v.Confirm {
		a.AskConfirm(cn, v, fmt.Sprintf("Add %s generated rows to %s?", widgets.HumanCount(int64(n)), x.obj.Name), "Add Rows", insert, func() { a.runFill(x) })
		return
	}
	a.runFill(x)
}

func (a *App) runFill(x *fillDialog) {
	n, err := x.rowCount()
	var p fillPlan
	if err == nil {
		p, err = x.plan()
	}
	if err != nil {
		x.err.Set(err.Error())
		return
	}
	cn, obj := x.conn, x.obj
	if a.dialogSlots.filling.Peek() != x {
		return // closed while the fill was being confirmed
	}
	if cn.DB() == nil {
		x.err.Set(cn.Config.Name + " is not connected.")
		return
	}
	target := &db.EditTarget{Dialect: cn.DB().Dialect, Schema: obj.Schema, Table: obj.Name, Columns: p.cols}
	ctx, cancel := context.WithCancel(context.Background())
	x.running.Set(true)
	x.cancel = cancel
	x.done.Set(0)
	x.err.Set("")
	x.dismiss.Used()
	pool, cfg, database := cn.DB(), cn.Config, x.database
	started := time.Now()
	job := fmt.Sprintf("Adding %s generated rows to %s on %s: %s", widgets.HumanCount(int64(n)), obj.Name, cfg.Name, writeStopLoss(cfg.Engine, false))
	stopped := func() {
		x.running.Set(false)
		x.cancel = nil
		x.err.Set("Generating rows stopped on an internal error.")
	}
	host.RunJob(a, cn, job, cancel, stopped, func() func() {
		defer cancel()
		r := rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64()))
		plan := db.WritePlan{Engine: cfg.Engine, Target: target, Columns: p.cols, Verb: "added",
			Progress: func(done int64) { a.Post(func() { x.done.Set(done) }) }}
		written, err := writeRows(ctx, a, pool, cfg, database, plan, func(ctx context.Context, batch int, emit func([][]any) error) error {
			for from := 0; from < n; from += batch {
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := emit(p.rows(r, cfg.Engine, from, min(from+batch, n))); err != nil {
					return err
				}
			}
			return nil
		})
		ev := audit.Event{Kind: audit.KindImport, Database: database, Rows: written,
			Statement: "INSERT INTO " + obj.Name, Detail: fmt.Sprintf("%d generated rows", n), Err: err}
		a.Record(&cfg, ev)
		return func() {
			x.running.Set(false)
			x.cancel = nil
			if err != nil {
				x.err.Set(err.Error())
				a.Notify(host.Notice{Started: started, Title: "Generating rows failed", Body: obj.Name + " · " + host.NoticeError(err.Error())})
				return
			}
			x.dismiss.AllowClose()
			x.open.Set(false)
			text := fmt.Sprintf("Added %s generated rows to %s", widgets.HumanCount(written), obj.Name)
			a.Toast(text, "", nil)
			a.Notify(host.Notice{Started: started, Title: "Rows generated", Body: text})
			a.reloadTableTabs(cn, obj.Schema, obj.Name)
		}
	})
}

// fillKindLabels are the labels of datagen.Kinds, in order.
var fillKindLabels = lists.Map(datagen.Kinds, datagen.Kind.Label)
