package app

import (
	"context"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/redisserver"
	"dgopher/internal/testutil/servers"
	"dgopher/internal/ui/dataview"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func newTestActivityTab(a *App, cn *connection.Conn, pages []db.ActivityPage, page int) *activityTab {
	return &activityTab{
		a:       a,
		conn:    cn,
		grid:    dataview.NewGrid(),
		pages:   pages,
		page:    ui.NewSignal(page),
		dataVer: ui.NewSignal[uint64](0),
		err:     ui.NewSignal(""),
		loading: ui.NewSignal(false),
		auto:    ui.NewSignal(true),
	}
}

// Cancel and End session pass the safety policy, as a connection that
// only reads, being exempt, may still stop another user's work.
func TestActivityGoesThroughPolicy(t *testing.T) {
	t.Parallel()
	ask := func(cfg db.Config, terminate bool) (title string, reasons []string, typeName bool, preview string) {
		t.Helper()
		a := newTestApp(t)
		cn := addConn(a, cfg)
		at := newTestActivityTab(a, cn, cfg.Engine.ActivityPages(), 0)
		row := []any{int64(42), "ada"}
		at.src = dataview.Source{Cols: []db.ColumnInfo{{Name: "pid"}, {Name: "user"}}, Rows: [][]any{row}}
		at.act(row, terminate)
		cf := a.confirm.Peek()
		if cf == nil {
			t.Fatalf("%s: no confirmation asked (alert %v)", cfg.Name, a.frontAlert())
		}
		return cf.Title, cf.Reasons, cf.TypeName, cf.Preview
	}
	_, reasons, _, preview := ask(db.Config{ID: "ro", Name: "ro", Engine: db.Postgres, ReadOnly: true}, false)
	if preview != "SELECT pg_cancel_backend(42)" || !strings.Contains(strings.Join(reasons, "\n"), "read-only") ||
		!strings.Contains(reasons[0], "acts on another user's work") {
		t.Fatalf("read-only cancel: %q %q", preview, reasons)
	}
	if _, _, typeName, _ := ask(db.Config{ID: "prod", Name: "prod", Engine: db.Postgres, Env: db.Production}, true); !typeName {
		t.Fatal("End session on production does not ask for the name")
	}
	if _, _, typeName, _ := ask(db.Config{ID: "my", Name: "my", Engine: db.MySQL, Env: db.Development}, false); typeName {
		t.Fatal("Cancel on development asks for the name")
	}
	_, reasons, typeName, preview := ask(db.Config{ID: "rd", Name: "rd", Engine: db.Redis, Env: db.Production, ReadOnly: true}, true)
	if preview != "CLIENT KILL ID 42" || !typeName || len(reasons) < 3 {
		t.Fatalf("Redis: %q %q %v", preview, reasons, typeName)
	}
}

// A page that loads empty says why, when its engine knows why it may be.
func TestActivityEmptyPageHint(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "maria", Name: "maria", Engine: db.MariaDB})
	pages := db.MariaDB.ActivityPages()
	stats := slices.IndexFunc(pages, func(p db.ActivityPage) bool { return p.Name == "Statistics" })
	at := newTestActivityTab(a, cn, pages, stats)
	at.src = dataview.Source{Cols: []db.ColumnInfo{{Name: "query"}}}
	tt := testutil.NewTester(t, at.View, 1200, 800)
	tt.Frame()
	if !testutil.HasTextContaining(tt, "performance_schema=ON") {
		t.Fatalf("no hint on an empty page: %q", tt.Texts())
	}
	at.src.Rows = [][]any{{"SELECT 1"}}
	at.dataVer.Set(at.dataVer.Peek() + 1)
	tt.Frame()
	if testutil.HasTextContaining(tt, "performance_schema=ON") {
		t.Fatalf("a hint on a page with rows: %q", tt.Texts())
	}
}

// A row naming no session, as a YugabyteDB lock held on another node, is
// not stopped: the app says why, asking nothing.
func TestActivityRowWithoutSession(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "yb", Name: "yb", Engine: db.YugabyteDB})
	pages := db.YugabyteDB.ActivityPages()
	locks := slices.IndexFunc(pages, func(p db.ActivityPage) bool { return p.Name == "Locks" })
	at := newTestActivityTab(a, cn, pages, locks)
	row := []any{nil, "ada"}
	at.src = dataview.Source{Cols: []db.ColumnInfo{{Name: "pid"}, {Name: "user"}}, Rows: [][]any{row}}
	for _, terminate := range []bool{false, true} {
		at.act(row, terminate)
		if cf := a.confirm.Peek(); cf != nil {
			t.Fatalf("terminate %v: asked %q", terminate, cf.Preview)
		}
		if al := a.frontAlert(); al == nil || !strings.Contains(al.report.Detail, "yb_cancel_transaction") {
			t.Fatalf("terminate %v: alert %+v", terminate, al)
		}
		a.alerts = nil
	}
}

