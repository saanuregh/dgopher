package dataview

import (
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/export"
	"dgopher/internal/lists"
	"dgopher/internal/settings"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// pasteOptions say how pasted text is read into the grid.
type pasteOptions struct {
	// Delimiter separates cells; 0 reads a tab when the text has one,
	// else a comma.
	Delimiter rune
	// Header takes the first row as column names, matched by name.
	Header bool
	// NullText is the text of a NULL cell; "" has none.
	NullText string
	// Insert adds the rows as new ones, rather than writing over the
	// cells from the chosen one down.
	Insert bool
}

// parseClipboard splits pasted text into rows of cells, as a spreadsheet
// or another grid copies them.
func parseClipboard(text string, opt pasteOptions) ([][]string, error) {
	text = strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if text == "" {
		return nil, errors.New("the clipboard holds no text")
	}
	r := csv.NewReader(strings.NewReader(text))
	r.Comma = opt.Delimiter
	if r.Comma == 0 {
		r.Comma = ','
		if strings.Contains(text, "\t") {
			r.Comma = '\t'
		}
	}
	r.FieldsPerRecord, r.LazyQuotes = -1, true
	return r.ReadAll()
}

// paste writes rows of text into the grid as pending edits, from the
// chosen cell down and right, adding rows past the end, or as new rows.
// It returns how many cells it set.
func (g *Grid) paste(src *Source, rows [][]string, opt pasteOptions) (int, error) {
	if g.edits == nil {
		return 0, errors.New("these rows are the result of a query: open the table to change its rows")
	}
	if g.readOnly != "" {
		return 0, errors.New(g.readOnly)
	}
	g.checkpoint()
	// cols[i] is the grid column of pasted column i, -1 for none.
	var cols []int
	if opt.Header && len(rows) > 0 {
		for _, name := range rows[0] {
			at := -1
			for i, c := range src.Cols {
				if strings.EqualFold(c.Name, strings.TrimSpace(name)) {
					at = i
				}
			}
			cols = append(cols, at)
		}
		rows = rows[1:]
	}
	value := func(s string) any {
		if opt.NullText != "" && s == opt.NullText {
			return nil
		}
		return db.Typed(s)
	}
	start := g.selRowPeek()
	if start < 0 {
		start = 0
	}
	// Cells go to the columns shown, from the chosen one: a hidden column
	// takes none.
	var shown []int
	for i := range src.Cols {
		if !g.hidden[i] {
			shown = append(shown, i)
		}
	}
	firstCol := max(slices.Index(shown, g.selColPeek()), 0)
	if opt.Insert || cols != nil {
		firstCol = 0
	}
	order := g.ViewOrder(src)
	n := 0
	for i, cells := range rows {
		var data int
		if !opt.Insert && start+i < len(order) {
			data = order[start+i]
		} else {
			row := make([]any, len(src.Cols))
			for c := range row {
				row[c] = unset
			}
			g.edits.inserted = append(g.edits.inserted, row)
			data = len(src.Rows) + len(g.edits.inserted) - 1
		}
		for j, cell := range cells {
			col := -1
			if firstCol+j < len(shown) {
				col = shown[firstCol+j]
			}
			if cols != nil {
				if j >= len(cols) {
					continue
				}
				col = cols[j]
			}
			if col < 0 || col >= len(src.Cols) || g.readOnlyCols[col] != "" {
				continue
			}
			if data < len(src.Rows) && g.edits.deleted[data] {
				continue
			}
			g.setValue(src, data, col, value(cell))
			n++
		}
	}
	g.invalidateOrder()
	g.bumpRows()
	g.bumpEdit()
	return n, nil
}

// copyAdvanced writes the block chosen as delimited text.
func (g *Grid) copyAdvanced(src *Source, opt settings.CopyOptions) string {
	rows := g.selectedRows(src)
	names, data := g.blockData(src, rows, g.selectedCols(src))
	if opt.RowNumbers {
		names = append([]string{"#"}, names...)
		for i, r := range rows {
			data[i] = append([]any{strconv.Itoa(r + 1)}, data[i]...)
		}
	}
	delim := opt.Delimiter
	if delim == 0 {
		delim = '\t'
	}
	out, err := export.Text(export.CSV, names, data, export.Options{Header: opt.Header, NullText: opt.NullText, Delimiter: delim, QuoteAlways: opt.QuoteAll})
	if err != nil {
		return ""
	}
	return out
}

var delimiterLabels = []string{"Tab", "Comma", "Semicolon", "Pipe"}

var delimiterRunes = []rune{'\t', ',', ';', '|'}

func delimiterIndex(r rune) int {
	for i, d := range delimiterRunes {
		if d == r {
			return i
		}
	}
	return 0
}

// clipForm is the Advanced Copy or Advanced Paste dialog of a grid.
type clipForm struct {
	open           *ui.Signal[bool]
	paste          bool
	g              *Grid
	src            *Source
	delim          *ui.Signal[int]
	copyHeader     *ui.Signal[bool]
	copyRowNumbers *ui.Signal[bool]
	copyQuoteAll   *ui.Signal[bool]
	copyNullText   *ui.Signal[string]
	pasteHeader    *ui.Signal[bool]
	pasteInsert    *ui.Signal[bool]
	pasteNullText  *ui.Signal[string]
	dismiss        widgets.DismissGuard
}

func openAdvancedCopy(a Host, g *Grid, src *Source) {
	cp := a.Settings().AdvancedCopy
	if cp.Delimiter == 0 {
		cp = settings.CopyOptions{Delimiter: '\t', Header: true, NullText: "NULL"}
	}
	f := &clipForm{
		open:           ui.NewSignal(true),
		g:              g,
		src:            src,
		delim:          ui.NewSignal(delimiterIndex(cp.Delimiter)),
		copyHeader:     ui.NewSignal(cp.Header),
		copyRowNumbers: ui.NewSignal(cp.RowNumbers),
		copyQuoteAll:   ui.NewSignal(cp.QuoteAll),
		copyNullText:   ui.NewSignal(cp.NullText),
		pasteHeader:    ui.NewSignal(false),
		pasteInsert:    ui.NewSignal(false),
		pasteNullText:  ui.NewSignal("NULL"),
	}
	a.Dialogs().clip.set(f)
}

func openAdvancedPaste(a Host, g *Grid, src *Source) {
	f := &clipForm{
		open:           ui.NewSignal(true),
		paste:          true,
		g:              g,
		src:            src,
		delim:          ui.NewSignal(0),
		copyHeader:     ui.NewSignal(false),
		copyRowNumbers: ui.NewSignal(false),
		copyQuoteAll:   ui.NewSignal(false),
		copyNullText:   ui.NewSignal(""),
		pasteHeader:    ui.NewSignal(false),
		pasteInsert:    ui.NewSignal(false),
		pasteNullText:  ui.NewSignal("NULL"),
	}
	a.Dialogs().clip.set(f)
}

func (f *clipForm) copyOpts() settings.CopyOptions {
	return settings.CopyOptions{
		Delimiter:  delimiterRunes[f.delim.Peek()],
		Header:     f.copyHeader.Peek(),
		RowNumbers: f.copyRowNumbers.Peek(),
		QuoteAll:   f.copyQuoteAll.Peek(),
		NullText:   f.copyNullText.Peek(),
	}
}

func (f *clipForm) pasteOptions() pasteOptions {
	return pasteOptions{
		Delimiter: delimiterRunes[f.delim.Peek()],
		Header:    f.pasteHeader.Peek(),
		Insert:    f.pasteInsert.Peek(),
		NullText:  f.pasteNullText.Peek(),
	}
}

// pasteInto pastes the clipboard into a grid, saying how it went.
func pasteInto(a Host, g *Grid, src *Source, text string, opt pasteOptions) {
	rows, err := parseClipboard(text, opt)
	if err == nil {
		var n int
		n, err = g.paste(src, rows, opt)
		if err == nil {
			a.Toast(fmt.Sprintf("Pasted %d cells: review them before applying", n), "", nil)
		}
	}
	if err != nil {
		a.ShowReport(widgets.ErrorReportOf("Could not paste", err))
	}
}

func clipView(a Host, f *clipForm) {
	c := ui.Current()
	title := "Advanced Copy"
	if f.paste {
		title = "Advanced Paste"
	}
	widgets.Modal(f.open, widgets.DialogSmall, func() {
		ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle(title)
			ui.Form(func() {
				ui.Field("Delimiter", func() {
					ui.Segmented(f.delim, delimiterLabels...).Label("Delimiter").AutoFocus()
				})
				if f.paste {
					ui.Field("", func() {
						ui.Checkbox(f.pasteHeader, "The first row names the columns")
					})
					ui.Field("", func() {
						ui.Checkbox(f.pasteInsert, "Add as new rows")
					})
					ui.Field("NULL text", func() {
						ui.TextInput(f.pasteNullText).Style(style.Font(widgets.MonoFont))
					}).
						Description("A cell with exactly this text is NULL.")
					return
				}
				ui.Field("", func() {
					ui.Checkbox(f.copyHeader, "Column names first")
				})
				ui.Field("", func() {
					ui.Checkbox(f.copyRowNumbers, "Row numbers")
				})
				ui.Field("", func() {
					ui.Checkbox(f.copyQuoteAll, "Quote every value")
				})
				ui.Field("NULL text", func() {
					ui.TextInput(f.copyNullText).Style(style.Font(widgets.MonoFont))
				})
			})
			if f.paste {
				ui.Text("Pasted cells are pending changes: review them as SQL before they are applied.").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
			}
			label := "Copy"
			if f.paste {
				label = "Paste"
			}
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Justify(style.End)).Children(func() {
				ui.Button("Cancel").OnClick(func() {
					f.dismiss.AllowClose()
					f.open.Set(false)
				})
				widgets.OnConfirm(ui.PrimaryButton(label), func() {
					f.dismiss.AllowClose()
					f.open.Set(false)
					if f.paste {
						pasteInto(a, f.g, f.src, c.Clipboard().Text(), f.pasteOptions())
						return
					}
					cp := f.copyOpts()
					a.Settings().AdvancedCopy = cp
					a.SaveSettings()
					a.WriteClipboard(f.g.copyAdvanced(f.src, cp))
					c.Toast("Copied")
				})
			})
		})
	})
	f.dismiss.Keep(f.open, func() any {
		return struct {
			delim int
			copy  settings.CopyOptions
			paste pasteOptions
		}{f.delim.Peek(), f.copyOpts(), f.pasteOptions()}
	}, nil)
}

