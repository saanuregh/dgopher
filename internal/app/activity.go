package app

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/safety"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// activityMax is how many rows a page shows.
const activityMax = 5000

// activityTab shows the sessions, locks and statistics of a server.
type activityTab struct {
	a     *App
	conn  *connection.Conn
	pages []db.ActivityPage
	page  *ui.Signal[int]

	src      dataview.Source
	grid     *dataview.Grid
	dataVer  *ui.Signal[uint64]
	err      *ui.Signal[string]
	loading  *ui.Signal[bool]
	auto     *ui.Signal[bool]
	loadedAt time.Time
	// gen counts the pages shown, for a read to tell its page is gone.
	gen int

	// Redis: its INFO, by field.
	info map[string]string
	// metrics and before are the last two reads of a Metrics page, for
	// its rates, and when they were read.
	metrics, before     map[string]float64
	metricsAt, beforeAt time.Time
	// selID is the ID of the session chosen, which follows it across
	// refreshes.
	selID          string
	syncedSettings uint64
}

func newActivityTab(a *App, cn *connection.Conn) *activityTab {
	t := &activityTab{
		a:              a,
		conn:           cn,
		page:           ui.NewSignal(0),
		grid:           dataview.NewGrid(),
		dataVer:        ui.NewSignal[uint64](0),
		err:            ui.NewSignal(""),
		loading:        ui.NewSignal(false),
		auto:           ui.NewSignal(true),
		pages:          cn.Config.Engine.ActivityPages(),
		syncedSettings: host.SettingsVersion(a),
	}
	t.refresh()
	return t
}

func (t *activityTab) Title() string                { return t.conn.Config.Name + " · activity" }
func (t *activityTab) Connection() *connection.Conn { return t.conn }
func (t *activityTab) Icon() *ui.SVG                { return widgets.IconClock }
func (t *activityTab) CloseReason() string          { return "" }
func (t *activityTab) Close()                       {}

func (t *activityTab) refresh() {
	if t.loading.Peek() {
		return
	}
	t.loading.Set(true)
	kv, pool := t.conn.KV(), t.conn.DB() // read on the main thread
	page, gen := t.pages[t.page.Peek()], t.gen
	host.BackgroundResetOnPanic(t.a, func() {
		if gen == t.gen {
			t.loading.Set(false)
		}
	}, func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var src dataview.Source
		var info map[string]string
		var err error
		switch {
		case kv != nil:
			info, src, err = redisActivity(ctx, kv)
		case pool != nil:
			var s *db.Session
			if s, err = pool.Session(ctx); err == nil {
				defer s.Close()
				var c *db.Cursor
				if c, err = s.Query(ctx, page.Query); err == nil {
					src.Cols = c.Columns
					src.Rows, err = c.Fetch(activityMax)
					c.Close()
				}
			}
		default:
			err = errors.New("not connected")
		}
		return func() {
			if gen != t.gen {
				return // another page shows now, whose read this is not
			}
			t.loadedAt = t.a.Now()
			t.loading.Set(false)
			if err != nil {
				msg := err.Error()
				if page.Hint != "" {
					msg += "\n\n" + page.Hint
				}
				t.err.Set(msg)
				return
			}
			t.err.Set("")
			if page.Metrics {
				t.adoptMetrics(src)
				return
			}
			t.adopt(src, info)
		}
	})
}

// showPage shows another page, read at once.
func (t *activityTab) showPage(i int) {
	t.page.Set(i)
	t.gen++
	t.src, t.info, t.selID, t.metrics, t.before = dataview.Source{}, nil, "", nil, nil
	t.err.Set("")
	t.grid = dataview.NewGrid()
	t.loading.Set(false) // the read of the page before goes unseen
	t.dataVer.Set(t.dataVer.Peek() + 1)
	t.refresh()
}

// SyncSettings refreshes the activity grid when grid font or format settings change.
func (t *activityTab) SyncSettings() {
	t.grid.Refresh(&t.src)
}