func TestServerActivity(t *testing.T) {
	testutil.Integration(t)
	rs := redisserver.Get(t)
	a := newTestApp(t)
	cases := []db.Config{
		testutil.PGConfig(),
		{ID: "my", Name: "my", Engine: db.MySQL, Host: servers.Host, Port: servers.MySQL.Port, User: servers.MySQL.User, Password: servers.MySQL.Password, Database: servers.MySQL.Database},
		{ID: "ch", Name: "ch", Engine: db.ClickHouse, Host: servers.Host, Port: servers.ClickHouse.Port, User: servers.ClickHouse.User, Password: servers.ClickHouse.Password},
		{ID: "rd", Name: "rd", Engine: db.Engine(rs.Engine), Host: redisserver.Host, Port: rs.Port},
	}
	tt := testutil.NewTester(t, a.viewMain, 1360, 760)
	for _, cfg := range cases {
		cn := addConn(a, cfg)
		a.openActivity(cn)
		testutil.WaitFor(t, tt, cfg.Name+" activity", func() bool {
			at, ok := a.ActiveTab().(*activityTab)
			return ok && at.conn == cn
		})
		at := a.ActiveTab().(*activityTab)
		// Every page reads; one may fail only to say what the server lacks.
		for i, page := range at.pages {
			if i > 0 {
				at.showPage(i)
			}
			testutil.WaitFor(t, tt, cfg.Name+" "+page.Name, func() bool {
				return !at.loading.Peek() && (at.src.Cols != nil || at.metrics != nil || at.err.Peek() != "")
			})
			if errMsg := at.err.Peek(); errMsg != "" && (page.Hint == "" || !strings.Contains(errMsg, page.Hint)) {
				t.Fatalf("%s %s: %s", cfg.Name, page.Name, errMsg)
			}
			testutil.Snapshot(t, tt, "activity-"+string(cfg.Engine)+"-"+strings.ToLower(page.Name))
		}
	}
}

// The Version tile of a server of Redis's family is its own: Valkey's,
// not the Redis 7.2.4 it reports for compatibility.
func TestRedisActivityVersion(t *testing.T) {
	testutil.Integration(t)
	rs := redisserver.Get(t)
	cfg := db.Config{ID: "rd", Name: "rd", Engine: db.Engine(rs.Engine), Host: redisserver.Host, Port: rs.Port}
	kv, err := db.OpenRedis(context.Background(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, version, err := kv.Identify(context.Background())
	kv.Close()
	if err != nil || version == "" {
		t.Fatalf("identified version %q, %v", version, err)
	}
	a := newTestApp(t)
	cn := addConn(a, cfg)
	tt := testutil.NewTester(t, a.viewMain, 1360, 760)
	a.openActivity(cn)
	testutil.WaitFor(t, tt, "the figures", func() bool {
		at, ok := a.ActiveTab().(*activityTab)
		return ok && !at.loading.Peek() && at.info != nil
	})
	tt.Frame()
	if !tt.HasText(version) || rs.Valkey() && tt.HasText("7.2.4") {
		t.Fatalf("the activity shows %q, not version %q", tt.Texts(), version)
	}
}

// A Metrics page reads twice for its rates.
func TestClickHouseMetrics(t *testing.T) {
	testutil.Integration(t)
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "ch", Name: "ch", Engine: db.ClickHouse, Host: servers.Host, Port: servers.ClickHouse.Port, User: servers.ClickHouse.User, Password: servers.ClickHouse.Password})
	tt := testutil.NewTester(t, a.viewMain, 1360, 760)
	a.openActivity(cn)
	testutil.WaitFor(t, tt, "the activity", func() bool { _, ok := a.ActiveTab().(*activityTab); return ok })
	at := a.ActiveTab().(*activityTab)
	at.showPage(slices.IndexFunc(at.pages, func(p db.ActivityPage) bool { return p.Metrics }))
	testutil.WaitFor(t, tt, "two reads", func() bool { return at.before != nil })
	if at.err.Peek() != "" || at.metrics["uptime"] <= 0 || !tt.HasText("Queries per second") || !at.metricsAt.After(at.beforeAt) {
		t.Fatalf("metrics %v: %q", at.metrics, at.err.Peek())
	}
}

