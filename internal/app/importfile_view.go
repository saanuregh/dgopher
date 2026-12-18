package app

import (
	"cmp"
	"fmt"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/fileimport"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (x *importState) view(a *App) *ui.Signal[bool] {
	widgets.Dialog(x.open, widgets.DialogLarge, func(panel ui.Element) {
		panel.Label("Import")
		widgets.EnvBand(host.ConnConfig(a, x.conn))
		widgets.DialogBody(func() {
			title := "Import " + fileimport.Name(x.path) + " into "
			if x.obj != nil {
				title += x.schema + "." + x.obj.Name
			} else {
				title += "a new table"
			}
			widgets.DialogTitle(title)
			format, _ := fileimport.FormatOf(x.path)
			ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
				ui.Badge(format.Label())
				ui.Text(importSource(x.path)).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.SingleLine(true), s.Shrink(1)).TruncateStart()
			})
			a.importOptions(x, format)
			if x.obj == nil {
				ui.Form(func() {
					ui.Field("New table", func() {
						ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
							if x.schema != "" {
								ui.Text(x.schema+".").Style(s.Font(widgets.MonoFont), s.TextColor(widgets.MutedColor()))
							}
							ui.TextInput(x.table).Style(s.Font(widgets.MonoFont), s.Grow(1)).Label("Table name")
						})
					})
				})
			}
			ui.DynamicOn(func() uint64 {
				if x.loading.Get() {
					return 0
				}
				return x.fileVer.Get() + 1
			}, func(state uint64) {
				if state == 0 {
					ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
						ui.Text("Reading the file…").Style(s.TextColor(widgets.MutedColor()))
					})
					return
				}
				if x.file != nil {
					x.importColumns()
				}
			})
			ui.DynamicOn(func() string {
				a.TrackConn(x.conn)
				x.fileVer.Get()
				if x.err.Get() != "" {
					return ""
				}
				return x.columnsError()
			}, func(why string) {
				if why != "" {
					widgets.FormError("The table's columns could not be read: " + why).Selectable()
				}
			})
			ui.DynamicOn(x.err.Get, func(msg string) {
				if msg != "" {
					widgets.FormError(msg).Selectable()
				}
			})
		})
		widgets.DialogActions(func() {
			ui.Text(func() string {
				if x.running.Get() {
					return fmt.Sprintf("%d of %d rows…", x.done.Get(), x.total)
				}
				x.fileVer.Get()
				if x.file != nil {
					return widgets.Count(x.total, "row")
				}
				return ""
			}).Style(s.TextColor(widgets.MutedColor()))
			ui.Spacer()
			widgets.DismissButton(x.running, false, func() {
				if x.cancel != nil {
					x.cancel()
				}
			}, func() { x.open.Set(false) })
			widgets.OnClick(ui.PrimaryButton("Import").Key("import"), func() string {
				x.fileVer.Get()
				return cmp.Or(
					widgets.When(x.running.Get(), "The import is running"),
					widgets.When(x.loading.Get(), "The file is being read"),
					widgets.When(x.file == nil, "Choose a file first"),
				)
			}, func() { a.confirmImport(x) })
		})
	})
	x.dismiss.Keep(x.open, x.inputs, x.running.Peek)
	return x.open
}

func (x *importState) onClose(*App) {
	if x.file != nil {
		x.file.Close()
	}
}

