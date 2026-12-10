package dataview

import (
	"context"
	"sync/atomic"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// ViewerSource is where a Viewer's rows come from.
type ViewerSource struct {
	// Keys reports whether the rows' tab takes the shortcuts pressed;
	// nil for always.
	Keys     func() bool
	Conn     *connection.Conn
	Database string
	// Statement is the SQL of the rows: "SELECT * FROM <table>" for a table (filters append
	// WHERE / ORDER BY), the statement as run for a query result, with Wrap set (filters wrap
	// it). Args are the values of its parameters, bound again on every read.
	Statement string
	Args      []any
	Wrap      bool
	// Reads is set when the statement only reads: WHERE filter, Count and smart sort work.
	Reads bool
	// Table is the table the rows edit, with its columns once read; nil when the rows are not
	// one table's, and ReadOnly then says why.
	Table    *db.Object
	ReadOnly string
	// Session is the session to read and apply on, read on the main thread; nil until one is
	// open. AdoptSession keeps one the Viewer opened, and is called off the main thread.
	Session      func() *db.Session
	AdoptSession func(*db.Session)
	// CountOnSession runs Count, distinct values and grouping on Session rather than on another
	// connection, so that they see what the rows saw. CursorOpen then says which of the owner's
	// results still reads rows, which a statement on the session would end; "" when none.
	CountOnSession bool
	CursorOpen     func() string
	// SessionBusy says why the session cannot take a statement now, "" when it can; nil when
	// the session is the Viewer's alone.
	SessionBusy func() string
	// TxChanged reports the session's transaction state after a read or an apply, as SessionTx
	// reads it.
	TxChanged func(own, inside db.TxState)
	// Logged, when set, is told of the changes an apply ran, before TxChanged, and the session's
	// transaction after them, its own or the one it runs inside (connection.TxLog.Add).
	Logged func(changes []connection.TxStatement, after db.TxState)
	// TxOwner names the tab whose transaction the session's statements run
	// inside, on a connection every session shares, "" when unknown; nil
	// when no tab names it.
	TxOwner func() (name string, inside bool)
	// SessionReset, when set, is told that a statement found the session's connection lost and
	// made again (db.ErrSessionReset): what the session had set, as its schema, went with it.
	SessionReset func()
	// Rerun runs the statement again for a refresh of a statement that writes, through the
	// owner's safety review; nil for a table.
	Rerun func()
	// Bars draws the owner's bars between the toolbar and the rows.
	Bars func(c *ui.Context)
	// Note draws the owner's note at the start of the status line, as
	// what a query read from cloud storage; nil for none.
	Note func(c *ui.Context)
	// Lead draws the owner's controls before the toolbar's and Trail after
	// them, both outside the toolbar's overflow; nil for none.
	Lead, Trail func(c *ui.Context)
	// ShowDDL opens the table's definition from the cell menu.
	ShowDDL func()
}

// SessionTx reads a session's transaction, off the main thread: own is the
// one the session began; inside, one another session began on a pool of
// one connection (DuckDB, an in-memory SQLite), which its statements run
// in, but which only that session commits or rolls back.
func SessionTx(sess *db.Session) (own, inside db.TxState) {
	if own, inside, ok := SharedSessionTx(sess); ok {
		return own, inside
	}
	return sess.Tx(), db.TxNone
}

// Viewer shows the rows of one source: its grid, toolbar, bars and status
// line, and writes their edits.
type Viewer struct {
	a       Host
	source  ViewerSource
	cursor  *db.Cursor
	src     Source
	grid    *Grid
	loading bool
	// loadStarted is when the read of the first page began, which the
	// skeleton waits on.
	loadStarted time.Time
	done        bool
	err         string
	errHint     string // the hint of a connection error in err
	elapsed     time.Duration
	where       string // the filter applied
	whereIn     string // the filter being typed
	count       int64  // -1 until counted
	counting    bool
	// countStarted is when the count began; countStop ends it.
	countStarted time.Time
	countStop    context.CancelFunc
	applying     bool
	// sessionReads counts the reads of Count, distinct values and
	// grouping on the session; readCancel ends them.
	sessionReads int
	readCancel   context.CancelFunc
	// released is set once the owner is done with the Viewer: what its
	// reads return then is nobody's.
	released bool
	// typedWhere is the filter as last typed, and menuFilters those the
	// Filter menu added to it, by column; where joins them.
	typedWhere  string
	menuFilters []tableFilter
	// builder is the filter builder, while it shows; built are the
	// conditions it last applied, shown again while the filter typed is
	// theirs.
	builder *filterBuilder
	built   builtFilter
	// maskChosen are the columns whose values the user hid or showed in
	// this view, by name, over the project's choice and the settings'.
	maskChosen map[string]bool
	// refs are the foreign keys of other tables pointing at this one, read
	// before the first review that deletes rows.
	refs []db.Reference
	// refSelects read each of refs' tables' rows as its grid does
	// (TableSelectSQL), its XMLType columns as text and the like; read
	// when referencing rows are first shown.
	refSelects  []string
	refsLoading bool
	refsWaiting []func()
	cancel      context.CancelFunc // ends the cursor
	// applyCancel stops an apply when the owner closes.
	applyCancel context.CancelFunc
	// applyStopped is set by Stop: the apply stops before its next
	// change, and rolls back.
	applyStopped atomic.Bool
	// applyStarted is when the apply began.
	applyStarted time.Time
	// reloadAgain reads the rows once more after the load in progress.
	reloadAgain bool
	// afterApply runs instead of a read once the changes being applied
	// are written, for what asked to apply them first.
	afterApply func()
	// fetchingAll keeps reading pages until the last; allAfterRead starts
	// it once the read in progress ends.
	fetchingAll, allAfterRead bool
	// fetchStarted is when Fetch All began.
	fetchStarted time.Time
	// sortRead is the order the rows were read in, which a cancelled
	// server sort goes back to.
	sortRead  []ui.SortOrder
	chart     Chart
	showChart bool
	// chartAsked is how the chart is to draw the result once its columns
	// are read (ShowChart), nil for none.
	chartAsked *ChartSettings
	// truncated is set when the rows end before the last: a later
	// statement closed their cursor, or the rows reached db.MaxRows.
	truncated bool
	// afterRead runs once the read in progress ends, for what waited for
	// the rows read again.
	afterRead func()
	// restoring is the sort and cell a restored table tab shows once its
	// first rows are read, which are read in that sort; nil for none.
	restoring *TableState

	// columns and fks are the table's, nil until read.
	columns []db.Column
	fks     []db.ForeignKey
	// fkErr is the failed read of fks, "" when they were read.
	fkErr string
	// refPreviews are the rows foreign keys' cards read, by table and
	// value; refReading is set while one is read.
	refPreviews map[string]*refPreview
	refReading  bool
	// bound names, for each column of the rows, the table's column it
	// holds, "" for none; keyMissing says which key column the rows lack.
	bound      []string
	keyMissing string
}

func NewViewer(a Host, src ViewerSource) *Viewer {
	v := &Viewer{a: a, source: src, grid: NewGrid(), count: -1}
	cn := src.Conn
	v.grid.serverSort = src.Reads
	v.grid.edits = newPendingEdits()
	v.grid.menu = v.cellMenu
	// The rows of a statement that writes are not read again: the
	// grid filters and counts those read.
	if src.Reads {
		v.grid.filterSQL, v.grid.clearSQL, v.grid.sqlFilter = v.addFilter, v.clearFilters, v.filterOn
		v.grid.valuesMenu = v.valuesMenu
		v.grid.columnInfo, v.grid.enumValues = v.columnInfo, v.enumValues
		v.grid.distinctOf = v.distinctValues
		v.grid.groupOnServer = v.groupOnServer
		v.grid.profileOnServer = v.profileOnServer
	}
	v.grid.Exported = func(detail string, rows int) {
		e := audit.Event{Kind: audit.KindExport, Rows: int64(rows), Detail: detail}
		if v.source.Wrap {
			e.Statement = v.source.Statement
		} else {
			e.Detail = v.source.Table.Schema + "." + v.source.Table.Name + " " + detail
		}
		v.a.Record(&v.source.Conn.Config, e)
	}
	r, ok := db.SQL(cn.Config.Engine)
	v.grid.noDefaultUpdate = ok && !r.UpdateSetsDefault()
	v.grid.SQLOpts = SQLOptionsFor(cn, "", "")
	if src.Table != nil {
		v.bindTable()
	}
	return v
}

// RowsHeld is how many rows the viewer holds: those read so far.
func (v *Viewer) RowsHeld() int {
	if v == nil {
		return 0
	}
	return len(v.src.Rows)
}

// SetReadOnly says why a query's rows cannot be edited, as when their
// table is not found.
func (v *Viewer) SetReadOnly(why string) { v.source.ReadOnly = why }

// SetTint colours the cells tint names, by data row and column, under a
// pending edit's colour, as a preview marks the values a change gives.
func (v *Viewer) SetTint(tint func(row, col int, pal *widgets.Palette) (ui.Color, bool)) {
	v.grid.tint = tint
}

// Unbind takes a query's rows from the table BindTable gave them, which
// they no longer edit, saying why.
func (v *Viewer) Unbind(why string) { v.source.Table, v.source.ReadOnly = nil, why }

// dialect is the engine's, which the pool's is: read so, it holds while
// the connection is closed, as under an editor left unused.
func (v *Viewer) dialect() db.Dialect { return db.DialectOf(v.source.Conn.Config.Engine) }

// sessionBusy says why the session cannot take a statement now.
func (v *Viewer) sessionBusy() string {
	if v.sessionReads > 0 {
		return "A count of these rows is running on the editor's connection."
	}
	if v.source.SessionBusy == nil {
		return ""
	}
	return v.source.SessionBusy()
}

// readOnlyReason says why the rows cannot be edited, "" when they can.
func (v *Viewer) readOnlyReason() string {
	if v.source.Conn.Config.ReadOnly {
		return "The connection is read-only."
	}
	if ok, why := v.dialect().Editable(); !ok {
		return why
	}
	if v.source.Table == nil {
		return v.source.ReadOnly
	}
	if v.source.Table.Kind != db.KindTable {
		return "Views are not edited from the grid."
	}
	if v.columns == nil {
		return ReadingColumns
	}
	if _, _, err := v.keyColumns(); err != nil {
		return "This " + err.Error() + ", or define a virtual key from a column's menu"
	}
	return v.keyMissing
}

// sharedName reports whether another column of the rows has the name of
// column i, which a query of the rows cannot then name.
func (v *Viewer) sharedName(i int) bool {
	for j, c := range v.src.Cols {
		if j != i && c.Name == v.src.Cols[i].Name {
			return true
		}
	}
	return false
}

// HoldsCursor reports rows still to read from the server, which hold the
// session: a statement on it would end them.
func (v *Viewer) HoldsCursor() bool { return v.cursor != nil && v.cursor.HoldsConnection() }

// Counting reports a count, distinct values or grouping reading on the
// session, which a statement cancelled there would abort a transaction of.
func (v *Viewer) Counting() bool { return v.sessionReads > 0 }

// Busy reports a read or an apply on its way.
func (v *Viewer) Busy() bool { return v.loading || v.applying || v.sessionReads > 0 }

// Applying reports changes being written.
func (v *Viewer) Applying() bool { return v.applying }

// PendingCount is the number of changes not applied yet, counting a
// value typed in a cell editor still open.
func (v *Viewer) PendingCount() int { return v.grid.pendingCount() }

// TableName names the table the rows edit, "" when none.
func (v *Viewer) TableName() string {
	if v.source.Table == nil {
		return ""
	}
	return v.source.Table.Name
}

// Rows are the rows read.
func (v *Viewer) Rows() [][]any { return v.src.Rows }

// ShowChart shows the rows as a chart drawn as settings say, as far as
// the columns allow.
func (v *Viewer) ShowChart(settings ChartSettings) {
	v.showChart, v.chartAsked = true, &settings
}

// Columns are the columns of the rows.
func (v *Viewer) Columns() []db.ColumnInfo { return v.src.Cols }

// Done reports whether every row was read, or the rows were cut short.
func (v *Viewer) Done() bool { return v.done }

// The reasons the rows cannot be edited for a moment. The status line
// leaves them out, as most pass before they could be read; the edit
// buttons' tips say them.
const (
	ReadingColumns  = "Reading the table's columns…"
	readingRows     = "Reading the rows…"
	applyingChanges = "Applying the changes…"
)

func passing(reason string) bool {
	return reason == ReadingColumns || reason == readingRows || reason == applyingChanges
}

// ReadOnly says why the rows cannot be edited now, "" when they can.
func (v *Viewer) ReadOnly() string { return v.grid.readOnly }

// pendingHoldsRows says why scrolling reads no more rows.
const pendingHoldsRows = "Apply or discard changes to load more rows"

// exportSource exports the rows under their filter and order.
func (v *Viewer) exportSource() ExportSource {
	sql := v.selectSQL()
	if v.checkFilter(v.where) != nil {
		sql = "" // the filter is refused: only the rows read can go
	}
	name, schema := "query", ""
	if !v.source.Wrap {
		name, schema = v.source.Table.Name, v.source.Table.Schema
	}
	src := ExportSource{Conn: v.source.Conn, Database: v.source.Database, Schema: schema, Name: name, SQL: sql, Args: v.source.Args,
		Cols: v.src.Cols, RowsRead: v.rowsReadShown, Read: v.rowsReadShownCount()}
	if v.source.CountOnSession {
		src.OnSession = v.lendSession
	}
	return src
}

// sqlGen writes SQL for rows of the table.
func (v *Viewer) sqlGen() sqlGen {
	key, _, _ := v.keyColumns()
	return sqlGen{dialect: v.dialect(), engine: v.source.Conn.Config.Engine, schema: v.source.Table.Schema, table: v.source.Table.Name, key: key}
}

// tableName is the name in the table of column i of the rows.
func (v *Viewer) tableName(i int) string {
	if i < len(v.bound) && v.bound[i] != "" {
		return v.bound[i]
	}
	return v.src.Cols[i].Name
}

// historyKey names the rows among the project's recent filters, row
// colors and virtual keys.
// historyKey names the rows' table among its project's recent filters,
// row colors, virtual keys and hidden values, by its connection's ID as it
// is now; "" for rows of no table.
func (v *Viewer) historyKey() string {
	if v.source.Table == nil {
		return ""
	}
	return tableHistoryKey(v.source.Conn, *v.source.Table)
}
