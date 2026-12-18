package dataview

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/export"
	"dgopher/internal/settings"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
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
	open *ui.Signal[bool]
	src  ExportSource
	// rerun is why the statement cannot run again, "" when it can.
	rerun string
	all   *ui.Signal[bool] // every row, running the statement again; else the rows read
	// limited stops a statement run again after limit rows.
	limited *ui.Signal[bool]
	limit   *ui.Signal[float64]

	format      *ui.Signal[string]
	formatLabel *ui.Signal[string]
	delim       *ui.Signal[int]
	quote       *ui.Signal[int] // the quote character: 0 for ", 1 for '
	quoteAll    *ui.Signal[bool]
	header      *ui.Signal[bool]
	nullText    *ui.Signal[string]
	bom         *ui.Signal[bool]
	guard       *ui.Signal[bool]
	schema      *ui.Signal[string]
	table       *ui.Signal[string]
	perInsert   *ui.Signal[float64]

	clipboard  *ui.Signal[bool]
	folder     *ui.Signal[string]
	pattern    *ui.Signal[string]
	openFolder *ui.Signal[bool]

	// tables, when set, are the tables of a schema to choose from, each
	// exported to a file of its own; src is the first.
	tables []exportTable
	title  string
	filter *ui.Signal[string]

	running  *ui.Signal[bool]
	written  atomic.Int64
	current  atomic.Int64 // the index of the source being exported
	progress *ui.Signal[string]
	cancel   context.CancelFunc
	err      *ui.Signal[string]
	dismiss  widgets.DismissGuard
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
		chosen[i] = t.chosen.Peek()
	}
	return exportInputs{
		x.all.Peek(), x.limited.Peek(), x.limit.Peek(), x.perInsert.Peek(),
		x.format.Peek(), x.nullText.Peek(), x.schema.Peek(), x.table.Peek(), x.folder.Peek(), x.pattern.Peek(),
		x.delim.Peek(), x.quote.Peek(), x.quoteAll.Peek(), x.header.Peek(), x.bom.Peek(), x.guard.Peek(),
		x.clipboard.Peek(), x.openFolder.Peek(), chosen,
	}
}

// exportTable is a table the user may choose to export.
type exportTable struct {
	src    ExportSource
	chosen *ui.Signal[bool]
}

// chosen is the sources of the tables chosen, or the one source.
func (x *exportState) chosen() []ExportSource {
	return x.chosenWith(false)
}

func (x *exportState) chosenWith(track bool) []ExportSource {
	if x.tables == nil {
		return []ExportSource{x.src}
	}
	var out []ExportSource
	for _, t := range x.tables {
		on := t.chosen.Peek()
		if track {
			on = t.chosen.Get()
		}
		if on {
			out = append(out, t.src)
		}
	}
	return out
}

const defaultExportPattern = "${table}_${timestamp}"

func newExportState(a Host, src ExportSource) *exportState {
	p := a.Settings().Export
	fmtStr := cmp.Or(p.Format, string(export.CSV))
	folder := p.Folder
	if folder == "" {
		folder, _ = mygo.App.Path(mygo.PathDownloads)
	}
	rerun := rerunReason(src)
	return &exportState{
		open:        ui.NewSignal(true),
		src:         src,
		rerun:       rerun,
		all:         ui.NewSignal(rerun == ""),
		limited:     ui.NewSignal(p.Limit() > 0),
		limit:       ui.NewSignal(cmp.Or(float64(p.Limit()), settings.DefaultExportRowLimit)),
		format:      ui.NewSignal(fmtStr),
		formatLabel: ui.NewSignal(export.Format(fmtStr).Label()),
		delim:       ui.NewSignal(delimiterIndex(',')),
		quote:       ui.NewSignal(0),
		quoteAll:    ui.NewSignal(false),
		header:      ui.NewSignal(true),
		nullText:    ui.NewSignal(""),
		bom:         ui.NewSignal(false),
		guard:       ui.NewSignal(p.FormulaGuard),
		schema:      ui.NewSignal(src.Schema),
		table:       ui.NewSignal(src.Name),
		perInsert:   ui.NewSignal(float64(1)),
		clipboard:   ui.NewSignal(false),
		folder:      ui.NewSignal(folder),
		pattern:     ui.NewSignal(cmp.Or(p.Pattern, defaultExportPattern)),
		openFolder:  ui.NewSignal(p.OpenFolder),
		title:       "Export " + src.Name,
		filter:      ui.NewSignal(""),
		running:     ui.NewSignal(false),
		progress:    ui.NewSignal(""),
		err:         ui.NewSignal(""),
	}
}

func OpenExport(a Host, src ExportSource) {
	a.Dialogs().export.set(newExportState(a, src))
}