// copyText writes the chosen cells in a "Copy as" format.
func (g *Grid) copyText(a Host, src *Source, format string) string {
	if format == "text" {
		return g.plainTextColumns(a, src, g.selectedRows(src), g.selectedCols(src), maxCopyRows)
	}
	return g.copySelection(src, export.Format(format), true)
}

// maskedSingleCell reports whether the selection is a single non-NULL cell
// in a masked column, returning its column index when true.
func (g *Grid) maskedSingleCell(src *Source) (int, bool) {
	rows, cols := g.selectedRows(src), g.selectedCols(src)
	if len(rows) != 1 || len(cols) != 1 || !g.isMasked(cols[0]) {
		return -1, false
	}
	v, _ := g.value(src, rows[0], cols[0])
	if v == nil || v == unset || v == db.Default {
		return -1, false
	}
	return cols[0], true
}

// copyToClipboard writes the selected cells to the clipboard, refusing with
// a toast when copying a single non-NULL cell from a masked column.
func (g *Grid) copyToClipboard(a Host, src *Source, f export.Format, header bool) {
	if !header && f == export.TSV {
		if col, blocked := g.maskedSingleCell(src); blocked {
			g.toastMasked(a, src, col, "copy")
			return
		}
	}
	a.WriteClipboard(g.copySelection(src, f, header))
}

