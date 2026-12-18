package dataview

import (
	"context"
	"slices"
	"sync/atomic"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/chart"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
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
	// open. AdoptSession, called on the main thread before opening one, returns a closure that
	// keeps one the Viewer opened off the main thread and reports whether it was adopted.
	Session      func() *db.Session
	AdoptSession func() func(*db.Session) bool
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
	Bars func()
	// Note draws the owner's note at the start of the status line, as
	// what a query read from cloud storage; nil for none.
	Note func()
	// Lead draws the owner's controls before the toolbar's and Trail after
	// them, both outside the toolbar's overflow; nil for none.
	Lead, Trail func()
	// ShowDDL opens the table's definition from the cell menu.
	ShowDDL func()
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
	loadStarted *ui.Signal[time.Time]
	done        bool
	err         string
	errHint     string // the hint of a connection error in err
	elapsed     time.Duration
	where       string             // the filter applied
	whereIn     *ui.Signal[string] // the filter being typed
	count       int64              // -1 until counted
	counting    bool
	// countStarted is when the count began; countStop ends it.
	countStarted *ui.Signal[time.Time]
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
	builder *ui.Signal[*filterBuilder]
	built   builtFilter
	// maskChosen are the columns whose values the user hid or showed in
	// this view, by name, over the project's choice and the settings'.
	maskChosen      map[string]bool
	maskValid       bool
	maskShow        bool
	maskCols        []db.ColumnInfo
	maskListed      []string
	maskChosenCache map[string]bool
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
	applyStarted *ui.Signal[time.Time]
	// reloadAgain reads the rows once more after the load in progress.
	reloadAgain bool
	// afterApply runs instead of a read once the changes being applied
	// are written, for what asked to apply them first.
	afterApply func()
	// fetchingAll keeps reading pages until the last; allAfterRead starts
	// it once the read in progress ends.
	fetchingAll, allAfterRead bool
	// fetchStarted is when Fetch All began.
	fetchStarted *ui.Signal[time.Time]
	// heldBack is set when scrolling reached the end of rows read while
	// pending edits hold back the next page.
	heldBack *ui.Signal[bool]
	// sortRead is the order the rows were read in, which a cancelled
	// server sort goes back to.
	sortRead  []ui.SortOrder
	chart     chart.Chart
	showChart *ui.Signal[bool]
	// chartAsked is how the chart is to draw the result once its columns
	// are read (ShowChart), nil for none.
	chartAsked *chart.Settings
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

	// ver bumps whenever viewer state shown in the UI changes.
	ver            *ui.Signal[uint64]
	syncedSettings uint64
	syncedConn     uint64
}

func NewViewer(a Host, src ViewerSource) *Viewer {
	v := &Viewer{
		a:              a,
		source:         src,
		grid:           NewGrid(),
		count:          -1,
		ver:            ui.NewSignal[uint64](0),
		syncedSettings: host.SettingsVersion(a),
		syncedConn:     host.ConnVersion(a, src.Conn),
		whereIn:        ui.NewSignal(""),
		builder:        ui.NewSignal[*filterBuilder](nil),
		showChart:      ui.NewSignal(false),
		loadStarted:    ui.NewSignal(time.Time{}),
		countStarted:   ui.NewSignal(time.Time{}),
		applyStarted:   ui.NewSignal(time.Time{}),
		fetchStarted:   ui.NewSignal(time.Time{}),
		heldBack:       ui.NewSignal(false),
	}
	cn := src.Conn
	v.grid.keys = v.keysActive
	v.grid.onSort = v.handleSort
	v.grid.onScroll = v.checkNearEnd
	v.grid.attachKeys = v.attachGridKeys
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
	v.syncReadOnly()
	return v
}

// keysActive reports whether this viewer takes window-level shortcuts.
// Released, as a result a run replaces shown until the new one comes,
// it takes no key.
func (v *Viewer) keysActive() bool {
	return !v.released && (v.source.Keys == nil || v.source.Keys())
}

// syncReadOnly updates derived grid flags from the viewer's current state.
func (v *Viewer) syncReadOnly() {
	readOnly := v.readOnlyReason()
	if v.loading && readOnly == "" {
		// A page landing would number a row added meanwhile as a read
		// one, and a reload drops the edits.
		readOnly = readingRows
	}
	if v.applying {
		readOnly = applyingChanges // no edit may slip in between
	}
	v.grid.readOnly = readOnly
	// DBeaver's smart order: the server sorts while rows remain to be
	// read, or were left unread, the grid once all are. The rows of a
	// statement that writes are not read again.
	v.grid.serverSort = (!v.done || v.truncated) && v.source.Reads
	v.grid.reading.Set(v.loading)
	v.maskColumns()
	if v.done || v.loading || v.grid.pendingCount() == 0 {
		v.heldBack.Set(false)
	}
}

