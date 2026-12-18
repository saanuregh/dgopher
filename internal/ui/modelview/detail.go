package modelview

import (
	"fmt"
	"slices"
	"strings"

	"dgopher/internal/datamodel"
	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/ui/designer"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type tableItem struct {
	idx  int
	name string
}

// tablesView lists the model's tables, and shows the one chosen, or the
// table form on it.
func (t *Tab) tablesView() {
	muted := widgets.MutedColor()
	confirmDiscard := ui.NewSignal(false)
	var pendingDiscard func()
	lastTable := t.table.Peek()
	ui.Watch(t.table.Get, func(now, _ int) {
		if t.form.Peek() == nil {
			lastTable = now
		}
	})
	widgets.Prompt(
		confirmDiscard,
		"Discard your changes?",
		"The table's unsaved changes will be lost.",
		func(ans int) {
			then := pendingDiscard
			pendingDiscard = nil
			if ans == 0 {
				t.form.Set(nil)
				t.editing.Set(-1)
				if then != nil {
					then()
				}
			}
		},
		widgets.PromptButton{Label: "Discard", Tone: widgets.PromptDanger},
		widgets.PromptButton{Label: "Keep Editing", Tone: widgets.PromptPrimary, Focus: true},
	)
	ui.Row().Style(style.Grow(1), style.Align(style.Stretch)).Children(func() {
		ui.Column().Style(style.Width(220), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 1, 0, 0)).Children(func() {
			items := func() []tableItem {
				t.rev.Get()
				out := make([]tableItem, len(t.m.Tables))
				for i, tb := range t.m.Tables {
					out[i] = tableItem{idx: i, name: tb.Name}
				}
				return out
			}
			widgets.ChosenRows(func() {
				ui.List(items, func(it tableItem) int { return it.idx }, func(it tableItem, _ ui.ListRow) {
					ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceMD)), style.Align(style.Center)).Children(func() {
						ui.Icon(widgets.IconTable).Style(style.FontSize(widgets.IconSmall), style.TextColor(muted))
						ui.Text(it.name).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody), style.SingleLine(true))
					})
				}).Select(t.table).RowLabel(func(it tableItem) string { return it.name }).OnChange(func() {
					target := t.table.Peek()
					f := t.form.Peek()
					if f == nil {
						lastTable = target
						return
					}
					if !ui.Untrack(f.Changed) {
						t.form.Set(nil)
						t.editing.Set(-1)
						lastTable = target
						return
					}
					prev := lastTable
					if ed := t.editing.Peek(); ed >= 0 && ed < len(t.m.Tables) {
						prev = ed
					}
					t.table.Set(prev)
					pendingDiscard = func() {
						lastTable = target
						t.table.Set(target)
					}
					confirmDiscard.Set(true)
				}).Style(style.Grow(1)).Label("Tables")
			})
			ui.Row().Style(style.Padding(widgets.PadBarY, widgets.PadBarX), style.NoShrink(true), style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0)).Children(func() {
				whyNot := func() string {
					f := t.form.Get()
					return widgets.When(f != nil && f.Changed(), "Save or discard the table being designed first")
				}
				widgets.OnClick(
					widgets.ToolButton(widgets.IconPlus, "New Table", "Design a table of the model"),
					whyNot,
					func() { t.edit(-1) },
				)
			})
		})
		ui.Column().Style(style.Grow(1)).Children(func() {
			ui.DynamicOn(t.form.Get, func(f *designer.TableForm) {
				if f != nil {
					widgets.Bar("Table form", func() {
						ui.Text(func() string {
							t.rev.Get()
							ed := t.editing.Get()
							if ed >= 0 && ed < len(t.m.Tables) {
								return "Editing " + t.m.Tables[ed].Name
							}
							return "New table of the model"
						}).Style(widgets.FontSize(widgets.TextBody), style.TextColor(muted))
						ui.Spacer()
						ui.Button("Close").Tooltip("Back to the table").OnClick(func() {
							if f := t.form.Peek(); f != nil && ui.Untrack(f.Changed) {
								pendingDiscard = nil
								confirmDiscard.Set(true)
								return
							}
							t.form.Set(nil)
							t.editing.Set(-1)
						})
					})
					f.View()
					return
				}
				type detailKey struct {
					rev   int
					table int
					empty bool
				}
				ui.DynamicOn(func() detailKey {
					rev := t.rev.Get()
					if len(t.m.Tables) == 0 {
						return detailKey{rev: rev, empty: true}
					}
					idx := max(0, min(t.table.Get(), len(t.m.Tables)-1))
					return detailKey{rev: rev, table: idx}
				}, func(k detailKey) {
					if k.empty {
						ui.Text("The model has no tables: New Table designs one.").Style(style.TextColor(muted), style.Padding(widgets.Pad(widgets.SpaceLG)))
						return
					}
					widgets.Bar("Table", func() {
						ui.Spacer()
						widgets.ToolButton(widgets.IconPencil, "Edit Table", "Change the table in the table form").OnClick(func() {
							t.edit(t.table.Peek())
						})
						widgets.ToolButton(widgets.IconTrash, "Drop Table…", "Take the table out of the model").OnClick(func() {
							t.confirmDrop.Set(true)
						})
					})
					ui.ScrollView().Style(style.Grow(1)).Children(func() {
						tableDetail(t.m.Engine, t.m.Tables[k.table])
					})
				})
			})
		})
	})
}

