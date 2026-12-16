package redis

import (
	"context"
	"strings"
	"testing"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/redact"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/redisserver"
	"dgopher/internal/ui/host/hosttest"
)

// Opening a key audits that its value was read, once.
func TestOpeningKeyAuditsItsRead(t *testing.T) {
	testutil.Integration(t)
	rs := redisserver.Get(t)
	a := hosttest.NewFakeHost(t)
	cfg := db.Config{ID: "r", Name: "Cache", Engine: db.Engine(rs.Engine), Host: redisserver.Host, Port: rs.Port, Database: "2", Env: db.Staging}
	cn := a.AddConn(cfg)
	ctx := context.Background()
	kv, err := db.OpenRedis(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	kv.Do(ctx, []string{"FLUSHDB"})
	kv.Do(ctx, []string{"SET", "greeting", "hello"})
	kv.Do(ctx, []string{"HSET", "user:42", "name", "Ada", "plan", "pro"})
	kv.Close()
	tt := testutil.NewTester(t, a.View, 1360, 860)
	a.Connect(cn, func() { a.AddTab(New(a, cn)) })
	testutil.WaitFor(t, tt, "redis tab", func() bool { return len(a.Tabs) == 1 })
	r := a.Tabs[0].(*Tab)
	testutil.WaitFor(t, tt, "keys", func() bool { return len(r.keys) == 2 })

	read := func(key, wantType string) []audit.Event {
		before := len(a.Events)
		r.open(key)
		testutil.WaitFor(t, tt, key, func() bool { return !r.loadingKey.Peek() && r.info.Peek().Type == wantType })
		return a.Events[before:]
	}
	events := read("greeting", "string")
	want := "read the value of string key greeting"
	if len(events) != 1 || events[0].Kind != audit.KindCommand || events[0].Detail != want || events[0].Statement != "" || events[0].Origin != audit.OriginApp {
		t.Fatalf("opening a string audited %+v, want one %q", events, want)
	}
	events = read("user:42", "hash")
	want = "read the value of hash key user:42"
	if len(events) != 1 || events[0].Detail != want || events[0].Rows != 2 {
		t.Fatalf("opening a hash audited %+v, want one %q of 2 rows", events, want)
	}
}

// Each secondary Redis read (search, pagination, full string, time series,
// vector detail, and memory analysis) records an audit event, with secrets in
// search queries redacted.
func TestReadsAuditEvents(t *testing.T) {
	f := newFakeRedis(t, func(args []string) any {
		switch strings.ToUpper(args[0]) {
		case "SCAN":
			return []any{"0", []any{"k1"}}
		case "DBSIZE":
			return int64(1)
		case "TYPE":
			return fakeStatus("string")
		case "MEMORY":
			return int64(64)
		case "PTTL":
			return int64(-1)
		case "FT.SEARCH":
			return []any{int64(1), "doc:1", []any{"title", "hello"}}
		case "HSCAN":
			return []any{"0", []any{"role", "admin"}}
		case "GET":
			return "full-value"
		case "TS.INFO":
			return []any{"totalSamples", int64(2), "firstTimestamp", int64(1700000000000), "lastTimestamp", int64(1700000060000)}
		case "TS.RANGE":
			return []any{[]any{int64(1700000000000), "1.5"}, []any{int64(1700000060000), "2.5"}}
		case "VEMB":
			return []any{"0.1", "0.2"}
		case "VSIM":
			return []any{"item1", "1.0", "item2", "0.9"}
		}
		return unhandled{}
	})
	a, tt, _, r := openFake(t, f, db.Development)

	await := func(what string, run func(), done func() bool) []audit.Event {
		t.Helper()
		before := len(a.RecordedEvents())
		run()
		testutil.WaitFor(t, tt, what, done)
		return a.RecordedEvents()[before:]
	}

	// 1. Search passes the raw FT.SEARCH command to RecordRun so App.sealed()
	// can scrub echoed secrets from server errors before redacting the statement.
	r.search.indexes.Set([]string{"idx"})
	r.search.index.Set(0)
	r.search.query.Set("postgres://admin:supersecret@db.internal/app")
	evs := await("runSearch", r.runSearch, func() bool { return !r.search.loading.Peek() && r.search.searched.Peek() })
	if len(evs) != 1 || evs[0].Kind != audit.KindCommand || evs[0].Rows != 1 ||
		!strings.Contains(evs[0].Statement, "FT.SEARCH idx") {
		t.Fatalf("runSearch audited %+v", evs)
	}
	if errMsg := redact.Error("Syntax error near 'supersec'", evs[0].Statement); strings.Contains(errMsg, "supersec") {
		t.Fatalf("redact.Error failed to scrub echoed secret using recorded statement %q: %q", evs[0].Statement, errMsg)
	}
	if red := redact.Secrets(evs[0].Statement); strings.Contains(red, "supersecret") {
		t.Fatalf("redact.Secrets left secret in %q", red)
	}

	// 2. loadMore (next page of hash items).
	r.selected.Set("user:42")
	r.info.Set(db.KeyInfo{Type: "hash"})
	r.itemsDone.Set(false)
	r.loadingKey.Set(false)
	evs = await("loadMore", r.loadMore, func() bool { return !r.loadingKey.Peek() && r.itemsDone.Peek() })
	if len(evs) != 1 || evs[0].Kind != audit.KindCommand || evs[0].Detail != "read more items of hash key user:42" || evs[0].Rows != 1 {
		t.Fatalf("loadMore audited %+v", evs)
	}

	// 3. loadWhole (full string value).
	r.selected.Set("big")
	r.info.Set(db.KeyInfo{Type: "string"})
	r.whole.Set(false)
	evs = await("loadWhole", r.loadWhole, func() bool { return !r.loadingKey.Peek() && r.whole.Peek() })
	if len(evs) != 1 || evs[0].Kind != audit.KindCommand || evs[0].Detail != "read the whole value of string key big" || evs[0].Rows != -1 {
		t.Fatalf("loadWhole audited %+v", evs)
	}

	// 4. loadSeries (time series info + range).
	r.selected.Set("cpu")
	evs = await("loadSeries", r.loadSeries, func() bool { return !r.series.loading.Peek() && r.series.source.Peek() != nil })
	if len(evs) != 1 || evs[0].Kind != audit.KindCommand || evs[0].Detail != "read the samples of time series key cpu" || evs[0].Rows != 2 {
		t.Fatalf("loadSeries audited %+v", evs)
	}

	// 5. loadVector (vector + similar elements).
	r.selected.Set("emb")
	evs = await("loadVector", func() { r.loadVector("item1") }, func() bool { return !r.vector.loading.Peek() && len(r.vector.vector.Peek()) == 2 })
	if len(evs) != 1 || evs[0].Kind != audit.KindCommand || evs[0].Detail != "read the vector of item1 in vector set key emb" || evs[0].Rows != 2 {
		t.Fatalf("loadVector audited %+v", evs)
	}

	// 6. analyseMemory.
	evs = await("analyseMemory", r.analyseMemory, func() bool { return r.memory.cancel == nil && r.memory.report.Peek() != nil })
	if len(evs) != 1 || evs[0].Kind != audit.KindCommand || evs[0].Detail != "analysed memory of up to 10k keys" || evs[0].Rows != 1 {
		t.Fatalf("analyseMemory audited %+v", evs)
	}
}