// importOptions shows how the file is read, which the user may change:
// the file is read again.
func (a *App) importOptions(x *importState, format fileimport.Format) {
	reread := func() {
		if !x.running.Peek() {
			a.readImportFile(x)
		}
	}
	ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceLG)), s.Wrap(true)).Children(func() {
		switch format {
		case fileimport.CSV:
			ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
				ui.Text("Delimiter")
				ui.Select(x.delimiter, delimiterChoices).Label("Delimiter").OnChange(func() {
					x.opt.Delimiter = []rune(strings.Replace(x.delimiter.Peek(), "Tab", "\t", 1))[0]
					reread()
				})
			})
		case fileimport.Excel:
			ui.DynamicOn(x.fileVer.Get, func(uint64) {
				if x.file != nil && len(x.file.Sheets) > 1 {
					ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
						ui.Text("Sheet")
						ui.Select(x.sheet, x.file.Sheets).Label("Sheet").OnChange(func() {
							x.opt.Sheet = x.sheet.Peek()
							reread()
						})
					})
				}
			})
		case fileimport.XML:
			ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
				ui.Text("Rows are the elements")
				ui.TextInput(x.xmlRows).OnSubmit(func() {
					x.opt.Rows = x.xmlRows.Peek()
					reread()
				}).Style(s.Font(widgets.MonoFont), s.Width(260)).Label("Row elements")
			})
		}
		if format == fileimport.CSV || format == fileimport.Excel {
			ui.Checkbox(x.header, "The first row names the columns").OnChange(func() {
				x.opt.Header = fileimport.HeaderNone
				if x.header.Peek() {
					x.opt.Header = fileimport.HeaderFirstRow
				}
				reread()
			})
		}
		if format == fileimport.CSV || format == fileimport.Excel || format == fileimport.XML {
			ui.Checkbox(x.allText, "Read every column as text").OnChange(func() {
				x.opt.AllText = x.allText.Peek()
				reread()
			})
		}
	})
}

// importColumns shows each of the file's columns with its first values,
// and what it becomes: the table's column it fills, or a column of the
// new table, with the statement creating it.
func (x *importState) importColumns() {
	options := []string{skipColumn}
	for _, col := range x.columns {
		options = append(options, col.Name)
	}
	what := "Each of the file's columns fills the table's column chosen below it."
	if x.obj == nil {
		what = "Each of the file's columns kept becomes a column of the new table, with the name and type below it."
	}
	ui.Text(what).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
	ui.ScrollView().Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.Width(s.Fill)).Children(func() {
		ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceMD)), s.Align(s.Start), s.PaddingBottom(widgets.Space(widgets.SpaceSM))).Children(func() {
			for i, fc := range x.file.Columns {
				ui.Column().Style(s.Width(170), s.Gap(widgets.Space(widgets.SpaceXS))).Children(func() {
					ui.Text(fc.Name).Style(s.FontWeight(s.Bold), s.SingleLine(true)).TooltipTruncated()
					ui.Text(fc.Type).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.SingleLine(true))
					switch {
					case x.obj != nil && i < len(x.mapping):
						ui.Select(x.mapping[i], options).Label("Column for " + fc.Name)
					case x.obj == nil && i < len(x.newCols):
						nc := &x.newCols[i]
						ui.Checkbox(nc.keep, "Keep").Label("Keep " + fc.Name)
						disabled := func() bool { return !nc.keep.Get() }
						ui.TextInput(nc.name).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall)).Disabled(disabled).Label("Name of " + fc.Name)
						ui.TextInput(nc.typ).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall)).Disabled(disabled).Label("Type of " + fc.Name)
					}
					for _, row := range x.preview {
						v := "NULL"
						if row[i] != nil {
							v = fmt.Sprint(db.ValueText(row[i], fc.Type))
						}
						ui.Text(widgets.OneLine(v, 40)).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.SingleLine(true))
					}
				})
			}
		})
	})
	if x.obj == nil {
		ui.DynamicOn(func() string {
			x.table.Get()
			for _, nc := range x.newCols {
				nc.keep.Get()
				nc.name.Get()
				nc.typ.Get()
			}
			_, _, create, err := x.plan()
			if err != nil {
				return ""
			}
			return create + ";"
		}, func(sql string) {
			if sql != "" {
				ui.ScrollView().Style(s.MaxHeight(160), s.Shrink(1), s.MinHeight(0), s.Radius(widgets.RadiusMedium), s.Background(widgets.HoverColor())).Children(func() {
					ui.Text(sql).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextMeta), s.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD))).Selectable()
				})
			}
		})
	}
}
