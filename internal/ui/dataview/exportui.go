package dataview

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/export"
	"dgopher/internal/project"
	"dgopher/internal/safety"
	"dgopher/internal/settings"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// ExportSource is what an export writes: the rows of a statement it runs
// again on a session of its own, or the rows already read.
type ExportSource struct {
	Conn     *connection.Conn
	Database string
	// Schema qualifies the table of SQL INSERTs, "" for none.
	Schema string
	// Name names the files, and the table of SQL INSERTs.
	Name string
	SQL  string
	Args []any
	Cols []db.ColumnInfo
	// RowsRead are the rows read so far, nil when there are none.
	RowsRead func() [][]any
	Read     int
	// OnSession, when set, lends the session the rows came from, for the
	// statement to run again where it sees that session's schema,
	// temporary tables and transaction, as the rows shown did. It returns
	// the session and what to call once done with it; or a nil session to
	// run on one of the export's own, as before any statement made one;
	// or why it cannot lend it now.
	OnSession func() (sess *db.Session, done func(), why string)
}

// exportState is the export dialog.
type exportState struct {
	open bool
	src  ExportSource
	// rerun is why the statement cannot run again, "" when it can.
	rerun string
	all   bool // every row, running the statement again; else the rows read
	// limited stops a statement run again after limit rows.
	limited bool
	limit   float64

	format    string
	delim     int
	quote     int // the quote character: 0 for ", 1 for '
	quoteAll  bool
	header    bool
	nullText  string
	bom       bool
	guard     bool
	schema    string
	table     string
	perInsert float64

	clipboard  bool
	folder     string
	pattern    string
	openFolder bool

	// tables, when set, are the tables of a schema to choose from, each
	// exported to a file of its own; src is the first.
	tables []exportTable
	title  string
	filter string

	running bool
	written atomic.Int64
	current atomic.Int64 // the index of the source being exported
	cancel  context.CancelFunc
	err     string
	dismiss widgets.DismissGuard
}

// exportInputs are what the user sets in the export dialog
// (widgets.DismissGuard).
type exportInputs struct {
	all, limited                                        bool
	limit, perInsert                                    float64
	format, nullText, schema, table, folder, pattern    string
	delim, quote                                        int
	quoteAll, header, bom, guard, clipboard, openFolder bool
	chosen                                              []bool
}

func (x *exportState) inputs() exportInputs {
	chosen := make([]bool, len(x.tables))
	for i, t := range x.tables {
		chosen[i] = t.chosen
	}
	return exportInputs{x.all, x.limited, x.limit, x.perInsert, x.format, x.nullText, x.schema, x.table, x.folder, x.pattern,
		x.delim, x.quote, x.quoteAll, x.header, x.bom, x.guard, x.clipboard, x.openFolder, chosen}
}

// exportTable is a table the user may choose to export.
type exportTable struct {
	src    ExportSource
	chosen bool
}

// chosen is the sources of the tables chosen, or the one source.
func (x *exportState) chosen() []ExportSource {
	if x.tables == nil {
		return []ExportSource{x.src}
	}
	var out []ExportSource
	for _, t := range x.tables {
		if t.chosen {
			out = append(out, t.src)
		}
	}
	return out
}

const defaultExportPattern = "${table}_${timestamp}"

func OpenExport(a Host, src ExportSource) {
	p := a.Settings().Export
	x := &exportState{open: true, src: src, format: cmp.Or(p.Format, string(export.CSV)), folder: p.Folder, pattern: cmp.Or(p.Pattern, defaultExportPattern),
		openFolder: p.OpenFolder, header: true, guard: p.FormulaGuard, schema: src.Schema, table: src.Name, perInsert: 1, delim: delimiterIndex(','),
		limited: p.Limit() > 0, limit: cmp.Or(float64(p.Limit()), settings.DefaultExportRowLimit)}
	if x.folder == "" {
		x.folder, _ = mygo.App.Path(mygo.PathDownloads)
	}
	x.rerun = rerunReason(src)
	x.all = x.rerun == ""
	x.title = "Export " + src.Name
	a.Dialogs().export = x
}

// OpenExportTables opens the export of tables, each a source reading all
// its rows, to choose from: those chosen is true for are chosen first.
func OpenExportTables(a Host, title string, srcs []ExportSource, chosen []bool) {
	if len(srcs) == 0 {
		return
	}
	OpenExport(a, srcs[0])
	x := a.Dialogs().export
	x.title = title
	x.tables = make([]exportTable, len(srcs))
	for i, src := range srcs {
		x.tables[i] = exportTable{src: src, chosen: chosen[i]}
	}
}

