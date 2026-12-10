package app

import (
	"cmp"
	"fmt"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/fileimport"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo/ui"
)

func (x *importState) draw(a *App, c *ui.Context) bool {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	dlg := widgets.Dialog(c, &x.open, widgets.DialogLarge, func(panel ui.Element) {
		panel.Label("Import")
		widgets.EnvBand(c, &x.conn.Config)
		widgets.DialogBody(c, func() {
			title := "Import " + fileimport.Name(x.path) + " into "
			if x.obj != nil {
				title += x.schema + "." + x.obj.Name
			} else {
				title += "a new table"
			}
			widgets.DialogTitle(c, title)
			format, _ := fileimport.FormatOf(x.path)
			ui.Row(c).Gap(8).Children(func() {
				ui.Badge(c, format.Label())
				ui.Text(c, importSource(x.path)).Font(widgets.MonoFont).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine().TruncateStart().Shrink(1)
			})
			a.importOptions(c, x, format)
			if x.obj == nil {
				ui.Form(c, func() {
					ui.Field(c, "New table", func() {
						ui.Row(c).Gap(6).Children(func() {
							if x.schema != "" {
								ui.Text(c, x.schema+".").Font(widgets.MonoFont).TextColor(pal.Muted)
							}
							ui.TextInput(c, &x.table).Font(widgets.MonoFont).Grow(1).Label("Table name")
						})
					})
				})
			}
			switch {
			case x.loading:
				ui.Row(c).Gap(8).Children(func() {
					ui.Text(c, "Reading the file…").TextColor(pal.Muted)
				})
			case x.file != nil:
				x.importColumns(c)
			}
			if why := x.columnsError(); why != "" && x.err == "" {
				ui.Text(c, "The table's columns could not be read: "+why).TextColor(th.Danger).Selectable()
			}
			if x.err != "" {
				ui.Text(c, x.err).TextColor(th.Danger).Selectable()
			}
			ui.Row(c).Gap(8).Children(func() {
				switch {
				case x.running:
					ui.Text(c, fmt.Sprintf("%d of %d rows…", x.done, x.total)).TextColor(pal.Muted)
				case x.file != nil:
					ui.Text(c, widgets.Count(x.total, "row")).TextColor(pal.Muted)
				}
				ui.Spacer(c)
				widgets.DismissButton(c, x.running, false, x.cancel, func() { x.open = false })
				if widgets.Clicked(ui.PrimaryButton(c.Key("import"), "Import"), cmp.Or(widgets.When(x.running, "The import is running"), widgets.When(x.loading, "The file is being read"), widgets.When(x.file == nil, "Choose a file first"))) {
					a.confirmImport(x)
				}
			})
		})
	})
	x.dismiss.Keep(c, dlg, &x.open, x.inputs(), x.running)
	return x.open || x.running
}

func (x *importState) onClose(*App) {
	if x.file != nil {
		x.file.Close()
	}
}

// importOptions shows how the file is read, which the user may change:
// the file is read again.
func (a *App) importOptions(c *ui.Context, x *importState, format fileimport.Format) {
	reread := false
	ui.Row(c).Gap(14).Wrap().Children(func() {
		switch format {
		case fileimport.CSV:
			ui.Row(c).Gap(6).Children(func() {
				ui.Text(c, "Delimiter")
				if ui.Select(c, &x.delimiter, delimiterChoices).Label("Delimiter").Changed() {
					x.opt.Delimiter = []rune(strings.Replace(x.delimiter, "Tab", "\t", 1))[0]
					reread = true
				}
			})
		case fileimport.Excel:
			if x.file != nil && len(x.file.Sheets) > 1 {
				sheet := x.file.Sheet
				ui.Row(c).Gap(6).Children(func() {
					ui.Text(c, "Sheet")
					if ui.Select(c, &sheet, x.file.Sheets).Label("Sheet").Changed() {
						x.opt.Sheet, reread = sheet, true
					}
				})
			}
		case fileimport.XML:
			ui.Row(c).Gap(6).Children(func() {
				ui.Text(c, "Rows are the elements")
				if ui.TextInput(c, &x.xmlRows).Font(widgets.MonoFont).Width(260).Label("Row elements").Submitted() {
					x.opt.Rows, reread = x.xmlRows, true
				}
			})
		}
		if format == fileimport.CSV || format == fileimport.Excel {
			if ui.Checkbox(c, &x.header, "The first row names the columns").Changed() {
				x.opt.Header = fileimport.HeaderNone
				if x.header {
					x.opt.Header = fileimport.HeaderFirstRow
				}
				reread = true
			}
		}
		if format == fileimport.CSV || format == fileimport.Excel || format == fileimport.XML {
			if ui.Checkbox(c, &x.opt.AllText, "Read every column as text").Changed() {
				reread = true
			}
		}
	})
	if reread && !x.running {
		a.readImportFile(x)
	}
}

// importColumns shows each of the file's columns with its first values,
// and what it becomes: the table's column it fills, or a column of the
// new table, with the statement creating it.
func (x *importState) importColumns(c *ui.Context) {
	pal := widgets.PaletteOf(c)
	options := []string{skipColumn}
	for _, col := range x.columns {
		options = append(options, col.Name)
	}
	what := "Each of the file's columns fills the table's column chosen below it."
	if x.obj == nil {
		what = "Each of the file's columns kept becomes a column of the new table, with the name and type below it."
	}
	ui.Text(c, what).FontSize(widgets.TextSmall).TextColor(pal.Muted)
	ui.ScrollHorizontal(c).FillWidth().Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Start).Padding(0, 0, 6, 0).Children(func() {
			for i, fc := range x.file.Columns {
				ui.Column(c).Width(170).Gap(4).Children(func() {
					ui.Text(c, fc.Name).Bold().FontSize(widgets.TextSmall).SingleLine().Tooltip(fc.Name)
					ui.Text(c, fc.Type).FontSize(widgets.TextMeta).TextColor(pal.Muted).SingleLine()
					switch {
					case x.obj != nil && i < len(x.mapping):
						ui.Select(c, &x.mapping[i], options).Label("Column for " + fc.Name)
					case x.obj == nil && i < len(x.newCols):
						nc := &x.newCols[i]
						ui.Checkbox(c, &nc.keep, "Keep").Label("Keep " + fc.Name)
						ui.TextInput(c, &nc.name).Font(widgets.MonoFont).FontSize(widgets.TextSmall).Disabled(!nc.keep).Label("Name of " + fc.Name)
						ui.TextInput(c, &nc.typ).Font(widgets.MonoFont).FontSize(widgets.TextSmall).Disabled(!nc.keep).Label("Type of " + fc.Name)
					}
					for _, row := range x.preview {
						v := "NULL"
						if row[i] != nil {
							v = fmt.Sprint(db.ValueText(row[i], fc.Type))
						}
						ui.Text(c, widgets.OneLine(v, 40)).Font(widgets.MonoFont).FontSize(widgets.TextMeta).TextColor(pal.Muted).SingleLine()
					}
				})
			}
		})
	})
	if x.obj == nil {
		if _, _, create, err := x.plan(); err == nil {
			ui.Text(c, create+";").Font(widgets.MonoFont).FontSize(widgets.TextMeta).Padding(8, 10).Radius(widgets.RadiusMedium).Background(pal.Hover).Selectable().MaxHeight(160)
		}
	}
}