// redisActivity reads the server's INFO and its clients.
func redisActivity(ctx context.Context, kv *db.KV) (map[string]string, dataview.Source, error) {
	var src dataview.Source
	raw, err := kv.Client.Do(ctx, kv.Client.B().Info().Build()).ToString()
	if err != nil {
		return nil, src, err
	}
	info := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if k, v, ok := strings.Cut(line, ":"); ok && !strings.HasPrefix(line, "#") {
			info[k] = v
		}
	}
	list, err := kv.Client.Do(ctx, kv.Client.B().ClientList().Build()).ToString()
	if err != nil {
		return info, src, nil // CLIENT LIST may be forbidden by the ACL
	}
	names := []string{"id", "addr", "name", "age", "idle", "db", "cmd", "user"}
	for _, n := range names {
		src.Cols = append(src.Cols, db.ColumnInfo{Name: n})
	}
	for _, line := range strings.Split(strings.TrimSpace(list), "\n") {
		fields := map[string]string{}
		for _, f := range strings.Fields(line) {
			if k, v, ok := strings.Cut(f, "="); ok {
				fields[k] = v
			}
		}
		row := lists.Map(names, func(n string) any { return fields[n] })
		src.Rows = append(src.Rows, row)
	}
	return info, src, nil
}

// act stops a row's query or ends its session, once the user confirms.
func (t *activityTab) act(row []any, terminate bool) {
	var stmt, title string
	page := t.pages[t.page.Peek()]
	redis := t.conn.Config.Engine.IsKeyValue()
	switch {
	case redis:
		stmt, title = "CLIENT KILL ID "+db.Display(row[0]), "Disconnect client "+db.Display(row[0])+"?"
	case terminate:
		stmt, title = page.Kill(row), "End this session?"
	default:
		stmt, title = page.Stop(row), "Cancel this query?"
	}
	if stmt == "" {
		t.a.ShowError("Could not stop it", page.NoSession)
		return
	}
	// Stopping another session's work is exempt from read-only, which the
	// server enforces through its own privileges; the rest of the policy holds.
	policy := t.conn.Config
	policy.ReadOnly = false
	var verdict safety.Verdict
	if redis {
		verdict = safety.ReviewRedis(&policy, t.conn.KV(), strings.Fields(stmt))
	} else {
		verdict = safety.ReviewSQL(&policy, safety.Analyze(&policy, []string{stmt}))
	}
	if verdict.Blocked != "" {
		t.a.RecordBlocked(t.conn, verdict.Blocked, stmt)
		t.a.ShowError("Could not stop it", verdict.Blocked)
		return
	}
	v := safety.Verdict{Confirm: true, Reasons: []string{"This acts on another user's work on " + t.conn.Config.Name + ":\n" + t.describe(row)}}
	if t.conn.Config.ReadOnly {
		v.Reasons = append(v.Reasons, "The connection is read-only, but stopping queries is not a write: the server decides whether you may.")
	}
	v.Reasons = append(v.Reasons, verdict.Reasons...)
	v.TypeName = verdict.TypeName || (terminate && t.conn.Config.Env == db.Production)
	cn := t.conn
	t.a.AskConfirm(cn, v, title, "Stop", stmt, func() {
		kv, pool, cfg := cn.KV(), cn.DB(), cn.Config // read on the main thread
		t.a.Background(func() func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			var err error
			switch {
			case kv != nil:
				_, err = kv.Do(ctx, strings.Fields(stmt))
			case pool != nil:
				_, err = pool.SQL.ExecContext(ctx, stmt)
			default:
				err = errors.New("not connected")
			}
			t.a.RecordRun(cfg, audit.KindKill, "", stmt, -1, 0, err)
			return func() {
				if err != nil {
					t.a.ShowReport(widgets.ErrorReportOf("Could not stop it", err))
					return
				}
				t.a.Toast("Done: "+stmt, "", nil)
				t.refresh()
			}
		})
	})
}