// The session chosen in the activity stays chosen as refreshes reorder
// the sessions: Stop never reaches another one.
func TestActivityKeepsTheChosenSession(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	at := newTestActivityTab(a, nil, nil, 0)
	cols := []db.ColumnInfo{{Name: "pid"}, {Name: "user"}}
	at.adopt(dataview.Source{Cols: cols, Rows: [][]any{{int64(11), "ada"}, {int64(22), "grace"}}}, nil)
	at.grid.ViewOrder(&at.src)
	at.grid.SetSelRow(&at.src, 1)
	if row := at.selected(); db.Display(row[0]) != "22" {
		t.Fatalf("chose %v", row)
	}
	// Grace's session now comes first, a new one second.
	at.adopt(dataview.Source{Cols: cols, Rows: [][]any{{int64(22), "grace"}, {int64(33), "eve"}, {int64(11), "ada"}}}, nil)
	at.grid.ViewOrder(&at.src)
	if row := at.selected(); row == nil || db.Display(row[0]) != "22" {
		t.Fatalf("after the refresh, the choice is %v", row)
	}
	// Gone: nothing is chosen.
	at.adopt(dataview.Source{Cols: cols, Rows: [][]any{{int64(11), "ada"}}}, nil)
	at.grid.ViewOrder(&at.src)
	if row := at.selected(); row != nil {
		t.Fatalf("an ended session is still chosen: %v", row)
	}
}

// The Locks page shows a session waiting for a lock, and the session it
// waits for.
func TestLocksShowWhoWaits(t *testing.T) {
	testutil.Integration(t)
	testutil.SeedPostgres(t)
	for _, c := range []struct {
		cfg               db.Config
		setup, hold, wait []string
	}{
		{cfg: testutil.PGConfig(),
			hold: []string{"BEGIN", "LOCK TABLE shop.customers IN ACCESS EXCLUSIVE MODE"},
			wait: []string{"SELECT count(*) FROM shop.customers"}},
		{cfg: db.Config{ID: "my", Name: "my", Engine: db.MySQL, Host: servers.Host, Port: servers.MySQL.Port, User: servers.MySQL.User, Password: servers.MySQL.Password, Database: servers.MySQL.Database},
			setup: []string{"DROP TABLE IF EXISTS it_locks", "CREATE TABLE it_locks (id int primary key, n int)", "INSERT INTO it_locks VALUES (1, 0)"},
			hold:  []string{"START TRANSACTION", "SELECT * FROM it_locks WHERE id = 1 FOR UPDATE"},
			wait:  []string{"UPDATE it_locks SET n = 1 WHERE id = 1"}},
	} {
		t.Run(string(c.cfg.Engine), func(t *testing.T) {
			ctx := context.Background()
			d, err := db.Open(ctx, c.cfg, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			for _, q := range c.setup {
				if _, err := d.SQL.ExecContext(ctx, q); err != nil {
					t.Fatal(q, err)
				}
			}
			holder, _ := d.SQL.Conn(ctx)
			waiter, _ := d.SQL.Conn(ctx)
			for _, q := range c.hold {
				if _, err := holder.ExecContext(ctx, q); err != nil {
					t.Fatal(q, err)
				}
			}
			waited := make(chan error, 1)
			go func() {
				_, err := waiter.ExecContext(ctx, c.wait[0])
				waited <- err
			}()
			defer func() {
				holder.ExecContext(ctx, "ROLLBACK")
				<-waited
				holder.Close()
				waiter.Close()
			}()
			a := newTestApp(t)
			cn := addConn(a, c.cfg)
			tt := testutil.NewTester(t, a.viewMain, 1360, 760)
			a.openActivity(cn)
			testutil.WaitFor(t, tt, "the activity", func() bool { _, ok := a.ActiveTab().(*activityTab); return ok })
			at := a.ActiveTab().(*activityTab)
			at.showPage(slices.IndexFunc(at.pages, func(p db.ActivityPage) bool { return p.Name == "Locks" }))
			waitsFor := -1
			testutil.WaitFor(t, tt, "a lock waited for", func() bool {
				if at.loading.Peek() || at.src.Cols == nil {
					return false
				}
				waitsFor = slices.IndexFunc(at.src.Cols, func(col db.ColumnInfo) bool { return col.Name == "waits_for" })
				for _, r := range at.src.Rows {
					if r[waitsFor] != nil && db.Display(r[waitsFor]) != "" {
						return true
					}
				}
				at.refresh()
				return false
			})
			if at.err.Peek() != "" {
				t.Fatal(at.err.Peek())
			}
		})
	}
}