// rerunReason says why an export cannot run its statement again for
// every row: only a read safety.CheckRead lets run unasked.
func rerunReason(src ExportSource) string {
	if strings.TrimSpace(src.SQL) == "" {
		return "There is no statement to run again."
	}
	_, err := safety.CheckRead(&src.Conn.Config, src.SQL)
	if err == nil {
		return ""
	}
	var r *safety.ReadRefusal
	if !errors.As(err, &r) {
		return err.Error()
	}
	switch r.Kind {
	case safety.NotOneStatement:
		return "It holds more than one statement: it is not run again for an export."
	case safety.NotARead:
		return r.Analysis.Verb + " changes the database: it is not run again for an export."
	case safety.PolicyBlocks:
		return r.Verdict.Blocked
	default:
		return "It needs your confirmation first: it is not run again for an export."
	}
}

// expandPattern names an export's file from its pattern.
func expandPattern(pattern, table, connection string, now time.Time) string {
	clean := func(s string) string {
		return strings.Map(func(r rune) rune {
			if strings.ContainsRune(project.ForbiddenInFileNames, r) || r < ' ' {
				return '_'
			}
			return r
		}, s)
	}
	name := strings.NewReplacer("${table}", table, "${connection}", connection,
		"${timestamp}", now.Format("20060102-150405"), "${date}", now.Format("2006-01-02")).Replace(pattern)
	return clean(name)
}

func (x *exportState) options() export.Options {
	opt := export.Options{Header: x.header, NullText: x.nullText, BOM: x.bom, FormulaGuard: x.guard, Schema: x.schema, Table: x.table, RowsPerInsert: int(x.perInsert),
		Engine: x.src.Conn.Config.Engine}
	if x.src.Conn.DB() != nil {
		opt.Quote = x.src.Conn.DB().Dialect.Quote
	}
	if export.Format(x.format) == export.CSV {
		opt.Delimiter = delimiterRunes[x.delim]
		opt.QuoteChar, opt.QuoteAlways = []rune{'"', '\''}[x.quote], x.quoteAll
	}
	return opt
}

// pathOf is the file a source named name is exported to.
func (x *exportState) pathOf(name string) string {
	f := export.Format(x.format)
	return filepath.Join(db.ExpandPath(x.folder), expandPattern(x.pattern, name, x.src.Conn.Config.Name, time.Now())+"."+f.Extension())
}

// fileNameProblem says why the sources cannot each have a file of their
// own, "" when they can: tables sharing a file would write over each other.
func (x *exportState) fileNameProblem(srcs []ExportSource) string {
	if x.clipboard || len(srcs) < 2 {
		return ""
	}
	if !strings.Contains(x.pattern, "${table}") {
		return "With more than one table, the file name needs ${table}, for each table to have a file of its own."
	}
	now, ext := time.Now(), "."+export.Format(x.format).Extension()
	seen := map[string]string{}
	for _, src := range srcs {
		name := expandPattern(x.pattern, src.Name, x.src.Conn.Config.Name, now)
		if other, ok := seen[name]; ok {
			return fmt.Sprintf("%s and %s would both write %s: choose one of them only.", other, src.Name, name+ext)
		}
		seen[name] = src.Name
	}
	return ""
}

func ExportView(a Host, c *ui.Context) {
	x := a.Dialogs().export
	th := c.Theme()
	f := export.Format(x.format)
	many := x.tables != nil
	if export.NeedsFile(f) || many {
		x.clipboard = false
	}
	chosen := x.chosen()
	example := x.src // the source the file name shows for
	if len(chosen) > 0 {
		example = chosen[0]
	}
	nameProblem := x.fileNameProblem(chosen)
	dlg := widgets.Modal(c, &x.open, widgets.DialogMedium, func() {
		ui.Column(c).Gap(12).Children(func() {
			widgets.DialogTitle(c, x.title).SingleLine()
			if many {
				exportTablesView(c, x, len(chosen))
			}
			ui.Form(c, func() {
				exportFormatField(c, x)
				exportFormatOptions(c, x, f, many)
				if !many {
					exportRowsField(c, x)
				}
				if x.all {
					exportLimitField(c, x, f, many)
				}
				if !many {
					ui.Field(c, "Output", func() {
						ui.Checkbox(c, &x.clipboard, "Copy to the clipboard instead of a file").Disabled(export.NeedsFile(f))
					})
				}
				if !x.clipboard {
					exportFileFields(a, c, x, example, nameProblem)
				}
			})
			if x.err != "" {
				ui.Text(c, x.err).TextColor(th.Danger).Selectable()
			}
			exportButtons(a, c, x, len(chosen), nameProblem)
		})
	})
	x.dismiss.Keep(c, dlg, &x.open, x.inputs(), x.running)
	if !x.open && a.Dialogs().export == x {
		if x.cancel != nil {
			x.cancel()
		}
		a.Dialogs().export = nil
	}
}

