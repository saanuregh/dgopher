package query

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/params"
	"dgopher/internal/safety"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/optionalserver"
	"dgopher/internal/testutil/servers"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/widgets"
)

// Explain shows the plan's steps with the advice about them, as a flame
// graph too; Explain Analyze refuses an engine that explains without
// running, and a statement that writes.
func TestPlanView(t *testing.T) {
	t.Parallel()
	_, tt, cn, q := openEditor(t, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"}, 1200, 800, "SELECT * FROM things WHERE kind = 'a' ORDER BY name")
	cn.DB().SQL.Exec(`CREATE TABLE things (name TEXT, kind TEXT)`)
	q.Run(RunExplain)
	testutil.WaitFor(t, tt, "the plan", func() bool { r := q.current(); return !q.Running && r != nil && r.plan != nil })
	r := q.current()
	if len(r.advice) != 2 || !tt.HasText("SCAN things") || !testutil.HasTextContaining(tt, "SCAN reads every row of things") {
		t.Fatalf("advice %+v, texts %q", r.advice, tt.Texts())
	}
	testutil.Snapshot(t, tt, "plan")
	r.modeSig().Set(planFlame)
	tt.Frame()
	testutil.Snapshot(t, tt, "plan-flame")
	if err := tt.Click("SCAN things"); err != nil {
		t.Fatal(err)
	}
	if sel := r.selSig().Peek(); sel == nil || !strings.HasPrefix(sel.Op, "SCAN") {
		t.Fatalf("chosen %+v", sel)
	}
	r.modeSig().Set(planRows)
	tt.Frame()
	q.Run(RunExplainAnalyze)
	tt.Frame()
	if !testutil.HasTextContaining(tt, "explains a statement without running it") && !strings.Contains(q.messages[len(q.messages)-1].text, "without running") {
		t.Fatalf("messages %+v", q.messages)
	}
}

// MariaDB's Explain Analyze, ANALYZE FORMAT=JSON, reads as the statement
// it runs, a SELECT: its rows show as a plan all the same.
func TestIntegrationMariaDBExplainAnalyzePlan(t *testing.T) {
	testutil.Integration(t)
	optionalserver.SkipUnless(t, "mariadb")
	cfg := db.Config{ID: "maria", Name: "maria", Engine: db.MariaDB, Host: servers.Host, Port: servers.MariaDB.Port, User: servers.MariaDB.User, Password: servers.MariaDB.Password, Database: servers.MariaDB.Database}
	_, tt, _, q := openEditor(t, cfg, 1000, 700, "SELECT COUNT(*) FROM information_schema.TABLES")
	for _, mode := range []RunMode{RunExplain, RunExplainAnalyze} {
		q.Run(mode)
		testutil.WaitFor(t, tt, "the run", func() bool { return !q.Running && q.current() != nil })
		if r := q.current(); r.err != "" || r.plan == nil || mode == RunExplainAnalyze && !r.plan.Analyzed {
			t.Fatalf("mode %d, %s: error %q, plan %+v", mode, r.sql, r.err, r.plan)
		}
	}
}

// TiDB's Explain and Explain Analyze, FORMAT='tidb_json', read as plans,
// the second as run.
func TestIntegrationTiDBExplainPlan(t *testing.T) {
	testutil.Integration(t)
	optionalserver.SkipUnless(t, "tidb")
	cfg := db.Config{ID: "tidb", Name: "tidb", Engine: db.TiDB, Host: servers.Host, Port: servers.TiDB.Port, User: servers.TiDB.User, Password: servers.TiDB.Password, Database: servers.TiDB.Database}
	_, tt, _, q := openEditor(t, cfg, 1000, 700, "SELECT COUNT(*) FROM information_schema.TABLES")
	for _, mode := range []RunMode{RunExplain, RunExplainAnalyze} {
		q.Run(mode)
		testutil.WaitFor(t, tt, "the run", func() bool { return !q.Running && q.current() != nil })
		if r := q.current(); r.err != "" || r.plan == nil || (mode == RunExplainAnalyze) != r.plan.Analyzed {
			t.Fatalf("mode %d, %s: error %q, plan %+v", mode, r.sql, r.err, r.plan)
		}
	}
}

// CockroachDB's Explain and Explain Analyze, its text tree, read as
// plans, the second as run.
func TestIntegrationCockroachDBExplainPlan(t *testing.T) {
	testutil.Integration(t)
	optionalserver.SkipUnless(t, "cockroachdb")
	cfg := db.Config{ID: "crdb", Name: "crdb", Engine: db.CockroachDB, Host: servers.Host, Port: servers.CockroachDB.Port, User: servers.CockroachDB.User, Password: servers.CockroachDB.Password, Database: servers.CockroachDB.Database}
	_, tt, _, q := openEditor(t, cfg, 1000, 700, "SELECT count(*) FROM information_schema.tables")
	for _, mode := range []RunMode{RunExplain, RunExplainAnalyze} {
		q.Run(mode)
		testutil.WaitFor(t, tt, "the run", func() bool { return !q.Running && q.current() != nil })
		if r := q.current(); r.err != "" || r.plan == nil || (mode == RunExplainAnalyze) != r.plan.Analyzed {
			t.Fatalf("mode %d, %s: error %q, plan %+v", mode, r.sql, r.err, r.plan)
		}
	}
}

// An explain's steps run on the editor's session around its statement,
// audited as the app's own: Before, the statement, Read, whose rows are
// the result's, then After, which runs when the statement fails too. A
// temporary table, the session's own, shows them.
func TestExplainStepsRunAroundStatement(t *testing.T) {
	t.Parallel()
	a := newFakeQueryHost(t)
	path := filepath.Join(t.TempDir(), "steps.db")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: path})
	tt := testutil.NewTester(t, a.view, 1000, 700)
	q := newEditor(t, a, tt, cn, "")
	explain := &db.ExplainRun{
		Before: []string{"CREATE TEMP TABLE plan_steps (step TEXT)"},
		Read:   "SELECT group_concat(step, ',') AS steps FROM plan_steps",
		After:  []string{"DROP TABLE plan_steps"},
	}
	run := func(sql string, explain *db.ExplainRun) *result {
		t.Helper()
		q.execute(safety.Analyze(&cn.Config, []string{sql}), true, explain, nil)
		testutil.WaitFor(t, tt, sql, func() bool { return !q.Running && q.current() != nil })
		return q.current()
	}
	if r := run("INSERT INTO plan_steps VALUES ('statement')", explain); r.err != "" || r.view == nil || len(r.view.Rows()) != 1 || db.Display(r.view.Rows()[0][0]) != "statement" {
		t.Fatalf("result: error %q, view %+v", r.err, r.view)
	}
	var steps []string
	for _, e := range a.Events {
		if e.Purpose == purposeExplain {
			steps = append(steps, e.Statement)
		}
	}
	if want := []string{explain.Before[0], explain.Read, explain.After[0]}; !slices.Equal(steps, want) {
		t.Fatalf("audited steps %q, want %q; events %+v", steps, want, a.Events)
	}
	if !slices.ContainsFunc(a.Events, func(e audit.Event) bool {
		return e.Statement == "INSERT INTO plan_steps VALUES ('statement')" && e.Purpose == ""
	}) {
		t.Fatalf("the statement not audited as the user's: %+v", a.Events)
	}
	// After ran: the table is gone, and goes again after a statement that
	// fails.
	if r := run("INSERT INTO missing VALUES (1)", explain); !strings.Contains(r.err, "missing") {
		t.Fatalf("a failing statement: %q", r.err)
	}
	if r := run("SELECT * FROM plan_steps", nil); !strings.Contains(r.err, "no such table") {
		t.Fatalf("After did not run: %q", r.err)
	}
}

