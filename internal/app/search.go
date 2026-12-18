package app

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// searchTab finds the objects of a database by their names, and by what
// their definitions say.
type searchTab struct {
	a        *App
	conn     *connection.Conn
	database string

	query       *ui.Signal[string]
	definitions *ui.Signal[bool]
	// searched is the query the hits are of.
	searched  string
	hits      []db.SearchHit
	more      bool
	ver       *ui.Signal[uint64]
	searching *ui.Signal[bool]
	err       *ui.Signal[string]
	row       *ui.Signal[int]
}

type searchRow struct {
	idx int
	hit db.SearchHit
}

// openSearch opens the search of a database of a connection, "" for the
// one it connects to.
func (a *App) openSearch(cn *connection.Conn, database string) {
	if !cn.Config.Engine.IsSQL() {
		return
	}
	if a.ActivateTab(func(t widgets.Tab) bool {
		st, ok := t.(*searchTab)
		return ok && st.conn == cn && st.database == database
	}) {
		return
	}
	a.Connect(cn, func() {
		t := &searchTab{
			a:           a,
			conn:        cn,
			database:    database,
			query:       ui.NewSignal(""),
			definitions: ui.NewSignal(true),
			ver:         ui.NewSignal[uint64](0),
			searching:   ui.NewSignal(false),
			err:         ui.NewSignal(""),
			row:         ui.NewSignal(-1),
		}
		a.AddTab(t)
	})
}

func (t *searchTab) Title() string {
	if t.database != "" {
		return t.conn.Config.Name + " · " + t.database + " · search"
	}
	return t.conn.Config.Name + " · search"
}
func (t *searchTab) Connection() *connection.Conn { return t.conn }
func (t *searchTab) Icon() *ui.SVG                { return widgets.IconSearch }
func (t *searchTab) CloseReason() string          { return "" }
func (t *searchTab) Close()                       {}

// search runs the query, unless it is empty or running.
func (t *searchTab) search() {
	text := strings.TrimSpace(t.query.Peek())
	if text == "" || t.searching.Peek() {
		return
	}
	t.searching.Set(true)
	poolOf, definitions := t.conn.PoolFor(t.database), t.definitions.Peek()
	host.BackgroundResetOnPanic(t.a, func() { t.searching.Set(false) }, func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		d, err := poolOf(ctx)
		var hits []db.SearchHit
		var more bool
		if err == nil {
			hits, more, err = db.Search(ctx, d, text, definitions)
		}
		return func() {
			t.searching.Set(false)
			t.searched, t.hits, t.more = text, hits, more
			if err != nil {
				t.err.Set(err.Error())
			} else {
				t.err.Set("")
			}
			if len(hits) > 0 {
				t.row.Set(0)
			} else {
				t.row.Set(-1)
			}
			t.ver.Set(t.ver.Peek() + 1)
		}
	})
}

// open opens a hit: a table's rows, or its definition when that is
// where the text was found; a column's table's structure; an item's
// definition.
func (t *searchTab) open(h db.SearchHit) {
	switch {
	case h.Kind == db.KindColumn:
		t.a.OpenTable(t.conn, t.database, h.Object(), dataview.PageStructure)
	case h.IsObject():
		page := dataview.PageData
		if h.Excerpt != "" {
			page = dataview.PageDDL
		}
		t.a.OpenTable(t.conn, t.database, h.Object(), page)
	default:
		t.a.openItem(t.conn, t.database, h.Item())
	}
}