// exportFormatField chooses the format the export writes.
func exportFormatField(c *ui.Context, x *exportState) {
	formats := export.Formats()
	labels := make([]string, len(formats))
	label := ""
	for i, f := range formats {
		labels[i] = f.Label()
		if string(f) == x.format {
			label = labels[i]
		}
	}
	ui.Field(c, "Format", func() {
		if ui.Select(c, &label, labels).Label("Format").AutoFocus().Changed() {
			x.format = string(formats[slices.Index(labels, label)])
		}
	})
}

// exportFormatOptions are the fields of the options of format f.
func exportFormatOptions(c *ui.Context, x *exportState, f export.Format, many bool) {
	switch f {
	case export.CSV:
		ui.Field(c, "Delimiter", func() { ui.Segmented(c, &x.delim, delimiterLabels...).Label("Delimiter") })
		ui.Field(c, "Quote", func() {
			ui.Row(c).Gap(10).Children(func() {
				ui.Segmented(c, &x.quote, `"`, "'").Label("Quote character")
				ui.Checkbox(c, &x.quoteAll, "Quote every value")
			})
		})
		fallthrough
	case export.TSV, export.Markdown:
		ui.Field(c, "", func() { ui.Checkbox(c, &x.header, "Column names first") })
		ui.Field(c, "NULL as", func() { ui.TextInput(c, &x.nullText).Placeholder("empty").Font(widgets.MonoFont) })
		ui.Field(c, "", func() { ui.Checkbox(c, &x.bom, "Byte order mark, for Excel") })
		if f != export.Markdown {
			ui.Field(c, "", func() { ui.Checkbox(c, &x.guard, "Guard against spreadsheet formulas") }).
				Description("Text starting with =, +, -, @, a tab or a line break, or their full-width forms, gets a ' first, so that a spreadsheet shows it rather than runs it.")
		}
	case export.SQL:
		if !many {
			ui.Field(c, "Schema", func() { ui.TextInput(c, &x.schema).Placeholder("none").Font(widgets.MonoFont) })
			ui.Field(c, "Table", func() { ui.TextInput(c, &x.table).Font(widgets.MonoFont) })
		}
		ui.Field(c, "Rows per INSERT", func() { ui.NumberInput(c, &x.perInsert, 1, 1000, 10) })
	case export.XLSX:
		if !many {
			ui.Field(c, "Sheet", func() { ui.TextInput(c, &x.table) })
		}
		ui.Field(c, "", func() { ui.Checkbox(c, &x.header, "Column names first") })
		ui.Field(c, "NULL as", func() { ui.TextInput(c, &x.nullText).Placeholder("an empty cell").Font(widgets.MonoFont) })
	case export.Parquet, export.DuckDBFile:
		if !many {
			ui.Field(c, "Table", func() { ui.TextInput(c, &x.table).Font(widgets.MonoFont) }).Description("Written through DuckDB, with the columns' types.")
		}
	}
}

// exportLimitField caps the rows a statement run again is read for.
func exportLimitField(c *ui.Context, x *exportState, f export.Format, many bool) {
	pal := widgets.PaletteOf(c)
	note := "Reading stops there, and the export says so."
	if many {
		note = "Reading each table stops there, and the export says so."
	}
	if f == export.XLSX {
		note += fmt.Sprintf(" An Excel sheet holds at most %d rows below its header.", export.ExcelMaxRows)
	}
	ui.Field(c, "Limit", func() {
		ui.Row(c).Gap(8).Children(func() {
			ui.Checkbox(c, &x.limited, "At most")
			ui.NumberInput(c, &x.limit, 1, 1e9, 10000).Label("Most rows").Disabled(!x.limited)
			ui.Text(c, "rows").TextColor(pal.Muted)
		})
	}).Description(note)
}