// blockData returns the names of columns and the values of rows in them.
func (g *Grid) blockData(src *Source, rows, cols []int) ([]string, [][]any) {
	names := lists.Map(cols, func(col int) string { return src.Cols[col].Name })
	data := make([][]any, 0, len(rows))
	for _, r := range rows {
		data = append(data, lists.Map(cols, func(col int) any { return g.visibleValue(src, r, col) }))
	}
	return names, data
}

// copyInList writes the distinct values of a block of one column as a
// SQL condition, column IN (...); ok is false for any other block.
func (g *Grid) copyInList(src *Source) (string, bool) {
	cols := g.selectedCols(src)
	if len(cols) != 1 {
		return "", false
	}
	e := g.SQLOpts.Engine
	quote := g.SQLOpts.Quote
	if quote == nil {
		quote = db.DialectOf(db.DuckDB).Quote
	}
	seen := map[string]bool{}
	var vals []any
	for _, r := range g.selectedRows(src) {
		v := g.visibleValue(src, r, cols[0])
		if lit := db.Literal(e, v); !seen[lit] {
			seen[lit] = true
			vals = append(vals, v)
		}
	}
	return db.ConditionSQL(e, quote(src.Cols[cols[0]].Name), "in", vals), true
}

// copyValuesList writes the block's values as SQL literals, row by row.
func (g *Grid) copyValuesList(src *Source) string {
	_, data := g.blockData(src, g.selectedRows(src), g.selectedCols(src))
	var lits []string
	for _, row := range data {
		for _, v := range row {
			lits = append(lits, db.Literal(g.SQLOpts.Engine, v))
		}
	}
	return strings.Join(lits, ", ")
}