// OpenExportTables opens the export of tables, each a source reading all
// its rows, to choose from: those chosen is true for are chosen first.
func OpenExportTables(a Host, title string, srcs []ExportSource, chosen []bool) {
	if len(srcs) == 0 {
		return
	}
	x := newExportState(a, srcs[0])
	x.title = title
	x.tables = make([]exportTable, len(srcs))
	for i, src := range srcs {
		x.tables[i] = exportTable{src: src, chosen: ui.NewSignal(chosen[i])}
	}
	a.Dialogs().export.set(x)
}

func (x *exportState) options() export.Options {
	opt := export.Options{
		Header: x.header.Peek(), NullText: x.nullText.Peek(), BOM: x.bom.Peek(), FormulaGuard: x.guard.Peek(),
		Schema: x.schema.Peek(), Table: x.table.Peek(), RowsPerInsert: int(x.perInsert.Peek()),
		Engine: x.src.Conn.Config.Engine,
	}
	if x.src.Conn.DB() != nil {
		opt.Quote = x.src.Conn.DB().Dialect.Quote
	}
	if export.Format(x.format.Peek()) == export.CSV {
		opt.Delimiter = delimiterRunes[x.delim.Peek()]
		opt.QuoteChar, opt.QuoteAlways = []rune{'"', '\''}[x.quote.Peek()], x.quoteAll.Peek()
	}
	return opt
}

// pathOf is the file a source named name is exported to.
func (x *exportState) pathOf(name string) string {
	f := export.Format(x.format.Peek())
	return filepath.Join(db.ExpandPath(x.folder.Peek()), expandPattern(x.pattern.Peek(), name, x.src.Conn.Config.Name, time.Now())+"."+f.Extension())
}

func (x *exportState) pathOfTracked(a Host, name string) string {
	a.TrackConn(x.src.Conn)
	f := export.Format(x.format.Get())
	return filepath.Join(db.ExpandPath(x.folder.Get()), expandPattern(x.pattern.Get(), name, x.src.Conn.Config.Name, time.Now())+"."+f.Extension())
}

// fileNameProblem says why the sources cannot each have a file of their
// own, "" when they can: tables sharing a file would write over each other.
func (x *exportState) fileNameProblem(srcs []ExportSource) string {
	return x.fileNameProblemWith(srcs, x.clipboard.Peek(), x.pattern.Peek(), x.format.Peek())
}

func (x *exportState) fileNameProblemWith(srcs []ExportSource, toClip bool, pattern, format string) string {
	if toClip || len(srcs) < 2 {
		return ""
	}
	if !strings.Contains(pattern, "${table}") {
		return "With more than one table, the file name needs ${table}, for each table to have a file of its own."
	}
	now, ext := time.Now(), "."+export.Format(format).Extension()
	seen := map[string]string{}
	for _, src := range srcs {
		name := expandPattern(pattern, src.Name, x.src.Conn.Config.Name, now)
		if other, ok := seen[name]; ok {
			return fmt.Sprintf("%s and %s would both write %s: choose one of them only.", other, src.Name, name+ext)
		}
		seen[name] = src.Name
	}
	return ""
}

func ExportView(a Host) {
	mountSlot(&a.Dialogs().export, func(x *exportState) *ui.Signal[bool] { return x.open }, func(x *exportState) {
		exportDialogView(a, x)
	}, func(x *exportState) {
		if x.cancel != nil {
			x.cancel()
		}
	})
}

func exportDialogView(a Host, x *exportState) {
	many := x.tables != nil
	nameProblem := func() string {
		a.TrackConn(x.src.Conn)
		chosen := x.chosenWith(true)
		return x.fileNameProblemWith(chosen, x.clipboard.Get(), x.pattern.Get(), x.format.Get())
	}
	// Keep clipboard cleared whenever the chosen format requires a file or multiple tables are exported.
	ui.Watch(x.format.Get, func(fmtStr, _ string) {
		if (export.NeedsFile(export.Format(fmtStr)) || many) && x.clipboard.Peek() {
			x.clipboard.Set(false)
		}
	})
	widgets.Modal(x.open, widgets.DialogMedium, func() {
		ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle(x.title).Style(style.SingleLine(true))
			if many {
				exportTablesView(x)
			}
			ui.Form(func() {
				exportFormatField(x)
				ui.DynamicOn(x.format.Get, func(fmtStr string) {
					exportFormatOptions(x, export.Format(fmtStr), many)
				})
				if !many {
					exportRowsField(x)
				}
				ui.Show(x.all, func() {
					exportLimitField(x, many)
				})
				if !many {
					ui.Field("Output", func() {
						ui.Checkbox(x.clipboard, "Copy to the clipboard instead of a file").Disabled(func() bool {
							return export.NeedsFile(export.Format(x.format.Get()))
						})
					})
				}
				ui.Show(func() bool { return !x.clipboard.Get() }, func() {
					exportFileFields(a, x, nameProblem)
				})
			})
			ui.Show(func() bool { return x.err.Get() != "" }, func() {
				widgets.FormError(x.err).Selectable()
			})
			exportButtons(a, x, nameProblem)
		})
	})
	x.dismiss.Keep(x.open, func() any { return x.inputs() }, x.running.Peek)
}

