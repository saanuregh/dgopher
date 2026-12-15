package modelview

import (
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// tableDetail shows a table of a model: its columns, keys, indexes and
// checks, and the statement making it.
func tableDetail(c *ui.Context, e db.Engine, tb db.TableDesign) {
	pal := widgets.PaletteOf(c)
	heading := func(s string) { ui.Text(c, s).Bold().FontSize(widgets.TextBody).Padding(8, 0, 2, 0) }
	mono := func(s string) ui.Element { return ui.Text(c, s).Font(widgets.MonoFont).FontSize(widgets.TextBody) }
	pair := func(name, what string) {
		ui.Row(c).Gap(12).Children(func() {
			mono(name).Width(200).SingleLine()
			mono(what).TextColor(pal.Muted).SingleLine().Shrink(1)
		})
	}
	ui.Column(c).Padding(12, 16).Gap(4).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Baseline).Children(func() {
			ui.Text(c, tb.Name).Bold().FontSize(widgets.TextTitle).Font(widgets.MonoFont)
			if tb.Schema != "" {
				ui.Text(c, "in "+tb.Schema).FontSize(widgets.TextSmall).TextColor(pal.Muted)
			}
		})
		if tb.Comment != "" {
			ui.Text(c, tb.Comment).TextColor(pal.Muted).Selectable()
		}
		heading("Columns")
		for _, col := range tb.Columns {
			ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
				name := mono(col.Name).Width(200).SingleLine()
				if col.PrimaryKey {
					name.Bold()
				}
				mono(col.Type).Width(200).SingleLine().TextColor(pal.Muted)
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
				ui.Text(c, strings.Join(more, " · ")).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine().Shrink(1)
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
		ui.Text(c, text).Font(widgets.MonoFont).FontSize(widgets.TextSmall).Selectable().Padding(8).Background(pal.EditorBg).Radius(widgets.RadiusSmall)
	})
}
