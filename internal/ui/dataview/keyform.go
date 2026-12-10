package dataview

import (
	"fmt"
	"slices"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// keyColumns are the columns that tell the rows' table's rows apart: its
// primary key, else the virtual key the project defines for it.
func (v *Viewer) keyColumns() ([]string, bool, error) { return v.keyOf(v.columns) }

func (v *Viewer) keyOf(cols []db.Column) ([]string, bool, error) {
	key, err := db.KeyColumns(cols)
	if err == nil {
		return key, false, nil
	}
	if vk := v.source.Conn.Project.VirtualKeys[v.historyKey()]; len(vk) > 0 {
		for _, k := range vk {
			if !slices.ContainsFunc(cols, func(c db.Column) bool { return c.Name == k }) {
				return nil, false, fmt.Errorf("virtual key names the column %s, which the table no longer has", k)
			}
		}
		return vk, true, nil
	}
	return nil, false, err
}

// setVirtualKey makes columns the virtual key of a table, in its
// project's file; none takes it away.
func setVirtualKey(a Host, v *Viewer, cols []string) error {
	p := v.source.Conn.Project
	if err := p.Writable(); err != nil {
		return err
	}
	if p.VirtualKeys == nil {
		p.VirtualKeys = map[string][]string{}
	}
	if len(cols) == 0 {
		delete(p.VirtualKeys, v.historyKey())
	} else {
		p.VirtualKeys[v.historyKey()] = cols
	}
	if err := p.Save(a.ProjectConfigs(p)); err != nil {
		return err
	}
	v.bindColumns()
	a.Record(&v.source.Conn.Config, audit.Event{Kind: audit.KindConfig, Detail: fmt.Sprintf("virtual key of %s.%s: %v", v.source.Table.Schema, v.source.Table.Name, cols)})
	return nil
}

// keyForm chooses the columns of a virtual key.
type keyForm struct {
	open    bool
	v       *Viewer
	on      []bool
	err     string
	dismiss widgets.DismissGuard
}

func openKeyForm(a Host, v *Viewer) {
	f := &keyForm{open: true, v: v, on: make([]bool, len(v.columns))}
	cur, _, _ := v.keyColumns()
	for i, c := range v.columns {
		f.on[i] = slices.Contains(cur, c.Name)
	}
	a.Dialogs().keyForm = f
}

func keyFormView(a Host, c *ui.Context) {
	f := a.Dialogs().keyForm
	pal := widgets.PaletteOf(c)
	dlg := widgets.Modal(c, &f.open, widgets.DialogSmall, func() {
		ui.Column(c).Gap(10).Children(func() {
			widgets.DialogTitle(c, "Virtual Key of "+f.v.source.Table.Name)
			ui.Text(c, "Choose the columns whose values tell each row apart. The key is kept in "+project.File+" for the team; each change must still match exactly one row.").FontSize(widgets.TextSmall).TextColor(pal.Muted)
			ui.Scroll(c).MaxHeight(300).Children(func() {
				ui.Column(c).Gap(4).Children(func() {
					for i, col := range f.v.columns {
						ui.Checkbox(c, &f.on[i], col.Name+"  "+col.Type)
					}
				})
			})
			if f.err != "" {
				ui.Text(c, f.err).FontSize(widgets.TextSmall).TextColor(c.Theme().Danger)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, "Remove the Key").Clicked() {
					if err := setVirtualKey(a, f.v, nil); err != nil {
						f.err = err.Error()
						return
					}
					f.open = false
				}
				ui.Spacer(c)
				if ui.Button(c, "Cancel").Clicked() {
					f.open = false
				}
				if widgets.Activated(c, ui.PrimaryButton(c, "Save")) {
					var cols []string
					for i, on := range f.on {
						if on {
							cols = append(cols, f.v.columns[i].Name)
						}
					}
					if len(cols) == 0 {
						f.err = "Choose at least one column."
						return
					}
					if err := setVirtualKey(a, f.v, cols); err != nil {
						f.err = err.Error()
						return
					}
					f.open = false
				}
			})
		})
	})
	f.dismiss.Keep(c, dlg, &f.open, f.on, false)
	dropClosed(&a.Dialogs().keyForm, f, f.open)
}