func (v *Viewer) bump() {
	v.syncReadOnly()
	v.ver.Set(v.ver.Peek() + 1)
}

func (v *Viewer) handleSort(_ []ui.SortOrder) {
	if !v.grid.serverSort {
		return
	}
	if slices.Equal(v.grid.sortSig.Peek(), v.sortRead) {
		return
	}
	restore := func() {
		v.grid.sortSig.Set(v.sortRead)
		v.grid.invalidateOrder()
		v.grid.bumpRows()
	}
	if v.sortsSharedName() {
		restore()
		v.a.ShowError("Cannot sort on the server", "Another column of the result has the same name, which the server cannot tell apart. Read every row (Fetch All) to sort them here.")
		return
	}
	v.CheckPending(v.reload, restore)
}

func (v *Viewer) checkNearEnd() {
	if v.done || v.loading {
		v.heldBack.Set(false)
		return
	}
	if _, last := v.grid.Visible(); last >= len(v.src.Rows)-50 {
		v.heldBack.Set(v.grid.pendingCount() > 0)
		v.fetchMore()
	}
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
func (v *Viewer) SetReadOnly(why string) {
	v.source.ReadOnly = why
	v.bump()
}

// SetTint colours the cells tint names, by data row and column, under a
// pending edit's colour, as a preview marks the values a change gives.
func (v *Viewer) SetTint(tint func(row, col int, pal *widgets.Palette) (s.Color, bool)) {
	v.grid.tint = tint
	v.grid.bumpEdit()
}

// Unbind takes a query's rows from the table BindTable gave them, which
// they no longer edit, saying why.
func (v *Viewer) Unbind(why string) {
	v.source.Table, v.source.ReadOnly = nil, why
	v.bump()
}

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
	if v.a != nil {
		v.a.TrackConn(v.source.Conn)
	}
	if v.source.Conn.Config.ReadOnly {
		return "The connection is read-only."
	}
	if d := v.dialect(); d != nil {
		if ok, why := d.Editable(); !ok {
			return why
		}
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
func (v *Viewer) Counting() bool {
	v.ver.Get()
	return v.sessionReads > 0
}

// Busy reports a read or an apply on its way.
func (v *Viewer) Busy() bool {
	v.ver.Get()
	return v.loading || v.applying || v.sessionReads > 0
}

// Applying reports changes being written.
func (v *Viewer) Applying() bool {
	v.ver.Get()
	return v.applying
}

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
func (v *Viewer) ShowChart(settings chart.Settings) {
	v.chartAsked = &settings
	if len(v.src.Cols) > 0 {
		v.chart.Use(settings, &v.src)
		v.chartAsked = nil
	}
	v.showChart.Set(true)
	v.bump()
}

// Columns are the columns of the rows.
func (v *Viewer) Columns() []db.ColumnInfo { return v.src.Cols }

// Done reports whether every row was read, or the rows were cut short.
func (v *Viewer) Done() bool {
	v.ver.Get()
	return v.done
}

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
func (v *Viewer) ReadOnly() string {
	v.ver.Get()
	return v.grid.readOnly
}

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

// tableStatements writes SQL for rows of the table.
func (v *Viewer) tableStatements() db.TableStatements {
	key, _, _ := v.keyColumns()
	return db.TableStatements{Dialect: v.dialect(), Engine: v.source.Conn.Config.Engine, Schema: v.source.Table.Schema, Table: v.source.Table.Name, Key: key}
}

// tableName is the name in the table of column i of the rows.
func (v *Viewer) tableName(i int) string {
	if i < len(v.bound) && v.bound[i] != "" {
		return v.bound[i]
	}
	return v.src.Cols[i].Name
}

// historyKey names the rows' table among its project's recent filters,
// row colors, virtual keys and hidden values, by its connection's ID as it
// is now; "" for rows of no table.
func (v *Viewer) historyKey() string {
	if v.source.Table == nil {
		return ""
	}
	return tableHistoryKey(v.source.Conn, *v.source.Table)
}