// exportFormatField chooses the format the export writes.
func exportFormatField(x *exportState) {
	formats := export.Formats()
	labels := make([]string, len(formats))
	for i, f := range formats {
		labels[i] = f.Label()
	}
	ui.Field("Format", func() {
		ui.Select(x.formatLabel, labels).Label("Format").AutoFocus().OnChange(func() {
			if idx := slices.Index(labels, x.formatLabel.Peek()); idx >= 0 {
				x.format.Set(string(formats[idx]))
			}
		})
	})
}

// exportFormatOptions are the fields of the options of format f.
func exportFormatOptions(x *exportState, f export.Format, many bool) {
	switch f {
	case export.CSV:
		ui.Field("Delimiter", func() {
			ui.Segmented(x.delim, delimiterLabels...).Label("Delimiter")
		})
		ui.Field("Quote", func() {
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
				ui.Segmented(x.quote, `"`, "'").Label("Quote character")
				ui.Checkbox(x.quoteAll, "Quote every value")
			})
		})
		fallthrough
	case export.TSV, export.Markdown:
		ui.Field("", func() {
			ui.Checkbox(x.header, "Column names first")
		})
		ui.Field("NULL as", func() {
			ui.TextInput(x.nullText).Placeholder("empty").Style(style.Font(widgets.MonoFont))
		})
		ui.Field("", func() {
			ui.Checkbox(x.bom, "Byte order mark, for Excel")
		})
		if f != export.Markdown {
			ui.Field("", func() {
				ui.Checkbox(x.guard, "Guard against spreadsheet formulas")
			}).
				Description("Text starting with =, +, -, @, a tab or a line break, or their full-width forms, gets a ' first, so that a spreadsheet shows it rather than runs it.")
		}
	case export.SQL:
		if !many {
			ui.Field("Schema", func() {
				ui.TextInput(x.schema).Placeholder("none").Style(style.Font(widgets.MonoFont))
			})
			ui.Field("Table", func() {
				ui.TextInput(x.table).Style(style.Font(widgets.MonoFont))
			})
		}
		ui.Field("Rows per INSERT", func() {
			ui.NumberInput(x.perInsert, 1, 1000, 10)
		})
	case export.XLSX:
		if !many {
			ui.Field("Sheet", func() {
				ui.TextInput(x.table)
			})
		}
		ui.Field("", func() {
			ui.Checkbox(x.header, "Column names first")
		})
		ui.Field("NULL as", func() {
			ui.TextInput(x.nullText).Placeholder("an empty cell").Style(style.Font(widgets.MonoFont))
		})
	case export.Parquet, export.DuckDBFile:
		if !many {
			ui.Field("Table", func() {
				ui.TextInput(x.table).Style(style.Font(widgets.MonoFont))
			}).Description("Written through DuckDB, with the columns' types.")
		}
	}
}

// exportLimitField caps the rows a statement run again is read for.
func exportLimitField(x *exportState, many bool) {
	note := func() string {
		n := "Reading stops there, and the export says so."
		if many {
			n = "Reading each table stops there, and the export says so."
		}
		if export.Format(x.format.Get()) == export.XLSX {
			n += fmt.Sprintf(" An Excel sheet holds at most %d rows below its header.", export.ExcelMaxRows)
		}
		return n
	}
	ui.Field("Limit", func() {
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
			ui.Checkbox(x.limited, "At most")
			ui.NumberInput(x.limit, 1, 1e9, 10000).Label("Most rows").Disabled(func() bool { return !x.limited.Get() })
			ui.Text("rows").Style(style.TextColor(widgets.MutedColor()))
		})
	}).Description(note)
}

