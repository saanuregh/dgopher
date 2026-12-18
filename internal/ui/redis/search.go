package redis

import (
	"cmp"
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/redact"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// searchHits is how many documents a search shows.
const searchHits = 100

// newIndexTemplate is what New Index puts in the console to complete.
const newIndexTemplate = "FT.CREATE idx ON HASH PREFIX 1 doc: SCHEMA title TEXT"

// searchState is the Search panel: the server's indexes, the chosen one's
// description, and a search of it.
type searchState struct {
	asked    bool
	loading  *ui.Signal[bool]
	err      *ui.Signal[string]
	indexes  *ui.Signal[[]string]
	index    *ui.Signal[int] // the chosen index's row
	info     *ui.Signal[*db.SearchIndex]
	query    *ui.Signal[string]
	total    *ui.Signal[int64]
	hits     *ui.Signal[[]db.IndexHit]
	searched *ui.Signal[bool]
	reads    int // counts the reads: a slower one's result is dropped
}

func (s *searchState) ensure() {
	if s.loading == nil {
		s.loading = ui.NewSignal(false)
	}
	if s.err == nil {
		s.err = ui.NewSignal("")
	}
	if s.indexes == nil {
		s.indexes = ui.NewSignalFunc[[]string](nil, nil)
	}
	if s.index == nil {
		s.index = ui.NewSignal(-1)
	}
	if s.info == nil {
		s.info = ui.NewSignal[*db.SearchIndex](nil)
	}
	if s.query == nil {
		s.query = ui.NewSignal("")
	}
	if s.total == nil {
		s.total = ui.NewSignal[int64](0)
	}
	if s.hits == nil {
		s.hits = ui.NewSignalFunc[[]db.IndexHit](nil, nil)
	}
	if s.searched == nil {
		s.searched = ui.NewSignal(false)
	}
}

func (s *searchState) chosen() string {
	idx := s.index.Get()
	indexes := s.indexes.Get()
	if idx >= 0 && idx < len(indexes) {
		return indexes[idx]
	}
	return ""
}

func (s *searchState) chosenPeek() string {
	idx := s.index.Peek()
	indexes := s.indexes.Peek()
	if idx >= 0 && idx < len(indexes) {
		return indexes[idx]
	}
	return ""
}

// loadIndexes reads the server's search indexes, and the chosen one's
// description.
func (r *Tab) loadIndexes() {
	s := &r.search
	s.ensure()
	s.asked = true
	s.loading.Set(true)
	s.err.Set("")
	s.reads++
	chosen, read := s.chosenPeek(), s.reads
	kv := r.requireKV(s.loading, s.err)
	if kv == nil {
		return
	}
	r.loadLatest(func() bool { return read == s.reads }, s.loading, s.err, 30*time.Second, func(ctx context.Context) (func(), error) {
		indexes, err := kv.SearchIndexes(ctx)
		var info *db.SearchIndex
		if err == nil && chosen != "" {
			if i, ierr := kv.SearchIndexInfo(ctx, chosen); ierr == nil {
				info = &i
			} else {
				err = ierr
			}
		}
		return func() {
			idx := -1
			for i, name := range indexes {
				if name == chosen {
					idx = i
				}
			}
			if idx < 0 {
				info = nil
			}
			s.indexes.Set(indexes)
			s.index.Set(idx)
			s.info.Set(info)
		}, err
	})
}

// runSearch searches the chosen index.
func (r *Tab) runSearch() {
	s := &r.search
	s.ensure()
	index := s.chosenPeek()
	if index == "" {
		return
	}
	s.loading.Set(true)
	s.err.Set("")
	s.reads++
	cfg, query, read := r.conn.Config, strings.TrimSpace(s.query.Peek()), s.reads
	kv := r.requireKV(s.loading, s.err)
	if kv == nil {
		return
	}
	host.BackgroundResetOnPanic(r.a, func() {
		if read == s.reads {
			s.loading.Set(false)
		}
	}, func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		start := time.Now()
		total, hits, err := kv.Search(ctx, index, query, searchHits)
		// Pass the command through redact.Redis only; App.sealed() uses the
		// raw statement to scrub echoed secrets from err before redacting it.
		stmt := redact.Redis([]string{"FT.SEARCH", index, cmp.Or(query, "*"), "LIMIT", "0", strconv.Itoa(searchHits)})
		r.a.RecordRun(cfg, audit.KindCommand, cfg.Database, stmt, int64(len(hits)), time.Since(start), err)
		return func() {
			if read != s.reads {
				return
			}
			s.loading.Set(false)
			s.searched.Set(true)
			if err != nil {
				s.err.Set(err.Error())
				return
			}
			s.total.Set(total)
			s.hits.Set(hits)
		}
	})
}