func (t *activityTab) View() {
	c := ui.Current()
	a := t.a

	var stopTimer func()
	stopAuto := func() {
		if stopTimer != nil {
			stopTimer()
			stopTimer = nil
		}
	}
	schedule := func() {
		stopAuto()
		page := t.pages[t.page.Peek()]
		if !page.Live || !t.auto.Peek() || t.loading.Peek() {
			return
		}
		wait := 2*time.Second - c.Now().Sub(t.loadedAt)
		if wait <= 0 {
			t.refresh()
			return
		}
		stopTimer = c.After(wait, func() {
			stopTimer = nil
			t.refresh()
		})
	}
	type autoState struct {
		page    int
		auto    bool
		loading bool
	}
	ui.Watch(func() autoState {
		return autoState{t.page.Get(), t.auto.Get(), t.loading.Get()}
	}, func(_, _ autoState) {
		schedule()
	})
	ui.OnCleanup(stopAuto)
	host.OnSettingsChange(t.a, &t.syncedSettings, t.SyncSettings)

	ui.Column().Style(widgets.FlexFill).Children(func() {
		widgets.Bar("Server activity", func() {
			if len(t.pages) > 1 {
				names := lists.Map(t.pages, func(p db.ActivityPage) string { return p.Name })
				ui.Segmented(t.page, names...).Label("Page").Style(widgets.FontSize(widgets.TextBody)).OnChange(func() {
					t.showPage(t.page.Peek())
				})
			} else {
				ui.Text("Server activity").Style(style.FontWeight(style.Bold))
			}
			ui.Show(func() bool { return !t.pages[t.page.Get()].Metrics }, func() {
				ui.Text(func() string {
					t.dataVer.Get()
					return widgets.Count(len(t.src.Rows), "row")
				}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
			})
			ui.Spacer()
			ui.Show(func() bool { return t.pages[t.page.Get()].Live }, func() {
				ui.Checkbox(t.auto, "Refresh every 2 seconds")
			})
			widgets.ToolButton(widgets.IconRefresh, "Refresh", "Read the page now").OnClick(t.refresh)
			// What acts on a row keeps its place, unavailable until one is
			// chosen: coming and going, it would move Refresh under the
			// pointer.
			noneWhy := func() string {
				return widgets.When(t.selected() == nil, "Choose a row first")
			}
			if t.conn.KV() != nil {
				widgets.OnClick(ui.Button("Disconnect Client").Key("disconnect-client"), noneWhy, func() {
					if row := ui.Untrack(t.selected); row != nil {
						t.act(row, true)
					}
				})
			} else {
				ui.DynamicOn(t.page.Get, func(idx int) {
					page := t.pages[idx]
					if page.Stop != nil {
						widgets.OnClick(ui.Button("Cancel Query").Key("cancel-query"), noneWhy, func() {
							if row := ui.Untrack(t.selected); row != nil {
								t.act(row, false)
							}
						})
					}
					if page.Kill != nil {
						widgets.OnClick(ui.Button("End Session").Key("end-session"), noneWhy, func() {
							if row := ui.Untrack(t.selected); row != nil {
								t.act(row, true)
							}
						})
					}
				})
			}
		})
		ui.DynamicOn(func() [2]string {
			t.dataVer.Get()
			errMsg := t.err.Get()
			if errMsg != "" {
				return [2]string{errMsg, ""}
			}
			page := t.pages[t.page.Get()]
			if page.EmptyHint != "" && t.src.Cols != nil && len(t.src.Rows) == 0 {
				return [2]string{"", page.EmptyHint}
			}
			return [2]string{}
		}, func(msg [2]string) {
			if msg[0] != "" {
				ui.Text(msg[0]).Style(style.TextColor(style.Palette.Danger), style.Padding(widgets.Pad(widgets.SpaceMD))).Selectable()
			} else if msg[1] != "" {
				ui.Text(msg[1]).Style(style.TextColor(widgets.MutedColor()), style.Padding(widgets.Pad(widgets.SpaceMD))).Selectable()
			}
		})
		ui.DynamicOn(func() struct {
			page int
			ver  uint64
		} {
			return struct {
				page int
				ver  uint64
			}{t.page.Get(), t.dataVer.Get()}
		}, func(st struct {
			page int
			ver  uint64
		}) {
			page := t.pages[st.page]
			switch {
			case page.Metrics:
				t.metricsView()
			case t.info != nil:
				t.redisMetrics()
			}
		})
		ui.DynamicOn(func() struct {
			page    int
			hasCols bool
		} {
			t.dataVer.Get()
			return struct {
				page    int
				hasCols bool
			}{t.page.Get(), t.src.Cols != nil}
		}, func(st struct {
			page    int
			hasCols bool
		}) {
			if st.hasCols {
				t.grid.View(a, &t.src)
			}
		})
	})
}

func (t *activityTab) selected() []any {
	t.dataVer.Get()
	sel := t.grid.SelRow()
	order := t.grid.ViewOrder(&t.src)
	if sel < 0 || sel >= len(order) {
		t.selID = ""
		return nil
	}
	r := order[sel]
	if r >= len(t.src.Rows) {
		return nil
	}
	t.selID = db.Display(t.src.Rows[r][0])
	return t.src.Rows[r]
}

// describe writes a session's row for a confirmation: who, and what.
func (t *activityTab) describe(row []any) string {
	var parts []string
	for i, col := range t.src.Cols {
		if i < len(row) && row[i] != nil && db.Display(row[i]) != "" {
			parts = append(parts, col.Name+": "+widgets.OneLine(db.Display(row[i]), 160))
		}
	}
	return strings.Join(parts, "\n")
}

// adoptMetrics keeps a Metrics page's read, and the one before it, for
// the rates between them.
func (t *activityTab) adoptMetrics(src dataview.Source) {
	if len(src.Rows) != 1 {
		t.err.Set(fmt.Sprintf("the metrics came back as %d rows", len(src.Rows)))
		return
	}
	m := map[string]float64{}
	for i, col := range src.Cols {
		m[col.Name], _ = strconv.ParseFloat(db.Display(src.Rows[0][i]), 64)
	}
	t.before, t.beforeAt = t.metrics, t.metricsAt
	t.metrics, t.metricsAt = m, t.a.Now()
	t.dataVer.Set(t.dataVer.Peek() + 1)
}

// metricsView shows a server's figures as tiles: what it holds now, and
// what it does per second, between the last two reads.
func (t *activityTab) metricsView() {
	m := t.metrics
	if m == nil {
		return
	}
	rate := func(name string) string {
		secs := t.metricsAt.Sub(t.beforeAt).Seconds()
		if t.before == nil || secs <= 0 {
			return "…"
		}
		return widgets.HumanCount(int64((m[name]-t.before[name])/secs + 0.5))
	}
	tilesView([][2]string{
		{"Uptime", uptime(strconv.Itoa(int(m["uptime"])))},
		{"Queries running", strconv.Itoa(int(m["queries"]))},
		{"Connections", strconv.Itoa(int(m["connections"]))},
		{"Memory", widgets.HumanBytes(int64(m["memory"]))},
		{"Merges running", strconv.Itoa(int(m["merges"]))},
		{"Active parts", widgets.HumanCount(int64(m["parts"]))},
		{"Load average", strconv.FormatFloat(m["load"], 'f', 2, 64)},
		{"Queries per second", rate("queries_run")},
		{"Rows read per second", rate("rows_read")},
		{"Rows inserted per second", rate("rows_inserted")},
	})
}

// tilesView shows figures as tiles, a name above each.
func tilesView(tiles [][2]string) {
	ui.Row().Style(style.Padding(widgets.Pad(widgets.SpaceMD)), style.Gap(widgets.Space(widgets.SpaceMD)), style.Wrap(true)).Children(func() {
		for _, tl := range tiles {
			ui.Column().Style(style.Width(170), style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)), style.Gap(widgets.Space(widgets.SpaceXS)), style.Radius(widgets.RadiusLarge), style.BorderWidth(1), style.BorderColor(style.Palette.Border)).Label(tl[0]).Children(func() {
				ui.Text(tl[0]).Style(widgets.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()))
				ui.Text(tl[1]).Style(widgets.FontSize(widgets.TextHeading), style.FontWeight(style.Bold), style.SingleLine(true))
			})
		}
	})
}