// exportFileFields choose the folder and the name of the files written.
func exportFileFields(a Host, x *exportState, nameProblem func() string) {
	ui.Field("Folder", func() {
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
			ui.TextInput(x.folder).Style(style.Grow(1), style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody))
			ui.Button("Choose…").OnClick(func() {
				opts := mygo.OpenDialogOptions{Title: "Export to", Directory: true, CreateDirectories: true}
				widgets.ChoosePath(host.FileDialog(a), opts, func(path string) { x.folder.Set(path) })
			})
		})
	})
	ui.Field("File name", func() {
		ui.TextInput(x.pattern).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody))
	}).Description(func() string {
		example := x.src
		if chosen := x.chosenWith(true); len(chosen) > 0 {
			example = chosen[0]
		}
		return x.pathOfTracked(a, example.Name) + "   (${table}, ${connection}, ${timestamp}, ${date})"
	}).Error(nameProblem)
	ui.Field("", func() {
		ui.Checkbox(x.openFolder, "Show the file when done")
	})
}

// exportButtons are the dialog's progress, Cancel and Export.
func exportButtons(a Host, x *exportState, nameProblem func() string) {
	c := ui.Current()
	many := x.tables != nil
	var cancelPoll func()
	stopPoll := func() {
		if cancelPoll != nil {
			cancelPoll()
			cancelPoll = nil
		}
	}
	ui.OnCleanup(stopPoll)
	ui.Watch(x.running.Get, func(on, _ bool) {
		stopPoll()
		if !on {
			return
		}
		var tick func()
		tick = func() {
			if !x.running.Peek() {
				return
			}
			chosen := len(x.chosen())
			p := widgets.Count(x.written.Load(), "row") + " written…"
			if many {
				p = fmt.Sprintf("Table %d of %d · ", x.current.Load()+1, chosen) + p
			}
			x.progress.Set(p)
			cancelPoll = c.After(200*time.Millisecond, tick)
		}
		tick()
	})
	ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
		ui.Show(x.running, func() {
			ui.Text(x.progress).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
		})
		ui.Spacer()
		ui.Button("Cancel").OnClick(func() {
			if x.running.Peek() && x.cancel != nil {
				x.cancel()
			} else {
				x.dismiss.AllowClose()
				x.open.Set(false)
			}
		})
		why := func() string {
			chosen := len(x.chosenWith(true))
			return cmp.Or(
				widgets.When(x.running.Get(), "The export is running"),
				widgets.When(chosen == 0, "Choose what to export first"),
				nameProblem(),
				widgets.When(!x.all.Get() && x.src.RowsRead == nil, "The rows read are no longer kept: export every row"),
			)
		}
		widgets.OnConfirmUnless(ui.PrimaryButton("Export"), why, func() {
			runExport(a, x)
		})
	})
}

// exportTablesView chooses the tables to export.
func exportTablesView(x *exportState) {
	shown := func(track bool) []int {
		raw := x.filter.Peek()
		if track {
			raw = x.filter.Get()
		}
		filter := strings.ToLower(strings.TrimSpace(raw))
		var out []int
		for i, t := range x.tables {
			if filter == "" || strings.Contains(strings.ToLower(t.src.Name), filter) {
				out = append(out, i)
			}
		}
		return out
	}
	ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
		widgets.SearchBox(x.filter, "Filter tables", 0).Style(style.Grow(1))
		whyRunning := func() string { return widgets.When(x.running.Get(), "The export is running") }
		widgets.OnClick(ui.Button("All"), whyRunning, func() {
			for _, i := range shown(false) {
				x.tables[i].chosen.Set(true)
			}
		})
		widgets.OnClick(ui.Button("None"), whyRunning, func() {
			for _, i := range shown(false) {
				x.tables[i].chosen.Set(false)
			}
		})
	})
	ui.ScrollView().Style(style.Height(180), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Radius(widgets.RadiusMedium)).Children(func() {
		ui.Column().Style(style.Padding(widgets.Pad(widgets.SpaceXS))).Children(func() {
			ui.For(func() []int { return shown(true) }, func(i int) int { return i }, func(i int) {
				t := &x.tables[i]
				ui.Checkbox(t.chosen, t.src.Name).Disabled(x.running).Style(style.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceSM)))
			})
		})
	})
	ui.Text(func() string {
		return fmt.Sprintf("%d of %d chosen, each to a file of its own", len(x.chosenWith(true)), len(x.tables))
	}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
}

// exportRowsField chooses between running the statement again and the
// rows read.
func exportRowsField(x *exportState) {
	ui.Field("Rows", func() {
		ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceXS))).Children(func() {
			where := "on a session of its own"
			if x.src.OnSession != nil {
				where = "on the editor's session, which sees what the rows shown saw"
			}
			r := widgets.Unavailable(ui.Radio(x.all, true, "Run the statement again, "+where), x.rerun)
			if x.rerun != "" {
				r.OnChange(func() { x.all.Set(false) })
			}
			if x.src.RowsRead != nil {
				ui.Radio(x.all, false, fmt.Sprintf("The %d rows read", x.src.Read))
			}
			if x.rerun != "" {
				ui.Text(x.rerun).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
			}
		})
	})
}
