// Package dataview shows rows: the grid of a result or a table, its panels,
// filters, generated SQL, export and the table tab.
package dataview

import (
	"slices"
	"strconv"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/export"
	"dgopher/internal/keymap"
	"dgopher/internal/settings"
	"dgopher/internal/ui/chart"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Source is what a grid shows: the rows read so far.
type Source = chart.Source

// Grid shows rows in columns, with a chosen cell, and edits them when
// edits is set.
type Grid struct {
	// tint colours cells from outside the grid's edits (Viewer.SetTint).
	tint func(row, col int, pal *widgets.Palette) (s.Color, bool)
	// keys reports whether the grid's tab takes the shortcuts pressed
	// anywhere, as ⌘` ; nil means always.
	keys func() bool
	// attachKeys attaches owner-level grid shortcuts to the mounted rows element.
	attachKeys func(rows ui.Element)

	// table and recTable are the currently mounted TableElements (nil when
	// unmounted); pendingScroll holds a ScrollTo requested before mount.
	table              *ui.TableElement[int, int]
	recTable           *ui.TableElement[int, int]
	pendingScrollRow   int
	pendingScrollAlign s.Alignment

	// Reactive selection, layout, sort, filter, presentation, and editing state.
	selKey         *ui.Signal[int]            // chosen cursor data row key (-1 for none)
	selection      *ui.Set[int]               // multi-selected data row keys
	cells          *ui.Signal[ui.ColumnRange] // selected column block
	colLayout      *ui.Signal[ui.TableLayout] // column order & user widths
	lastAutoWidths map[string]float32         // last auto-measured width per column ID
	userResized    map[string]bool            // columns explicitly resized by user
	sortSig        *ui.Signal[[]ui.SortOrder] // multi-column sort order
	Filter         *ui.Signal[string]         // quick filter text
	ShowValue      *ui.Signal[bool]           // whether side panels are shown

	// serverSort leaves the order to the database: the grid reports a new
	// sort via onSort instead of sorting the rows itself.
	serverSort bool
	onSort     func(prev []ui.SortOrder)
	onScroll   func()
	Order      []int // view row → data row
	orderPos   map[int]int

	// Reactive version counters:
	// - schemaVer bumps ONLY when columns schema, hidden, or pinned change
	//   (keying ui.DynamicOn around ui.Table for 0 remakes on nav/edits).
	// - rowsVer bumps when visible row order changes (data, filter, sort, inserted).
	// - editVer bumps when cell values, deletion flags, color rules, masking, or
	//   formatting change.
	// - filterVer bumps when column filter marks change.
	schemaVer *ui.Signal[uint64]
	rowsVer   *ui.Signal[uint64]
	editVer   *ui.Signal[uint64]
	filterVer *ui.Signal[uint64]

	editing  *ui.Signal[*cellEdit]
	editCell *ui.Signal[gridCell]
	editSel  *ui.Selector[gridCell]
	// keysBack is set when leaving a cell editor or switching presentations
	// by keyboard so the newly shown rows take keyboard focus.
	keysBack bool
	edits    *pendingEdits
	readOnly string // why the rows cannot be edited, when edits is set
	// menu adds items of the grid's owner to a cell's context menu.
	menu func(m *ui.Menu, row, col int)
	// SQLOpts writes copied rows as SQL of the grid's connection.
	SQLOpts export.Options
	// noDefaultUpdate is set for engines whose UPDATE cannot set DEFAULT.
	noDefaultUpdate bool
	// conds filter the rows read, as the Filter menu sets them on results.
	conds []rowCond
	// filterSQL, when set, takes the Filter menu's conditions instead, as
	// a table does, to filter on the server.
	filterSQL func(rowCond)
	clearSQL  func(col int)
	// sqlFilter, set with filterSQL, is the filter the server ran that is
	// on a column, or all of it for -1; "" for none.
	sqlFilter func(col int) string
	// reading is set while the rows are being read: none yet is then not
	// none at all.
	reading *ui.Signal[bool]
	// masked are the columns whose values show as MaskedText, and
	// valuesMenu offers to hide or show a column's.
	masked     []bool
	valuesMenu func(m *ui.Menu, col int)
	// columnInfo tells the value editor a column's type, and enumValues
	// the values of an enum's, when the rows know more than the result.
	columnInfo func(col int) columnInfo
	enumValues func(col int, then func([]string))
	// hidden and pinned are columns the header menu hid or froze, by index
	// in the result.
	hidden, pinned map[int]bool
	// undoStack and redoStack are the pending edits as they were before
	// each change, and as they were before each undo.
	undoStack, redoStack []*pendingEdits
	// Exported records an export of rows in the audit log, for the
	// grid's owner, who knows the connection.
	Exported func(detail string, rows int)
	// colorRules color rows by their values; colorsChanged keeps them, as
	// a table does in its project.
	colorRules    []colorRule
	colorsChanged func([]colorRule)
	// gen counts the times the grid showed new rows, for work that ends
	// after a reload to tell its rows are gone.
	gen int
	// selGen counts changes of the choice and of values; stats keep what
	// they worked out until it moves.
	selGen int
	stats  statsCache
	// distinctOf, when set, reads a column's distinct values on the
	// server, as a table does; else they are counted in the rows read.
	distinctOf func(col int, then func([]distinctValue, error))
	// keyCols are the columns of the rows' key, which a duplicated row
	// leaves to their defaults.
	keyCols map[int]bool
	// readOnlyCols say why columns cannot be edited when the rows can, by
	// index: a query's column that is not its table's.
	readOnlyCols map[int]string

	// lastSchema tracks the schema signature seen by Refresh so schemaVer
	// only bumps when the column set changes.
	lastSchema string

	gridOrderCache
	gridValuePanel
	gridGroupPanel
	gridProfilePanel
	gridCards
	gridRefsPanel
	gridPresent
}

type widthsCacheKey struct {
	hasRows    bool
	cellFont   float32
	headerFont float32
	format     settings.ViewFormat
	measured   bool
}

// gridOrderCache holds the cached view order, numeric column flags, and
// measured column widths for a Grid.
type gridOrderCache struct {
	// numeric caches numericColumn for the columns and rows it was
	// worked out for.
	numeric     []bool
	numericFrom *db.ColumnInfo
	numericRows int

	orderKey     orderCacheKey
	orderSort    []ui.SortOrder
	orderConds   []rowCond
	orderGen     uint64
	widths       []float32
	widthsCols   []db.ColumnInfo
	widthsKey    widthsCacheKey
	widthSyncGen uint64
}

func NewGrid() *Grid {
	editCell := ui.NewSignal(gridCell{-1, -1})
	cardCell := ui.NewSignal(gridCell{-1, -1})
	g := &Grid{
		pendingScrollRow: -1,
		selKey:           ui.NewSignal(-1),
		selection:        ui.NewSet[int](),
		cells:            ui.NewSignal(ui.ColumnRange{Cursor: "0", Anchor: "0"}),
		colLayout:        ui.NewSignalFunc(ui.TableLayout{}, ui.TableLayout.Equal),
		sortSig:          ui.NewSignalFunc([]ui.SortOrder(nil), slices.Equal),
		Filter:           ui.NewSignal(""),
		ShowValue:        ui.NewSignal(false),
		schemaVer:        ui.NewSignal[uint64](0),
		rowsVer:          ui.NewSignal[uint64](0),
		editVer:          ui.NewSignal[uint64](0),
		filterVer:        ui.NewSignal[uint64](0),
		editing:          ui.NewSignal[*cellEdit](nil),
		editCell:         editCell,
		reading:          ui.NewSignal(false),
		gridValuePanel: gridValuePanel{
			panel:    ui.NewSignal(0),
			panelMax: ui.NewSignal(false),
			viewer:   ui.NewSignal(""),
		},
		gridGroupPanel: gridGroupPanel{
			groupVer: ui.NewSignal[uint64](0),
		},
		gridProfilePanel: gridProfilePanel{
			profileVer: ui.NewSignal[uint64](0),
		},
		gridRefsPanel: gridRefsPanel{
			refsRow: -1,
			refsVer: ui.NewSignal[uint64](0),
		},
		gridCards: gridCards{
			cardCell:      cardCell,
			cardHeader:    ui.NewSignal(-1),
			cardAskVer:    ui.NewSignal[uint64](0),
			headerAskVer:  ui.NewSignal[uint64](0),
			cardCellVal:   gridCell{-1, -1},
			cardHeaderVal: -1,
		},
		gridPresent: gridPresent{
			mode:   ui.NewSignal(viewGrid),
			recRow: ui.NewSignal(0),
		},
	}
	return g
}

func (g *Grid) bumpSchema() { g.schemaVer.Set(g.schemaVer.Peek() + 1) }
func (g *Grid) bumpRows()   { g.rowsVer.Set(g.rowsVer.Peek() + 1) }
func (g *Grid) bumpEdit()   { g.selGen++; g.editVer.Set(g.editVer.Peek() + 1) }
func (g *Grid) bumpFilter() { g.filterVer.Set(g.filterVer.Peek() + 1) }

func (g *Grid) keysActive() bool {
	return g.keys == nil || g.keys()
}

// Refresh notifies the grid after its Source's columns or rows were mutated
// externally.
func (g *Grid) Refresh(src *Source) {
	g.invalidateOrder()
	if src != nil {
		sig := schemaSignature(src)
		if sig != g.lastSchema {
			g.lastSchema = sig
			g.bumpSchema()
		}
	}
	g.bumpRows()
	g.bumpEdit()
}

func schemaSignature(src *Source) string {
	var b strings.Builder
	for _, c := range src.Cols {
		b.WriteString(c.Name)
		b.WriteByte('\x00')
		b.WriteString(c.Type)
		b.WriteByte('\x01')
	}
	return b.String()
}

// SelRow returns the chosen cursor row index in view order (-1 for none).
// Calling it inside a reactive binding subscribes to selection and row order.
func (g *Grid) SelRow() int {
	g.rowsVer.Get()
	data := g.selKey.Get()
	if data < 0 {
		return -1
	}
	return g.viewPos(data)
}

func (g *Grid) selRowPeek() int {
	data := g.selKey.Peek()
	if data < 0 {
		return -1
	}
	return g.viewPos(data)
}

// SetSelRow moves the cursor to viewRow in src's current view order (-1 clears).
func (g *Grid) SetSelRow(src *Source, viewRow int) {
	order := g.ViewOrder(src)
	if viewRow < 0 || viewRow >= len(order) {
		g.selKey.Set(-1)
		return
	}
	g.selKey.Set(order[viewRow])
}

// ChooseRow selects viewRow alone in src's current view order and scrolls it into view.
func (g *Grid) ChooseRow(src *Source, viewRow int) {
	order := g.ViewOrder(src)
	if viewRow < 0 || viewRow >= len(order) {
		g.selKey.Set(-1)
		g.selection.Clear()
		return
	}
	data := order[viewRow]
	g.selGen++
	g.selKey.Set(data)
	g.selection.Replace(data)
	g.ScrollIntoView(viewRow)
}

func (g *Grid) viewPos(data int) int {
	if g.orderPos != nil {
		if pos, ok := g.orderPos[data]; ok {
			return pos
		}
		return -1
	}
	return slices.Index(g.Order, data)
}

// selCol returns the cursor's source column index (reactive).
func (g *Grid) selCol() int {
	if i, err := strconv.Atoi(g.cells.Get().Cursor); err == nil && i >= 0 {
		return i
	}
	return 0
}

func (g *Grid) selColPeek() int {
	if i, err := strconv.Atoi(g.cells.Peek().Cursor); err == nil && i >= 0 {
		return i
	}
	return 0
}

// setCursorCol makes col the chosen cell's column, alone: the table's
// block of cells collapses to it.
func (g *Grid) setCursorCol(col int) {
	g.selGen++
	id := colID(col)
	g.cells.Set(ui.ColumnRange{Cursor: id, Anchor: id})
}

// RowsElement returns the mounted rows element for external keymap scoping.
func (g *Grid) RowsElement() ui.Element {
	if g.table != nil && g.table.Valid() {
		return g.table.Rows.Element
	}
	return ui.Element{}
}

// FocusRows gives keyboard focus to the mounted rows element.
func (g *Grid) FocusRows() bool {
	if g.table != nil && g.table.Valid() {
		g.table.Rows.Focus()
		return true
	}
	return false
}

// ScrollTo scrolls the mounted table to viewRow at align, or defers until
// the table mounts if it is not yet mounted.
func (g *Grid) ScrollTo(viewRow int, align s.Alignment) {
	if g.table != nil && g.table.Valid() {
		g.pendingScrollRow = -1
		g.table.Rows.ScrollTo(viewRow, align)
		return
	}
	g.pendingScrollRow = viewRow
	g.pendingScrollAlign = align
}

// ScrollIntoView scrolls the mounted table as little as shows viewRow.
func (g *Grid) ScrollIntoView(viewRow int) {
	g.ScrollTo(viewRow, 0)
}

// ScrollToEnd scrolls the mounted table to its last row.
func (g *Grid) ScrollToEnd() {
	if g.table != nil && g.table.Valid() {
		g.table.Rows.ScrollToEnd()
	}
}

// Visible returns the view row range shown by the mounted table.
func (g *Grid) Visible() (first, last int) {
	if g.table != nil && g.table.Valid() {
		return g.table.Rows.Visible()
	}
	return 0, 0
}

// Cells returns the reactive column selection signal.
func (g *Grid) Cells() *ui.Signal[ui.ColumnRange] { return g.cells }

func (g *Grid) dragSelecting() bool {
	return g.table != nil && g.table.Valid() && g.table.Rows.DragSelecting()
}

// selectedCols are the columns of the block chosen, as indexes in the
// result, in the order shown: every column shown when whole rows are.
func (g *Grid) selectedCols(src *Source) []int {
	var cols []int
	if g.table != nil && g.table.Valid() {
		for _, id := range g.table.SelectedColumns() {
			if col, ok := colIndex(id, len(src.Cols)); ok && !g.hidden[col] {
				cols = append(cols, col)
			}
		}
	} else {
		cols = g.selectedColsUnmounted(src)
	}
	if len(cols) == 0 {
		if cur := g.selColPeek(); cur >= 0 && cur < len(src.Cols) {
			cols = []int{cur}
		}
	}
	return cols
}

func (g *Grid) selectedColsUnmounted(src *Source) []int {
	c := g.cells.Peek()
	var vis []int
	for i := range src.Cols {
		if !g.hidden[i] && g.pinned[i] {
			vis = append(vis, i)
		}
	}
	for i := range src.Cols {
		if !g.hidden[i] && !g.pinned[i] {
			vis = append(vis, i)
		}
	}
	if c.All {
		return vis
	}
	a, okA := colIndex(c.Anchor, len(src.Cols))
	b, okB := colIndex(c.Cursor, len(src.Cols))
	if !okA || !okB {
		return nil
	}
	pa, pb := slices.Index(vis, a), slices.Index(vis, b)
	if pa < 0 || pb < 0 {
		return nil
	}
	lo, hi := min(pa, pb), max(pa, pb)
	return slices.Clone(vis[lo : hi+1])
}

// reset forgets what the grid showed, for a new result.
func (g *Grid) reset() {
	g.pendingScrollRow = -1
	g.selKey.Set(-1)
	g.setCursorCol(0)
	g.selection.Clear()
	g.colLayout.Set(ui.TableLayout{})
	g.lastAutoWidths, g.userResized = nil, nil
	g.widthSyncGen++
	g.Order, g.orderPos, g.widths, g.widthsCols = nil, nil, nil, nil
	g.widthsKey = widthsCacheKey{}
	g.invalidateOrder()
	g.hidden, g.pinned, g.conds = nil, nil, nil
	g.refsRow, g.refsShown, g.groupRows, g.groupServer, g.valueKey = -1, nil, nil, false, ""
	g.groupKey, g.groupKeyCols = groupCacheKey{}, nil
	g.gen++
	// Edits kept for undo name rows by their place: other rows now.
	g.undoStack, g.redoStack = nil, nil
	g.setEditing(nil)
	if !g.serverSort {
		g.sortSig.Set(nil)
	}
	g.lastSchema = ""
	g.bumpSchema()
	g.bumpRows()
	g.bumpEdit()
	g.bumpFilter()
}

func colID(i int) string { return strconv.Itoa(i) }

// colIndex is the column of an ID colID made, false for none of n columns.
func colIndex(id string, n int) (int, bool) {
	i, err := strconv.Atoi(id)
	return i, err == nil && i >= 0 && i < n
}

// invalidateOrder forces ViewOrder to recompute on the next call.
func (g *Grid) invalidateOrder() { g.orderKey = orderCacheKey{} }

// View builds the grid.
func (g *Grid) View(a Host, src *Source) ui.Element {
	g.lastSchema = schemaSignature(src)
	g.editSel = ui.NewSelector[gridCell](g.editCell)
	g.cardCellSel = ui.NewSelector[gridCell](g.cardCell)

	// Re-normalize column order whenever the user finishes dragging a header
	// across the frozen/unfrozen boundary, and record explicit width drags.
	ui.WatchFunc(g.colLayout.Get, func(next, _ ui.TableLayout) {
		g.recordUserResizes(next)
		g.normalizeLayoutOrder(len(src.Cols))
	}, ui.TableLayout.Equal)

	// Follow sort changes: Alt+click on a header asks for its card, not a sort;
	// otherwise notify server-side sort owner or update client-side order.
	ui.WatchFunc(g.sortSig.Get, func(next, prev []ui.SortOrder) {
		if slices.Equal(next, prev) {
			return
		}
		if g.suppressNextSort {
			g.suppressNextSort = false
			g.sortSig.Set(prev)
			return
		}
		g.invalidateOrder()
		g.bumpRows()
		if g.onSort != nil {
			g.onSort(prev)
		}
	}, slices.Equal)

	// Quick filter changes recompute view order.
	ui.Watch(g.Filter.Get, func(_, _ string) {
		g.invalidateOrder()
		g.bumpRows()
	})

	// Global tab shortcut to cycle presentations (⌘`).
	keymap.OnWhen(keymap.NextPresentation, g.keysActive, func() {
		g.keysBack = true
		g.mode.Set((g.mode.Peek() + 1) % 3)
	})

	row := ui.Row().Style(s.Grow(1), s.Align(s.Stretch))
	row.Children(func() {
		ui.Box().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).
			Hidden(func() bool { return g.ShowValue.Get() && g.panelMax.Get() }).
			Children(func() {
				ui.DynamicOn(g.mode.Get, func(mode int) {
					switch mode {
					case viewRecord:
						g.recordView(a, src)
					case viewText:
						g.textView(a, src)
					default:
						g.tablePresentation(a, src)
					}
				})
			})
		ui.Show(g.ShowValue, func() {
			g.panelsView(a, src)
		})
	})
	return row
}