// redisMetrics shows the figures of INFO that say how the server is.
func (t *activityTab) redisMetrics() {
	if t.conn.Config.Redis.Mode == db.RedisCluster {
		ui.Text("These are the figures, and the clients, of one node of the cluster.").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.Padding(widgets.Pad(widgets.SpaceMD, widgets.SpaceMD, 0)))
	}
	tilesView([][2]string{
		// As the connection identified it: Valkey's own, not the Redis it
		// forked.
		{"Version", t.conn.Version},
		{"Uptime", uptime(t.info["uptime_in_seconds"])},
		{"Clients", t.info["connected_clients"]},
		{"Memory", t.info["used_memory_human"]},
		{"Peak memory", t.info["used_memory_peak_human"]},
		{"Ops per second", t.info["instantaneous_ops_per_sec"]},
		{"Hit rate", hitRate(t.info["keyspace_hits"], t.info["keyspace_misses"])},
		{"Role", t.info["role"]},
	})
	var spaces []string
	for k, v := range t.info {
		if strings.HasPrefix(k, "db") && strings.Contains(v, "keys=") {
			spaces = append(spaces, k+"  "+v)
		}
	}
	sort.Strings(spaces)
	if len(spaces) > 0 {
		ui.Text(strings.Join(spaces, "\n")).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.Padding(widgets.Pad(0, widgets.SpaceMD, widgets.SpaceSM)))
	}
}