// schema is the schema a new table of the model is in: its tables'.
func (t *Tab) schema() string {
	switch {
	case len(t.m.Tables) > 0:
		return t.m.Tables[0].Schema
	case t.m.Source != nil:
		return t.m.Source.Schema
	}
	return ""
}

// edit opens the table form on a table of the model, or a new one at -1.
func (t *Tab) edit(i int) {
	start := db.TableDesign{Schema: t.schema(), Columns: []db.ColumnDesign{designer.FirstColumn(t.m.Engine)}}
	if i >= 0 && i < len(t.m.Tables) {
		start = t.m.Tables[i]
	} else {
		i = -1
	}
	t.editing.Set(i)
	tables := func() []string {
		t.rev.Get()
		var out []string
		for _, tb := range t.m.Tables {
			if tb.Schema == start.Schema {
				out = append(out, tb.Name)
			}
		}
		return out
	}
	columns := func(table string) []string {
		t.rev.Get()
		tb, _ := t.m.Table(start.Schema, table)
		return lists.Map(tb.Columns, func(col db.ColumnDesign) string { return col.Name })
	}
	t.form.Set(designer.NewModelTableForm(t.h, t.m.Engine, start, tables, columns, t.saveTable))
}

// saveTable keeps a table the form designed in the model, and its file.
func (t *Tab) saveTable(design db.TableDesign) error {
	design.Name = strings.TrimSpace(design.Name)
	editing := t.editing.Peek()
	for i, tb := range t.m.Tables {
		if i != editing && tb.Schema == design.Schema && tb.Name == design.Name {
			return fmt.Errorf("the model has a table %s already", design.Name)
		}
	}
	was := slices.Clone(t.m.Tables)
	design = datamodel.Modelled(t.m.Engine, design)
	if editing >= 0 && editing < len(t.m.Tables) {
		t.m.Tables[editing] = design
	} else {
		t.m.Tables = append(t.m.Tables, design)
	}
	if err := t.save(); err != nil {
		t.m.Tables = was
		return err
	}
	t.rev.Set(t.rev.Peek() + 1)
	t.form.Set(nil)
	t.editing.Set(-1)
	t.table.Set(slices.IndexFunc(t.m.Tables, func(tb db.TableDesign) bool { return tb.Schema == design.Schema && tb.Name == design.Name }))
	t.clampTable()
	return nil
}

func (t *Tab) confirmDropView() {
	ui.Watch(func() bool {
		t.rev.Get()
		idx := t.table.Get()
		return t.confirmDrop.Get() && (idx < 0 || idx >= len(t.m.Tables))
	}, func(stale, _ bool) {
		if stale {
			t.confirmDrop.Set(false)
		}
	})
	widgets.Modal(t.confirmDrop, widgets.DialogSmall, func() {
		idx := t.table.Peek()
		if idx < 0 || idx >= len(t.m.Tables) {
			return
		}
		name := t.m.Tables[idx].Name
		ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle("Drop " + name + " from the model?")
			ui.Text("The model's file loses the table; no database changes.")
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
				ui.Spacer()
				ui.Button("Cancel").OnClick(func() {
					t.confirmDrop.Set(false)
				})
				ui.PrimaryButton("Drop").OnClick(func() {
					t.confirmDrop.Set(false)
					i := t.table.Peek()
					if i < 0 || i >= len(t.m.Tables) {
						return
					}
					was := slices.Clone(t.m.Tables)
					t.m.Tables = slices.Delete(t.m.Tables, i, i+1)
					if err := t.save(); err != nil {
						t.m.Tables = was
						t.err.Set("Could not save the model: " + err.Error())
						return
					}
					t.rev.Set(t.rev.Peek() + 1)
					t.clampTable()
				})
			})
		})
	})
}