func (g *Grid) focusActiveRows() {
	if g.mode.Peek() == viewRecord {
		if g.recTable != nil && g.recTable.Valid() {
			g.recTable.Rows.Focus()
		}
		return
	}
	g.FocusRows()
}

func (g *Grid) selectedRows(src *Source) []int {
	var rows []int
	order := g.ViewOrder(src)
	for _, r := range order {
		if g.selection.PeekHas(r) {
			rows = append(rows, r)
		}
	}
	if len(rows) == 0 {
		if sel := g.selRowPeek(); sel >= 0 && sel < len(order) {
			rows = []int{order[sel]}
		}
	}
	return rows
}

// copySelection writes the block chosen, or the cell chosen when the
// block is one cell, in a format.
func (g *Grid) copySelection(src *Source, f export.Format, header bool) string {
	rows, cols := g.selectedRows(src), g.selectedCols(src)
	if len(rows) == 1 && len(cols) == 1 && !header && f == export.TSV {
		v, _ := g.value(src, rows[0], cols[0])
		if v == nil || v == unset || g.isMasked(cols[0]) {
			return ""
		}
		return db.Display(v)
	}
	names, data := g.blockData(src, rows, cols)
	opt := g.SQLOpts
	opt.Header, opt.NullText = header || f == export.CSV, "NULL"
	out, err := export.Text(f, names, data, opt)
	if err != nil {
		return ""
	}
	return strings.TrimRight(out, "\n")
}

// wholeRow is the column a row number's menu passes: none, for the items
// that act on whole rows only.
const wholeRow = -1