func (r *Tab) searchActions() {
	s := &r.search
	s.ensure()
	ui.Link("Refresh", "").Style(widgets.FontSize(widgets.TextSmall)).OnClick(r.loadIndexes)
	ui.Show(func() bool { return !r.isReadOnly() }, func() {
		ui.Link("New Index…", "").Style(widgets.FontSize(widgets.TextSmall)).OnClick(func() {
			// FT.CREATE's schema is the index: written in the console, its
			// syntax and help beside it.
			r.panel.Set(panelConsole)
			r.consoleIn.Set(newIndexTemplate)
			r.caretToEnd.Set(true)
		})
		ui.Show(func() bool { return s.chosen() != "" }, func() {
			ui.Link("Drop Index", "").Style(widgets.FontSize(widgets.TextSmall)).OnClick(func() {
				if index := s.chosenPeek(); index != "" {
					r.a.AskDiscard("Drop the index "+index+"?", "The index goes; the keys it indexes stay.", "Drop Index", func() {
						r.write([]string{"FT.DROPINDEX", index}, r.loadIndexes)
					})
				}
			})
		})
	})
}

func (r *Tab) searchView() {
	c := ui.Current()
	s := &r.search
	s.ensure()
	type searchGate struct {
		connected bool
		hasSearch bool
		name      string
		engine    db.Engine
		dbName    string
	}
	ui.DynamicOn(func() searchGate {
		r.a.TrackConn(r.conn)
		kv := r.conn.KV()
		return searchGate{
			connected: kv != nil,
			hasSearch: kv != nil && kv.HasSearch(),
			name:      r.conn.Config.Name,
			engine:    r.conn.Config.Engine,
			dbName:    r.conn.Config.Database,
		}
	}, func(g searchGate) {
		if !g.connected || !g.hasSearch {
			note := g.name + " is not connected."
			if g.connected {
				note = "This server has no search."
				if rules, ok := db.KeyValue(g.engine); ok {
					note = rules.NoSearchNote()
				}
			}
			ui.Text(note).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)))
			return
		}
		if g.dbName != "" && g.dbName != "0" {
			ui.Text("Search indexes are of database 0, and this connection opens database "+g.dbName+": connect to database 0 to search.").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)))
			return
		}
		if !s.asked {
			c.Post(func() {
				if !s.asked {
					r.loadIndexes()
				}
			})
		}
		ui.Row().Style(style.Grow(1), style.Align(style.Stretch)).Children(func() {
			ui.Column().Style(style.Width(200), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 1, 0, 0)).Children(func() {
				list := ui.List(func() []indexedRow[string] { return indexedRows(s.indexes.Get()) }, func(it indexedRow[string]) int { return it.index }, func(it indexedRow[string], _ ui.ListRow) {
					ui.Text(it.item).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceMD)), style.SingleLine(true))
				}).Select(s.index).Style(style.Grow(1)).Label("Search indexes")
				list.OnChange(func() {
					s.hits.Set(nil)
					s.searched.Set(false)
					s.info.Set(nil)
					r.loadIndexes()
				})
			})
			ui.Column().Style(style.Grow(1), style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)), style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
				ui.Show(func() bool { return s.err.Get() != "" }, func() {
					widgets.FormError(s.err).Selectable()
				})
				ui.DynamicOn(s.info.Get, func(info *db.SearchIndex) {
					if info == nil {
						ui.Dynamic(func() {
							indexes := s.indexes.Get()
							loading := s.loading.Get()
							chosen := s.chosen()
							if len(indexes) == 0 && !loading {
								ui.Text("The server has no search index yet.").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
							} else if chosen == "" {
								ui.Text("Choose an index to search it.").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
							}
						})
						return
					}
					fields := lists.Map(info.Fields, func(f db.IndexField) string { return f.As + " " + f.Type })
					ui.Textf("%s keys starting %s · %s documents · %s", info.On, strings.Join(info.Prefixes, ", "), widgets.HumanCount(info.Docs), strings.Join(fields, ", ")).
						Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true)).Tooltip(strings.Join(fields, ", "))
					ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
						ui.TextInput(s.query).Placeholder("A query, e.g. hello @n:[1 10], * for every document").
							OnSubmit(r.runSearch).
							Style(style.Font(widgets.MonoFont), style.Grow(1)).
							Label("Search query")
						ui.Button("Search").OnClick(r.runSearch)
					})
					ui.Show(s.searched, func() {
						ui.Text(func() string {
							return fmt.Sprintf("%s documents match; the first %d show.", widgets.HumanCount(s.total.Get()), len(s.hits.Get()))
						}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
					})
					ui.List(s.hits, func(h db.IndexHit) string { return h.Key }, func(h db.IndexHit, _ ui.ListRow) {
						row := widgets.RowButton(h.Key, false)
						row.Children(func() {
							ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceMD)), style.Width(style.Fill)).Children(func() {
								ui.Text(h.Key).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.Width(220), style.SingleLine(true))
								parts := lists.Map(h.Fields, func(f [2]string) string { return f[0] + "=" + f[1] })
								ui.Text(widgets.OneLine(strings.Join(parts, "  "), 300)).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Grow(1), style.Shrink(1))
							})
						})
						row.OnClick(func() {
							r.open(h.Key)
						})
					}).Style(style.Grow(1)).Label("Documents found")
				})
			})
		})
	})
}