// exportFileFields choose the folder and the name of the files written.
func exportFileFields(a Host, c *ui.Context, x *exportState, example ExportSource, nameProblem string) {
	ui.Field(c, "Folder", func() {
		ui.Row(c).Gap(6).Children(func() {
			ui.TextInput(c, &x.folder).Grow(1).Font(widgets.MonoFont).FontSize(widgets.TextBody)
			if ui.Button(c, "Choose…").Clicked() {
				opts := mygo.OpenDialogOptions{Title: "Export to", Directory: true, CreateDirectories: true}
				widgets.ChoosePath(host.FileDialog(a), opts, func(path string) { x.folder = path })
			}
		})
	})
	ui.Field(c, "File name", func() {
		ui.TextInput(c, &x.pattern).Font(widgets.MonoFont).FontSize(widgets.TextBody)
	}).Description(x.pathOf(example.Name) + "   (${table}, ${connection}, ${timestamp}, ${date})").Error(nameProblem)
	ui.Field(c, "", func() { ui.Checkbox(c, &x.openFolder, "Show the file when done") })
}

// exportButtons are the dialog's progress, Cancel and Export.
func exportButtons(a Host, c *ui.Context, x *exportState, chosen int, nameProblem string) {
	pal := widgets.PaletteOf(c)
	many := x.tables != nil
	ui.Row(c).Gap(8).Children(func() {
		if x.running {
			progress := widgets.Count(x.written.Load(), "row") + " written…"
			if many {
				progress = fmt.Sprintf("Table %d of %d · ", x.current.Load()+1, chosen) + progress
			}
			ui.Text(c, progress).FontSize(widgets.TextSmall).TextColor(pal.Muted)
			c.After(200 * time.Millisecond)
		}
		ui.Spacer(c)
		if ui.Button(c, "Cancel").Clicked() {
			if x.running && x.cancel != nil {
				x.cancel()
			} else {
				x.open = false
			}
		}
		why := cmp.Or(widgets.When(x.running, "The export is running"), widgets.When(chosen == 0, "Choose what to export first"), nameProblem,
			widgets.When(!x.all && x.src.RowsRead == nil, "The rows read are no longer kept: export every row"))
		if widgets.ActivatedUnless(c, ui.PrimaryButton(c, "Export"), why) {
			runExport(a, x)
		}
	})
}

// exportTablesView chooses the tables to export.
func exportTablesView(c *ui.Context, x *exportState, chosen int) {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	filter := strings.ToLower(strings.TrimSpace(x.filter))
	var shown []int
	for i, t := range x.tables {
		if filter == "" || strings.Contains(strings.ToLower(t.src.Name), filter) {
			shown = append(shown, i)
		}
	}
	ui.Row(c).Gap(8).Children(func() {
		widgets.SearchBox(c, &x.filter, "Filter tables", 0).Grow(1)
		if widgets.Clicked(ui.Button(c, "All"), widgets.When(x.running, "The export is running")) {
			for _, i := range shown {
				x.tables[i].chosen = true
			}
		}
		if widgets.Clicked(ui.Button(c, "None"), widgets.When(x.running, "The export is running")) {
			for _, i := range shown {
				x.tables[i].chosen = false
			}
		}
	})
	ui.Scroll(c).Height(180).Border(1, th.Border).Radius(widgets.RadiusMedium).Children(func() {
		ui.Column(c).Padding(4).Children(func() {
			for _, i := range shown {
				t := &x.tables[i]
				ui.Checkbox(c.Key(fmt.Sprint("table-", i)), &t.chosen, t.src.Name).Disabled(x.running).Padding(3, 6)
			}
		})
	})
	ui.Text(c, fmt.Sprintf("%d of %d chosen, each to a file of its own", chosen, len(x.tables))).FontSize(widgets.TextSmall).TextColor(pal.Muted)
}

// exportRowsField chooses between running the statement again and the
// rows read.
func exportRowsField(c *ui.Context, x *exportState) {
	pal := widgets.PaletteOf(c)
	ui.Field(c, "Rows", func() {
		ui.Column(c).Gap(4).Children(func() {
			where := "on a session of its own"
			if x.src.OnSession != nil {
				where = "on the editor's session, which sees what the rows shown saw"
			}
			ui.Radio(c, &x.all, true, "Run the statement again, "+where).Disabled(x.rerun != "")
			if x.src.RowsRead != nil {
				ui.Radio(c, &x.all, false, fmt.Sprintf("The %d rows read", x.src.Read))
			}
			if x.rerun != "" {
				ui.Text(c, x.rerun).FontSize(widgets.TextSmall).TextColor(pal.Muted)
			}
		})
	})
}