// Compare shows the plan of the explain before, kept when a run replaced
// it, beside the new one, with how the query changed; advice naming an
// index offers its CREATE INDEX to put in the editor after the statement,
// never running it.
func TestPlanCompare(t *testing.T) {
	t.Parallel()
	_, tt, cn, q := openEditor(t, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"}, 1400, 800, "SELECT * FROM things WHERE kind = 'a'")
	cn.DB().SQL.Exec(`CREATE TABLE things (name TEXT, kind TEXT)`)
	explain := func() *result {
		t.Helper()
		q.Run(RunExplain)
		testutil.WaitFor(t, tt, "the plan", func() bool { r := q.current(); return !q.Running && r != nil && r.plan != nil })
		return q.current()
	}
	r := explain()
	r.modeSig().Set(planCompare)
	tt.Frame()
	if !tt.HasText("No plan to compare with yet") {
		t.Fatalf("no empty state: %q", tt.Texts())
	}

	cn.DB().SQL.Exec(`CREATE INDEX things_kind ON things (kind)`)
	r = explain()
	r.modeSig().Set(planCompare)
	tt.Frame()
	if r.compareWithSig().Peek() != q.previousPlan.plan || !tt.HasText("SCAN things") || !testutil.HasTextContaining(tt, "SEARCH things USING INDEX things_kind") ||
		!tt.HasText(previousPlanName) || !tt.HasText("This explain") || !testutil.HasTextContaining(tt, "SCAN reads every row of things") {
		t.Fatalf("compare with %p, previous %p: %q", r.compareWithSig().Peek(), q.previousPlan.plan, tt.Texts())
	}
	testutil.Snapshot(t, tt, "plan-compare")
	if err := tt.Click("SCAN things"); err != nil {
		t.Fatal(err)
	}
	if r.compareSelSig().Peek() == nil || r.selSig().Peek() != nil {
		t.Fatalf("chose %+v of the plan before, %+v of this", r.compareSelSig().Peek(), r.selSig().Peek())
	}

	// A pinned plan result stays, one more to compare with; the previous
	// explain is still the one a run last replaced.
	first := q.previousPlan.plan
	r.pinned = true
	q.bumpResults()
	pinned := r
	r = explain()
	options := q.compareOptions(r)
	if len(options) != 2 || options[0].plan != first || options[1].plan != pinned.plan {
		t.Fatalf("options %q", lists.Map(options, func(s planSide) string { return s.name }))
	}

	// The statement of advice shows with Insert into Editor and Copy.
	r.advice = append(r.advice, db.Advice{Node: r.plan.Root, Text: "An index would help.", SQL: "CREATE INDEX t_k_idx ON things (kind);"})
	r.modeSig().Set(planCompare)
	tt.Frame()
	r.modeSig().Set(planTree)
	tt.Frame()
	testutil.Snapshot(t, tt, "plan-index-advice")
	if err := tt.Click("Insert into Editor"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if q.Editor.Text() != "SELECT * FROM things WHERE kind = 'a';\n\nCREATE INDEX t_k_idx ON things (kind);" {
		t.Fatalf("editor %q", q.Editor.Text())
	}
	// The palette has the plan's views and the statement's actions too.
	run := func(title string) {
		t.Helper()
		i := slices.IndexFunc(q.resultCommands(), func(c widgets.Command) bool { return c.Title == title })
		if i < 0 {
			t.Fatalf("no command %q", title)
		}
		q.resultCommands()[i].Run()
		tt.Frame()
	}
	run("Compare Plans")
	if r.modeSig().Peek() != planCompare {
		t.Fatalf("plan mode %d", r.modeSig().Peek())
	}
	run("Insert Suggested Index into Editor")
	if got := strings.Count(q.Editor.Text(), "CREATE INDEX t_k_idx ON things (kind);"); got != 2 {
		t.Fatalf("editor %q", q.Editor.Text())
	}
	var count int
	cn.DB().SQL.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name = 't_k_idx'`).Scan(&count)
	if count != 0 {
		t.Fatal("Insert ran the statement")
	}
}

func TestPlanChange(t *testing.T) {
	t.Parallel()
	plan := func(analyzed bool, cost, time float64) *db.Plan {
		n := &db.PlanNode{Cost: cost, Rows: -1, ActualRows: -1, Time: time, Loops: -1}
		return &db.Plan{Root: n, Analyzed: analyzed}
	}
	for _, c := range []struct {
		before, after *db.Plan
		text          string
		better        int
	}{
		{plan(true, 100, 412.3), plan(true, 4, 0.9), "ran in 412.3 ms → 0.900 ms (-99.8%)", 1},
		{plan(false, 100, -1), plan(true, 200, 3), "estimated cost 100 → 200 (+100.0%)", -1},
		{plan(false, -1, -1), plan(false, -1, -1), "1 → 1 steps", 0},
		{plan(false, 0, -1), plan(false, 0, -1), "estimated cost 0 → 0", 0},
	} {
		if text, better := planChange(c.before, c.after); text != c.text || better != c.better {
			t.Errorf("%q %d, want %q %d", text, better, c.text, c.better)
		}
	}
}

// Explain Analyze of a partitioned table on PostgreSQL offers one index,
// on the table: the catalog tells what each partition is part of.
func TestIntegrationPlanIndexOnPartitionedTable(t *testing.T) {
	testutil.Integration(t)
	_, tt, cn, q := openEditor(t, testutil.PGConfig(), 1200, 760, "SELECT * FROM zz_plan_parts WHERE g = 5")
	for _, sql := range []string{"DROP TABLE IF EXISTS zz_plan_parts",
		"CREATE TABLE zz_plan_parts (id int, g int) PARTITION BY RANGE (id)",
		"CREATE TABLE zz_plan_parts_a PARTITION OF zz_plan_parts FOR VALUES FROM (0) TO (10001)",
		"CREATE TABLE zz_plan_parts_b PARTITION OF zz_plan_parts FOR VALUES FROM (10001) TO (20001)",
		"INSERT INTO zz_plan_parts SELECT i, i % 1000 FROM generate_series(1, 20000) i", "ANALYZE zz_plan_parts"} {
		if _, err := cn.DB().SQL.Exec(sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	t.Cleanup(func() { cn.DB().SQL.Exec("DROP TABLE IF EXISTS zz_plan_parts") })
	q.Run(RunExplainAnalyze)
	testutil.WaitFor(t, tt, "the plan", func() bool { r := q.current(); return !q.Running && r != nil && r.plan != nil })
	var offered []string
	for _, a := range q.current().advice {
		if a.SQL != "" {
			offered = append(offered, a.SQL)
		}
	}
	if want := []string{"CREATE INDEX zz_plan_parts_g_idx ON public.zz_plan_parts (g);"}; !slices.Equal(offered, want) {
		t.Fatalf("offered %q, want %q", offered, want)
	}
}

// Explain Analyze re-checks statements after ${var} parameters are bound,
// refusing write or side-effect expressions before anything reaches the DB,
// while allowing read-only bindings.
func TestExplainAnalyzeRefusesBoundWriteParam(t *testing.T) {
	t.Parallel()
	cfg := db.Config{ID: "duck", Name: "duck", Engine: db.DuckDB, Database: ":memory:", Env: db.Development, Commit: db.CommitManual}
	a, tt, cn, q := openEditor(t, cfg, 1200, 800, "SELECT ${expr}")
	if _, err := cn.DB().SQL.Exec(`CREATE SEQUENCE seq; CREATE TABLE items (id INT); INSERT INTO items VALUES (1)`); err != nil {
		t.Fatal(err)
	}

	// Side-effect expression bound via ${expr} must be refused and never run.
	if err := dataview.SaveParamValue(q.Conn.Project, "duck", "${expr}", params.Input{Value: "nextval('seq')"}); err != nil {
		t.Fatal(err)
	}
	q.Run(RunExplainAnalyze)
	tt.Frame()
	if q.Running || len(q.results) != 0 {
		t.Fatalf("side-effect param was not refused: running=%v results=%d", q.Running, len(q.results))
	}
	if len(q.messages) == 0 || !strings.Contains(q.messages[len(q.messages)-1].text, "only one that reads") {
		t.Fatalf("expected Explain Analyze refusal message, got %+v", q.messages)
	}
	for _, e := range a.Events {
		if e.Kind == audit.KindStatement && strings.Contains(e.Statement, "nextval") {
			t.Fatalf("side-effect statement reached DB: %+v", e)
		}
	}
	var seqVal int
	if err := cn.DB().SQL.QueryRow(`SELECT nextval('seq')`).Scan(&seqVal); err != nil || seqVal != 1 {
		t.Fatalf("sequence advanced before our check: val=%d err=%v", seqVal, err)
	}

	// Write CTE / DELETE bound via ${cte} must also be refused.
	q.Editor.SetText("WITH x AS (SELECT 1), ${cte} SELECT * FROM x")
	if err := dataview.SaveParamValue(q.Conn.Project, "duck", "${cte}", params.Input{Value: "d AS (DELETE FROM items RETURNING *)"}); err != nil {
		t.Fatal(err)
	}
	q.Run(RunExplainAnalyze)
	tt.Frame()
	if q.Running || len(q.results) != 0 {
		t.Fatalf("write CTE param was not refused: running=%v results=%d", q.Running, len(q.results))
	}
	var count int
	if err := cn.DB().SQL.QueryRow(`SELECT count(*) FROM items`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("items modified: count=%d err=%v", count, err)
	}

	// Read-only ${expr} binding still succeeds and produces an analyzed plan.
	q.Editor.SetText("SELECT ${expr}")
	if err := dataview.SaveParamValue(q.Conn.Project, "duck", "${expr}", params.Input{Value: "1 + 1"}); err != nil {
		t.Fatal(err)
	}
	q.Run(RunExplainAnalyze)
	testutil.WaitFor(t, tt, "the analyzed plan", func() bool { r := q.current(); return !q.Running && r != nil && r.plan != nil })
	if r := q.current(); r.err != "" || r.plan == nil || !r.plan.Analyzed {
		t.Fatalf("read-only Explain Analyze failed: err=%q plan=%+v", r.err, r.plan)
	}
}