func uptime(s string) string {
	n, err := strconv.Atoi(s)
	if err != nil {
		return s
	}
	d := time.Duration(n) * time.Second
	if d > 48*time.Hour {
		return fmt.Sprintf("%d days", int(d.Hours()/24))
	}
	return d.String()
}

func hitRate(hits, misses string) string {
	h, err1 := strconv.ParseFloat(hits, 64)
	m, err2 := strconv.ParseFloat(misses, 64)
	if err1 != nil || err2 != nil || h+m == 0 {
		return "—"
	}
	return fmt.Sprintf("%.1f%%", h/(h+m)*100)
}

// activitySupported reports whether an engine's server activity is
// offered: an engine's with pages to show, and a SQL server's, whose
// activity says why it has none.
func activitySupported(e db.Engine) bool {
	return len(e.ActivityPages()) > 0 || (e.IsSQL() && !e.IsFile())
}

// openActivity opens a connection's server activity.
func (a *App) openActivity(cn *connection.Conn) {
	if len(cn.Config.Engine.ActivityPages()) == 0 {
		a.ShowError("No server activity", cn.Config.Engine.Label()+" runs inside this app: there is no server to watch.")
		return
	}
	if a.ActivateTab(func(t widgets.Tab) bool { at, ok := t.(*activityTab); return ok && at.conn == cn }) {
		return
	}
	a.Connect(cn, func() { a.AddTab(newActivityTab(a, cn)) })
}

// adopt shows a refresh. The rows come back in another order: the one
// chosen stays chosen by its ID, never by its place, which another
// session may now hold.
func (t *activityTab) adopt(src dataview.Source, info map[string]string) {
	t.info, t.src = info, src
	t.grid.Refresh(&t.src)
	found := -1
	if t.selID != "" {
		for pos, data := range t.grid.ViewOrder(&t.src) {
			if data < len(src.Rows) && db.Display(src.Rows[data][0]) == t.selID {
				found = pos
				break
			}
		}
	}
	t.grid.SetSelRow(&t.src, found)
	if found < 0 {
		t.selID = "" // it ended
	}
	t.dataVer.Set(t.dataVer.Peek() + 1)
}
