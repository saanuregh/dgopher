package app

import (
	"fmt"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/redact"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// catalogView shows the catalog queries the app ran on a connection, the
// newest first.
type catalogView struct {
	open    *ui.Signal[bool]
	conn    *connection.Conn
	filter  *ui.Signal[string]
	entries []db.CatalogQuery
	ver     *ui.Signal[uint64]
	sel     *ui.Signal[int]
	// redacted is each entry's SQL with its secrets hidden, kept for the
	// entries last read so a frame does not redact every row again.
	redacted map[string]string
}

type catalogRow struct {
	idx   int
	entry db.CatalogQuery
}

// redactedSQL is sql with its secrets hidden.
func (v *catalogView) redactedSQL(sql string) string {
	if s, ok := v.redacted[sql]; ok {
		return s
	}
	if v.redacted == nil {
		v.redacted = map[string]string{}
	}
	s := redact.Secrets(sql)
	v.redacted[sql] = s
	return s
}

func (a *App) openCatalogQueries(cn *connection.Conn) {
	v := &catalogView{
		open:   ui.NewSignal(true),
		conn:   cn,
		filter: ui.NewSignal(""),
		ver:    ui.NewSignal[uint64](0),
		sel:    ui.NewSignal(0),
	}
	v.refresh()
	a.dialogSlots.catalogQueries.Set(v)
}

func (v *catalogView) refresh() {
	pool := v.conn.DB()
	if pool == nil {
		return
	}
	v.entries = pool.CatalogQueries()
	kept := make(map[string]string, len(v.entries))
	for _, e := range v.entries {
		if s, ok := v.redacted[e.SQL]; ok {
			kept[e.SQL] = s
		}
	}
	v.redacted = kept
	v.ver.Set(v.ver.Peek() + 1)
}

// shown are the entries the filter keeps.
func (v *catalogView) shown() []db.CatalogQuery {
	v.ver.Get()
	f := strings.ToLower(strings.TrimSpace(v.filter.Get()))
	if f == "" {
		return v.entries
	}
	var out []db.CatalogQuery
	for _, e := range v.entries {
		if strings.Contains(strings.ToLower(e.SQL+" "+e.Err), f) {
			out = append(out, e)
		}
	}
	return out
}

func (v *catalogView) view(a *App) *ui.Signal[bool] {
	c := ui.Current()
	size := c.Size()
	var stopTimer func()
	var tick func()
	tick = func() {
		v.refresh()
		stopTimer = c.After(time.Second, tick)
	}
	stopTimer = c.After(time.Second, tick)
	ui.OnCleanup(func() {
		if stopTimer != nil {
			stopTimer()
			stopTimer = nil
		}
	})

	rows := func() []catalogRow {
		list := v.shown()
		out := make([]catalogRow, len(list))
		for i, e := range list {
			out[i] = catalogRow{idx: i, entry: e}
		}
		return out
	}
	ui.Watch(func() int { return len(v.shown()) }, func(n, _ int) {
		if v.sel.Peek() >= n {
			v.sel.Set(max(0, n-1))
		}
	})

	selectedText := func() string {
		list := v.shown()
		sel := v.sel.Get()
		if sel < 0 || sel >= len(list) {
			return ""
		}
		e := list[sel]
		text := v.redactedSQL(e.SQL)
		if len(e.Args) > 0 {
			args := lists.Map(e.Args, db.Display)
			text += "\n-- arguments: " + strings.Join(args, ", ")
		}
		if e.Err != "" {
			text += "\n-- " + e.Err
		}
		return text
	}

	widgets.Dialog(v.open, widgets.DialogLarge, func(panel ui.Element) {
		panel.Style(style.Height(func() float32 { return max(0, min(600, size.Get().Height-2*widgets.DialogPad)) })).Label("Catalog queries")
		widgets.DialogHeader(func() {
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceMD)), style.Align(style.Baseline), style.Grow(1), style.Shrink(1)).Children(func() {
				widgets.DialogTitle("Catalog Queries · "+v.conn.Config.Name).Style(style.SingleLine(true), style.Shrink(1))
				ui.Text(func() string {
					v.ver.Get()
					return fmt.Sprintf("the latest %d", len(v.entries))
				}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
			})
			widgets.SearchBox(v.filter, "Filter by SQL", 220).AutoFocus()
		})
		ui.Text("What the app reads on its own, as the navigator's tables and an editor's completions, beside the statements the audit log keeps.").
			Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.Padding(widgets.Space(widgets.SpaceSM), widgets.DialogPad), style.NoShrink(true))
		widgets.ChosenRows(func() {
			ui.List(rows, func(r catalogRow) int { return r.idx }, func(r catalogRow, _ ui.ListRow) {
				e := r.entry
				ui.Row().Style(style.Padding(widgets.Space(widgets.SpaceXS), widgets.DialogPad), style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
					widgets.EventTime(e.At)
					ui.Text(widgets.FormatDuration(e.Took)).Style(widgets.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()), style.Width(56), style.TextAlign(style.End))
					if e.Err != "" {
						ui.Text("failed").Style(widgets.FontSize(widgets.TextMeta), style.TextColor(style.Palette.Danger)).Tooltip(e.Err)
					}
					ui.Text(widgets.OneLine(v.redactedSQL(e.SQL), 200)).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.SingleLine(true), style.Grow(1), style.Shrink(1))
				})
			}).Select(v.sel).Style(widgets.FlexFill).Label("Catalog queries").Dividers(style.Rule{Width: 1, Color: style.Palette.Border}).Children(func() {
				ui.Show(func() bool { return len(v.shown()) == 0 }, func() {
					ui.Text("No catalog query yet.").Style(style.TextColor(widgets.MutedColor()), style.Padding(widgets.Pad(widgets.SpaceLG)))
				})
			})
		})
		ui.DynamicOn(selectedText, func(text string) {
			if text == "" {
				return
			}
			ui.Column().Style(style.Padding(widgets.PadSectionY, widgets.PadSectionX), style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0), style.Shrink(1), style.MinHeight(0)).Children(func() {
				ui.ScrollView().Style(style.MaxHeight(150), style.Shrink(1), style.MinHeight(0), style.Radius(widgets.RadiusMedium), style.Background(widgets.EditorBgColor())).Children(func() {
					ui.Text(text).Style(style.Font(widgets.MonoFont), style.FontSize(widgets.ScaledFont(widgets.TextSmall)), style.Padding(widgets.Pad(widgets.SpaceSM))).Selectable()
				})
			})
		})
		widgets.DialogActions(func() {
			ui.Spacer()
			widgets.OnClick(ui.Button("Copy"), func() string {
				return widgets.When(selectedText() == "", "No catalog query selected")
			}, func() {
				if text := selectedText(); text != "" {
					a.WriteClipboard(text)
				}
			})
			ui.Button("Close").OnClick(func() {
				v.open.Set(false)
			})
		})
	})
	return v.open
}

func (*catalogView) onClose(*App) {}