func (t *searchTab) View() {
	var list *ui.ListElement[searchRow, int]
	rows := func() []searchRow {
		t.ver.Get()
		out := make([]searchRow, len(t.hits))
		for i, h := range t.hits {
			out[i] = searchRow{idx: i, hit: h}
		}
		return out
	}
	ui.Column().Style(widgets.FlexFill).Children(func() {
		widgets.Bar("Search database", func() {
			in := widgets.SearchBox(t.query, "Find tables, columns, routines… by name or definition", 0)
			in.AutoFocus().Label("Search")
			widgets.ListKeys(in, t.row, func() int { return len(t.hits) }, func(i int) {
				if list != nil {
					list.ScrollTo(i, s.Center)
				}
			}, 0, func() {
				// Enter searches a new query, and opens the hit chosen
				// among those of the query searched.
				row := t.row.Peek()
				if strings.TrimSpace(t.query.Peek()) == t.searched && row >= 0 && row < len(t.hits) {
					t.open(t.hits[row])
				} else {
					t.search()
				}
			})
			ui.Checkbox(t.definitions, "In definitions").
				Tooltip("Search the queries of views and the bodies of routines and triggers too")
			widgets.OnClick(ui.PrimaryButton("Search"), func() string {
				return cmp.Or(
					widgets.When(t.searching.Get(), "The search is running"),
					widgets.When(strings.TrimSpace(t.query.Get()) == "", "Type what to search for first"),
				)
			}, t.search)
		})
		ui.Row().Style(s.Padding(widgets.PadBarY, widgets.PadBarX), s.Gap(widgets.Space(widgets.SpaceSM)), s.NoShrink(true), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Text(t.status).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.Grow(1), s.Shrink(1), s.SingleLine(true))
		})
		ui.DynamicOn(t.err.Get, func(msg string) {
			if msg != "" {
				ui.Text(msg).Style(s.TextColor(s.Palette.Danger), s.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD))).Selectable()
			}
		})
		ui.Show(func() bool {
			t.ver.Get()
			return len(t.hits) == 0 && t.err.Get() == "" && !t.searching.Get()
		}, func() {
			emptyTitle := func() string {
				t.ver.Get()
				if t.searched == "" {
					return "Search database objects"
				}
				return "No matching objects"
			}
			widgets.EmptyState(widgets.IconSearch, emptyTitle, t.status, nil)
		}, func() {
			widgets.ChosenRows(func() {
				list = ui.List(rows, func(r searchRow) int { return r.idx }, func(r searchRow, _ ui.ListRow) {
					t.hitRow(r.hit)
				}).Select(t.row).OnActivate(func(r searchRow) {
					t.open(r.hit)
				}).Style(s.Grow(1)).Label("Objects found")
				list.Dividers(s.Rule{Width: 1, Color: s.Palette.Border})
			})
		})
	})
}

// status says where the search looks, or what it found.
func (t *searchTab) status() string {
	t.ver.Get()
	where := t.conn.Config.Name
	if t.database != "" {
		where += " · " + t.database
	}
	switch {
	case t.searched == "":
		return "Searches every schema of " + where + "."
	case t.more:
		return fmt.Sprintf("The first %d objects matching %q in %s.", len(t.hits), t.searched, where)
	case len(t.hits) == 0:
		return fmt.Sprintf("Nothing matches %q in %s.", t.searched, where)
	}
	return widgets.Count(len(t.hits), "object") + fmt.Sprintf(" matching %q in %s.", t.searched, where)
}

// hitRow is a hit of the search.
func (t *searchTab) hitRow(h db.SearchHit) {
	ui.Column().Style(s.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)), s.Gap(widgets.Space(widgets.SpaceXXS))).Children(func() {
		ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
			ui.Icon(searchIcon(h)).Style(s.TextColor(widgets.MutedColor()), s.FontSize(widgets.IconMedium))
			name := h.Name
			switch {
			case h.Kind == db.KindColumn:
				name = h.Table + "." + h.Name
			case !h.IsObject():
				name = h.Item().Label()
			}
			ui.Text(name).Style(s.SingleLine(true), s.Shrink(1))
			if h.Kind == db.KindColumn {
				ui.Text(h.Detail).Style(widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()), s.SingleLine(true), s.Shrink(1))
			}
			ui.Spacer()
			ui.Text(h.Kind).Style(widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()))
			ui.Text(h.Schema).Style(widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()), s.SingleLine(true))
		})
		if h.Excerpt != "" {
			excerptIndent := float32(widgets.IconMedium) + widgets.Space(widgets.SpaceSM) // icon width + row gap
			ui.Text(h.Excerpt).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.SingleLine(true), s.Padding(0, excerptIndent))
		}
	})
}

func searchIcon(h db.SearchHit) *ui.SVG {
	switch {
	case h.Kind == db.KindColumn:
		return widgets.IconColumns
	case h.Kind == string(db.KindTable):
		return widgets.IconTable
	case h.IsObject():
		return widgets.IconView
	}
	return itemIcon(db.ItemKind(h.Kind))
}