// tableDetail shows a table of a model: its columns, keys, indexes and
// checks, and the statement making it.
func tableDetail(e db.Engine, tb db.TableDesign) {
	muted := widgets.MutedColor()
	heading := func(s string) {
		ui.Text(s).Style(style.FontWeight(style.Bold), widgets.FontSize(widgets.TextBody), style.Padding(widgets.Pad(widgets.SpaceSM, 0, widgets.SpaceXXS)))
	}
	mono := func(s string) ui.Element {
		return ui.Text(s).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody))
	}
	pair := func(name, what string) {
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			mono(name).Style(style.Width(200), style.SingleLine(true))
			mono(what).Style(style.TextColor(muted), style.SingleLine(true), style.Shrink(1))
		})
	}
	ui.Column().Style(style.Padding(widgets.Pad(widgets.SpaceMD, widgets.SpaceLG)), style.Gap(widgets.Space(widgets.SpaceXS))).Children(func() {
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Baseline)).Children(func() {
			ui.Text(tb.Name).Style(style.FontWeight(style.Bold), widgets.FontSize(widgets.TextTitle), style.Font(widgets.MonoFont))
			if tb.Schema != "" {
				ui.Text("in "+tb.Schema).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(muted))
			}
		})
		if tb.Comment != "" {
			ui.Text(tb.Comment).Style(style.TextColor(muted)).Selectable()
		}
		heading("Columns")
		for _, col := range tb.Columns {
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceMD)), style.Align(style.Center)).Children(func() {
				name := mono(col.Name).Style(style.Width(200), style.SingleLine(true))
				if col.PrimaryKey {
					name.Style(style.FontWeight(style.Bold))
				}
				mono(col.Type).Style(style.Width(200), style.SingleLine(true), style.TextColor(muted))
				var more []string
				if col.PrimaryKey {
					more = append(more, "primary key")
				}
				if !col.Nullable && !col.PrimaryKey {
					more = append(more, "not null")
				}
				if col.AutoIncrement {
					more = append(more, "numbered")
				}
				if col.Generated {
					more = append(more, "computed")
				}
				if col.Default != "" {
					more = append(more, "default "+col.Default)
				}
				if col.Comment != "" {
					more = append(more, "— "+col.Comment)
				}
				ui.Text(strings.Join(more, " · ")).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(muted), style.SingleLine(true), style.Shrink(1))
			})
		}
		if len(tb.Indexes) > 0 {
			heading("Indexes")
			for _, ix := range tb.Indexes {
				what := "(" + strings.Join(ix.Columns, ", ") + ")"
				if ix.Unique {
					what = "unique " + what
				}
				pair(ix.Name, what)
			}
		}
		if len(tb.ForeignKeys) > 0 {
			heading("Foreign keys")
			for _, fk := range tb.ForeignKeys {
				what := "(" + strings.Join(fk.Columns, ", ") + ") → " + fk.RefTable + " (" + strings.Join(fk.RefColumns, ", ") + ")"
				if fk.OnDelete != "" {
					what += " on delete " + strings.ToLower(fk.OnDelete)
				}
				if fk.OnUpdate != "" {
					what += " on update " + strings.ToLower(fk.OnUpdate)
				}
				pair(fk.Name, what)
			}
		}
		if len(tb.Checks) > 0 {
			heading("Checks")
			for _, ch := range tb.Checks {
				pair(ch.Name, ch.Expression)
			}
		}
		heading("DDL")
		text := "-- " + e.Label() + " cannot write this table."
		if ch, err := db.NewTableChange(db.DialectOf(e), tb); err == nil {
			text = ch.Text()
		}
		ui.Text(text).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.Padding(widgets.Pad(widgets.SpaceSM)), style.Background(widgets.EditorBgColor()), style.Radius(widgets.RadiusSmall)).Selectable()
	})
}