// maxCopyRows is how many rows a plain-text copy writes.
const maxCopyRows = 100000

// openWith opens the rows in the system's app for CSV files, as a
// spreadsheet, through a file of the user's own.
func (g *Grid) openWith(a Host, src *Source) {
	path, n, err := g.spreadsheetFile(src)
	if err != nil {
		a.ShowReport(widgets.ErrorReportOf("Could not open the rows", err))
		return
	}
	if g.Exported != nil {
		g.Exported("opened as CSV in the system's app: "+path, n)
	}
	host.OpenPath(a, "Could not open the rows", path)
}

// spreadsheetDir holds the files opened in the spreadsheet app; tests
// set it to a folder of their own.
var spreadsheetDir = os.TempDir()

// spreadsheetPrefix starts the name of each file opened in the
// spreadsheet app.
const spreadsheetPrefix = "dgopher-open-"

// spreadsheetFileAge is how long a file opened in the spreadsheet app is
// kept: the app may read it after DGopher hands it over, even after
// DGopher quits.
const spreadsheetFileAge = 24 * time.Hour

// spreadsheetFile writes the rows as the grid shows them to a new CSV
// file, with formulas guarded, and returns its path and how many rows it
// holds. It first removes the files it wrote a day or more ago.
func (g *Grid) spreadsheetFile(src *Source) (path string, n int, err error) {
	removeOldSpreadsheetFiles()
	names, rows := g.shownRows(src)
	f, err := os.CreateTemp(spreadsheetDir, spreadsheetPrefix+"*.csv")
	if err != nil {
		return "", 0, err
	}
	path = f.Name()
	w, err := export.NewWriter(f, export.CSV, names, export.Options{Header: true, FormulaGuard: true})
	for _, r := range rows {
		if err != nil {
			break
		}
		err = w.Write(r)
	}
	if w != nil {
		if cerr := w.Close(); err == nil {
			err = cerr
		}
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
		return "", 0, err
	}
	return path, len(rows), err
}

func removeOldSpreadsheetFiles() {
	entries, err := os.ReadDir(spreadsheetDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), spreadsheetPrefix) || !strings.HasSuffix(e.Name(), ".csv") {
			continue
		}
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() && time.Since(info.ModTime()) >= spreadsheetFileAge {
			os.Remove(filepath.Join(spreadsheetDir, e.Name()))
		}
	}
}

// shownRows are the rows as the grid shows them: in its order, through
// its filters, with their pending changes, without the rows marked for
// deletion; and the names of the columns shown.
func (g *Grid) shownRows(src *Source) (names []string, rows [][]any) {
	var cols []int
	for col, c := range src.Cols {
		if !g.hidden[col] {
			cols = append(cols, col)
			names = append(names, c.Name)
		}
	}
	for _, r := range g.ViewOrder(src) {
		if g.edits != nil && g.edits.deleted[r] {
			continue
		}
		rows = append(rows, lists.Map(cols, func(col int) any { return g.visibleValue(src, r, col) }))
	}
	return names, rows
}
