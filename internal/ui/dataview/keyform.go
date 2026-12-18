package dataview

import (
	"fmt"
	"slices"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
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
	v.syncReadOnly()
	v.bump()
	v.grid.Refresh(&v.src)
	a.Record(&v.source.Conn.Config, audit.Event{Kind: audit.KindConfig, Detail: fmt.Sprintf("virtual key of %s.%s: %v", v.source.Table.Schema, v.source.Table.Name, cols)})
	return nil
}

// keyForm chooses the columns of a virtual key.
type keyForm struct {
	open    *ui.Signal[bool]
	v       *Viewer
	on      []*ui.Signal[bool]
	err     *ui.Signal[string]
	dismiss widgets.DismissGuard
}

func openKeyForm(a Host, v *Viewer) {
	f := &keyForm{open: ui.NewSignal(true), v: v, on: make([]*ui.Signal[bool], len(v.columns)), err: ui.NewSignal("")}
	cur, _, _ := v.keyColumns()
	for i, c := range v.columns {
		f.on[i] = ui.NewSignal(slices.Contains(cur, c.Name))
	}
	a.Dialogs().keyForm.set(f)
}

func (f *keyForm) inputs() []bool {
	out := make([]bool, len(f.on))
	for i, s := range f.on {
		out[i] = s.Peek()
	}
	return out
}

func keyFormView(a Host, f *keyForm) {
	widgets.Modal(f.open, widgets.DialogSmall, func() {
		ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle("Virtual Key of " + f.v.source.Table.Name)
			ui.Text("Choose the columns whose values tell each row apart. The key is kept in "+project.File+" for the team; each change must still match exactly one row.").Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
			ui.ScrollView().Style(s.MaxHeight(300)).Children(func() {
				ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceXS))).Children(func() {
					for i, col := range f.v.columns {
						ui.Checkbox(f.on[i], col.Name+"  "+col.Type)
					}
				})
			})
			ui.Show(func() bool { return f.err.Get() != "" }, func() {
				widgets.FormError(f.err)
			})
			ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Justify(s.End)).Children(func() {
				ui.Button("Remove the Key").OnClick(func() {
					if err := setVirtualKey(a, f.v, nil); err != nil {
						f.err.Set(err.Error())
						return
					}
					f.dismiss.AllowClose()
					f.open.Set(false)
				})
				ui.Spacer()
				ui.Button("Cancel").OnClick(func() {
					f.dismiss.AllowClose()
					f.open.Set(false)
				})
				widgets.OnConfirm(ui.PrimaryButton("Save"), func() {
					var cols []string
					for i, on := range f.on {
						if on.Peek() {
							cols = append(cols, f.v.columns[i].Name)
						}
					}
					if len(cols) == 0 {
						f.err.Set("Choose at least one column.")
						return
					}
					if err := setVirtualKey(a, f.v, cols); err != nil {
						f.err.Set(err.Error())
						return
					}
					f.dismiss.AllowClose()
					f.open.Set(false)
				})
			})
		})
	})
	f.dismiss.Keep(f.open, func() any { return f.inputs() }, nil)
}
