package redis

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/redisserver"
	"dgopher/internal/ui/host/hosttest"

	"github.com/egoist/mygo/ui"
)

func TestRedisBrowser(t *testing.T) {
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
	for i := range 40 {
		kv.Do(ctx, []string{"SET", "session:" + string(rune('a'+i%26)) + string(rune('0'+i/26)), `{"user":42,"roles":["admin"]}`, "EX", "3600"})
	}
	kv.Do(ctx, []string{"HSET", "user:42", "name", "Ada", "email", "ada@example.com", "plan", "pro"})
	kv.Do(ctx, []string{"RPUSH", "queue:emails", "welcome:42", "digest:7"})
	kv.Close()
	tt := testutil.NewTester(t, a.View, 1360, 860)
	a.Connect(cn, func() { a.AddTab(New(a, cn)) })
	testutil.WaitFor(t, tt, "redis tab", func() bool { return len(a.Tabs) == 1 })
	r := a.Tabs[0].(*Tab)

	testutil.WaitFor(t, tt, "keys", func() bool { return len(r.keys) == 42 })
	r.expanded.Add(folderNode("user:"))
	r.open("user:42")
	testutil.WaitFor(t, tt, "hash", func() bool { return len(r.fields.Peek()) == 3 })
	r.runConsole(`HGET user:42 name`)
	testutil.WaitFor(t, tt, "console", func() bool { return len(r.consoleLog.Peek()) == 2 })
	if log := r.consoleLog.Peek(); log[1].text != `"Ada"` {
		t.Fatalf("console %+v", log)
	}
	testutil.Snapshot(t, tt, "redis")

	// Another separator: no key has it, so none is in a folder.
	cn.Config.KeySeparator = "."
	cn.Changed()
	tt.Frame()
	if n := len(r.children[""]); n != 42 {
		t.Fatalf("%d keys at the top with the separator '.', want 42", n)
	}
	cn.Config.KeySeparator = ""
	cn.Changed()

	kv, err = db.OpenRedis(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer kv.Close()
	args := []string{"HSET", "big:hash"}
	for i := range 1200 {
		args = append(args, fmt.Sprintf("f%04d", i), "v")
	}
	kv.Do(ctx, args)
	kv.Do(ctx, []string{"SET", "big:string", strings.Repeat("x", stringStart+10)})

	r.open("big:hash")
	testutil.WaitFor(t, tt, "the hash's first page", func() bool { return !r.loadingKey.Peek() && len(r.fields.Peek()) > 0 })
	for !r.itemsDone.Peek() {
		r.loadMore()
		testutil.WaitFor(t, tt, "a page", func() bool { return !r.loadingKey.Peek() })
	}
	if fields := r.fields.Peek(); len(fields) != 1200 || fields[0].Name != "f0000" || fields[1199].Name != "f1199" {
		t.Fatalf("%d fields read, in order: %s … %s", len(fields), fields[0].Name, fields[len(fields)-1].Name)
	}
	r.open("big:string")
	testutil.WaitFor(t, tt, "the string's start", func() bool { return !r.loadingKey.Peek() && r.info.Peek().Type == "string" })
	if r.whole.Peek() || len(r.value.Peek()) != stringStart {
		t.Fatalf("a string past %d bytes read whole: %d bytes", stringStart, len(r.value.Peek()))
	}
	r.loadWhole()
	testutil.WaitFor(t, tt, "the whole string", func() bool { return r.whole.Peek() })

	// Export the user's key, delete the sessions and the user, import it.
	file := filepath.Join(t.TempDir(), "keys.jsonl")
	r.openBulk(bulkExport)
	b := r.bulk.Peek()
	b.pattern.Set("user:*")
	b.path.Set(file)
	r.exportKeys(b)
	testutil.WaitFor(t, tt, "the export", func() bool { return !b.running.Peek() })
	if b.err.Peek() != "" || !strings.Contains(b.result.Peek(), "Exported 1 keys") {
		t.Fatalf("export: %q %q", b.err.Peek(), b.result.Peek())
	}
	for _, pattern := range []string{"session:*", "user:*"} {
		r.openBulk(bulkDelete)
		b = r.bulk.Peek()
		b.pattern.Set(pattern)
		r.countKeys(b)
		testutil.WaitFor(t, tt, "the count", func() bool { return !b.running.Peek() && b.counted.Peek() == pattern })
		r.deleteKeys(b)
		if a.Confirm == nil || !a.Confirm.TypeName == (cfg.Env == db.Production) {
			t.Fatal("deleting keys by pattern is not confirmed")
		}
		confirmDialog(a)
		testutil.WaitFor(t, tt, "the deletion", func() bool { return !b.running.Peek() && b.result.Peek() != "" })
	}
	if n, _ := kv.DBSize(ctx); n != 3 {
		t.Fatalf("%d keys left, want the queue and the two big ones", n)
	}
	r.openBulk(bulkImport)
	b = r.bulk.Peek()
	r.readImport(b, file)
	testutil.WaitFor(t, tt, "the file read", func() bool { return !b.running.Peek() && b.dumps.Peek() != nil })
	r.importKeys(b)
	testutil.WaitFor(t, tt, "the import", func() bool { return !b.running.Peek() && b.result.Peek() != "" })
	if v, err := kv.Do(ctx, []string{"HGET", "user:42", "email"}); err != nil || v != "ada@example.com" {
		t.Fatalf("imported user: %v %v", v, err)
	}

	// The console completes a command's name, then shows its syntax.
	r.bulk.Peek().open.Set(false)
	testutil.WaitFor(t, tt, "the commands' help", func() bool { return r.docs.Peek() != nil && r.bulk.Peek() == nil })
	if err := tt.Click("Command"); err != nil {
		t.Fatal(err)
	}
	tt.Type("hge")
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if r.consoleIn.Peek() != "HGET" {
		t.Fatalf("hge completed as %q, want HGET", r.consoleIn.Peek())
	}
	tt.Type(" ")
	tt.Frame()
	if !tt.HasText("HGET key field") {
		t.Fatalf("no help for HGET after %q: %v", r.consoleIn.Peek(), tt.Texts())
	}
	r.consoleIn.Set("")

	// A file of commands runs, once confirmed, to the first that fails.
	cmds := filepath.Join(t.TempDir(), "seed.redis")
	os.WriteFile(cmds, []byte("# seed\nSET seed:a 1\nINCR seed:a\nHSET seed:a f v\nSET seed:b 2\n"), 0o600)
	before := len(r.consoleLog.Peek())
	r.runCommandFile(cmds)
	if a.Confirm == nil || !strings.Contains(a.Confirm.Title, "Run 4 commands") {
		t.Fatalf("a file of writes is not confirmed: %+v", a.Confirm)
	}
	confirmDialog(a)
	testutil.WaitFor(t, tt, "the file", func() bool { return r.file.Peek() == nil && len(r.consoleLog.Peek()) > before+1 })
	if v, _ := kv.Do(ctx, []string{"GET", "seed:a"}); v != "2" {
		t.Fatalf("seed:a is %v, want 2", v)
	}
	if v, _ := kv.Do(ctx, []string{"GET", "seed:b"}); v != nil {
		t.Fatalf("a command after the failing one ran: seed:b is %v", v)
	}
	if log := r.consoleLog.Peek(); !log[len(log)-1].err || !strings.Contains(log[len(log)-1].text, "WRONGTYPE") {
		t.Fatalf("the failure is not shown last: %+v", log[len(log)-1])
	}

	// The panels below the keys: the commands the server runs, its slow
	// log, and the keys' memory.
	r.panel.Set(panelMonitor)
	r.startMonitor()
	testutil.WaitFor(t, tt, "the monitor", func() bool {
		kv.Do(ctx, []string{"GET", "monitored"})
		return slices.ContainsFunc(r.monitor.lines.Peek(), func(l monitorItem) bool { return strings.Contains(l.Command, "monitored") })
	})
	r.monitor.cancel()
	testutil.WaitFor(t, tt, "the monitor to stop", func() bool { return r.monitor.cancel == nil })
	if r.monitor.err.Peek() != "" {
		t.Fatal(r.monitor.err.Peek())
	}
	r.panel.Set(panelSlowLog)
	testutil.WaitFor(t, tt, "the slow log", func() bool { return r.slow.asked && !r.slow.loading.Peek() })
	if r.slow.err.Peek() != "" {
		t.Fatal(r.slow.err.Peek())
	}
	tt.Frame()
	testutil.Snapshot(t, tt, "redis-slow-log")
	// Valkey's command log also tells large requests and replies apart.
	if rs.Valkey() {
		if !tt.HasText("Command Log") || !tt.HasText("Large requests") {
			t.Fatalf("Valkey's panel: %q", tt.Texts())
		}
		// Every request is large for a moment.
		was, err := kv.Do(ctx, []string{"CONFIG", "GET", "commandlog-request-larger-than"})
		if err != nil {
			t.Fatal(err)
		}
		kv.Do(ctx, []string{"CONFIG", "SET", "commandlog-request-larger-than", "0"})
		kv.Do(ctx, []string{"SET", "large", strings.Repeat("z", 300)})
		kv.Do(ctx, []string{"CONFIG", "SET", "commandlog-request-larger-than", was.([]any)[1].(string)})
		defer kv.Do(ctx, []string{"COMMANDLOG", "RESET", "large-request"})
		if err := tt.Click("Large requests"); err != nil {
			t.Fatal(err)
		}
		testutil.WaitFor(t, tt, "the large requests", func() bool {
			return commandLogs[r.slow.shown.Peek()].log == db.LogLargeRequest && !r.slow.loading.Peek()
		})
		if r.slow.err.Peek() != "" || !tt.HasText("Size") {
			t.Fatalf("large requests: %q, %q", r.slow.err.Peek(), tt.Texts())
		}
		testutil.Snapshot(t, tt, "redis-command-log")
	} else if !tt.HasText("Slow Log") || tt.HasText("Large requests") {
		t.Fatalf("Redis's panel: %q", tt.Texts())
	}
	r.panel.Set(panelMemory)
	r.analyseMemory()
	testutil.WaitFor(t, tt, "the analysis", func() bool { return r.memory.cancel == nil })
	if rep := r.memory.report.Peek(); r.memory.err.Peek() != "" || rep == nil || rep.Largest[0].Key != "big:hash" && rep.Largest[0].Key != "big:string" {
		t.Fatalf("analysis %q %+v", r.memory.err.Peek(), rep)
	}
	testutil.Snapshot(t, tt, "redis-memory")

	// Messages published to a channel listened to show as they come.
	r.panel.Set(panelPubSub)
	r.pubsub.listenIn.Set("news orders.*")
	r.listen()
	testutil.WaitFor(t, tt, "a message", func() bool {
		kv.Do(ctx, []string{"PUBLISH", "orders.eu", "42"})
		return slices.ContainsFunc(r.pubsub.messages.Peek(), func(m pubSubItem) bool { return m.Pattern == "orders.*" && m.Message == "42" })
	})
	r.pubsub.cancel()
	testutil.WaitFor(t, tt, "the subscription to end", func() bool { return r.pubsub.cancel == nil })

	// A list's item is removed at its index, not the first of its value.
	kv.Do(ctx, []string{"RPUSH", "dup:list", "a", "b", "a"})
	r.open("dup:list")
	testutil.WaitFor(t, tt, "the list", func() bool { return !r.loadingKey.Peek() && len(r.fields.Peek()) == 3 })
	r.write([]string{"EVAL", removeListItem, "1", "dup:list", "2", "a"}, r.loadKey)
	testutil.WaitFor(t, tt, "the removal", func() bool { return !r.loadingKey.Peek() && len(r.fields.Peek()) == 2 })
	if v, _ := kv.Do(ctx, []string{"LRANGE", "dup:list", "0", "-1"}); fmt.Sprint(v) != "[a b]" {
		t.Fatalf("removing index 2 left %v", v)
	}

	// A stream's groups, with a group's consumers and pending entries.
	for _, cmd := range [][]string{{"XADD", "jobs", "1-1", "n", "1"}, {"XGROUP", "CREATE", "jobs", "workers", "0"},
		{"XREADGROUP", "GROUP", "workers", "w1", "COUNT", "1", "STREAMS", "jobs", ">"}} {
		if _, err := kv.Do(ctx, cmd); err != nil {
			t.Fatal(cmd, err)
		}
	}
	r.open("jobs")
	testutil.WaitFor(t, tt, "the stream", func() bool { return !r.loadingKey.Peek() && r.info.Peek().Type == "stream" })
	r.stream.panel.Set(streamGroups)
	r.loadGroups()
	testutil.WaitFor(t, tt, "the groups", func() bool { return !r.stream.loading.Peek() && len(r.stream.groups.Peek()) == 1 })
	r.stream.group.Set(0)
	r.loadGroups()
	testutil.WaitFor(t, tt, "the group's consumers", func() bool { return !r.stream.loading.Peek() && len(r.stream.pending.Peek()) == 1 })
	if consumers, pending := r.stream.consumers.Peek(), r.stream.pending.Peek(); consumers[0].Name != "w1" || pending[0].ID != "1-1" {
		t.Fatalf("consumers %+v, pending %+v", consumers, pending)
	}
	testutil.Snapshot(t, tt, "redis-stream-groups")
	r.groupWrite("XACK", "jobs", "workers", "1-1")
	testutil.WaitFor(t, tt, "the acknowledgement", func() bool {
		return !r.stream.loading.Peek() && len(r.stream.pending.Peek()) == 0 && r.stream.group.Peek() == 0
	})

	// A value compressed shows decoded; an item, as chosen.
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write([]byte(`{"user":42}`))
	w.Close()
	kv.Do(ctx, []string{"SET", "packed", gz.String()})
	kv.Do(ctx, []string{"HSET", "packed:h", "f", "\x81\xa1a\x01"})
	r.open("packed")
	testutil.WaitFor(t, tt, "the decoded value", func() bool { return !r.loadingKey.Peek() && r.strView.display.Peek() != "" })
	if r.strView.as.Peek() != viewAuto || r.strView.display.Peek() != `{"user":42}` {
		t.Fatalf("gzip shown as %q: %q", r.strView.as.Peek(), r.strView.display.Peek())
	}
	r.open("packed:h")
	testutil.WaitFor(t, tt, "the hash", func() bool { return !r.loadingKey.Peek() && len(r.fields.Peek()) == 1 })
	r.fieldRow.Set(0)
	tt.Frame()
	r.itemView.as.Set("As MessagePack")
	testutil.WaitFor(t, tt, "the item decoded", func() bool { return r.itemView.asFor.Peek() == r.itemView.as.Peek() && !r.itemView.running.Peek() })
	if got := strings.Join(strings.Fields(r.itemView.display.Peek()), ""); got != `{"a":1}` {
		t.Fatalf("an item as MessagePack: %q", r.itemView.display.Peek())
	}

	// A file running holds the tab: closing it asks, then stops the file.
	stop, cancel := context.WithCancel(ctx)
	r.file.Set(&fileRun{path: cmds, total: 9, done: ui.NewSignal(2), cancel: cancel})
	if why := r.CloseReason(); !strings.Contains(why, "2 of its 9") {
		t.Fatalf("closing during a file run: %q", why)
	}
	r.Close()
	if stop.Err() == nil {
		t.Fatal("closing the tab left the file running")
	}
	r.file.Set(nil)
}

// The modules' types: a JSON document edited, an array's values set and
// removed, a vector set's elements added, with their vectors, attributes
// and the elements most like them.
func TestRedisModules(t *testing.T) {
	testutil.Integration(t)
	rs := redisserver.Get(t)
	a := hosttest.NewFakeHost(t)
	cfg := db.Config{ID: "r8", Name: "Redis 8", Engine: db.Engine(rs.Engine), Host: redisserver.Host, Port: rs.ModulesPort, Env: db.Development}
	cn := a.AddConn(cfg)
	ctx := context.Background()
	kv, err := db.OpenRedis(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer kv.Close()
	keys := 2
	setup := [][]string{
		{"FLUSHDB"},
		{"JSON.SET", "doc", "$", `{"a":1}`},
		{"BF.ADD", "bloom", "x"},
	}
	if !rs.Valkey() {
		keys += 2
		setup = append(setup,
			[]string{"ARSET", "arr", "0", "x"}, []string{"ARSET", "arr", "5", "y"},
			[]string{"VADD", "vec", "VALUES", "2", "1", "0", "east", "SETATTR", `{"n":1}`},
			[]string{"VADD", "vec", "VALUES", "2", "0", "1", "north"})
	}
	for _, cmd := range setup {
		if _, err := kv.Do(ctx, cmd); err != nil {
			t.Fatal(cmd, err)
		}
	}
	tt := testutil.NewTester(t, a.View, 1360, 860)
	a.Connect(cn, func() { a.AddTab(New(a, cn)) })
	testutil.WaitFor(t, tt, "redis tab", func() bool { return len(a.Tabs) == 1 })
	r := a.Tabs[0].(*Tab)
	testutil.WaitFor(t, tt, "keys", func() bool { return len(r.keys) == keys })
	loaded := func(t *testing.T, what string) {
		t.Helper()
		testutil.WaitFor(t, tt, what, func() bool { return !r.loadingKey.Peek() && r.info.Peek().Type != "" })
	}

	r.open("doc")
	loaded(t, "the document")
	if r.editValue.Peek() != "{\n  \"a\": 1\n}" {
		t.Fatalf("document shown as %q", r.editValue.Peek())
	}
	r.editValue.Set(`{"a": [1, 2]}`)
	r.editDirty.Set(true)
	// Save fades in, and is clicked once it has settled.
	testutil.Settled(t, tt, "Save")
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the save", func() bool { return !r.editDirty.Peek() })
	if doc, _ := kv.JSONDocument(ctx, "doc"); doc != `{"a":[1,2]}` {
		t.Fatalf("saved as %s", doc)
	}

	t.Run("array", func(t *testing.T) {
		rs.SkipOnValkey(t, "arrays")
		r.open("arr")
		loaded(t, "the array")
		if fields := r.fields.Peek(); len(fields) != 2 || fields[1].Name != "5" || fields[1].Value != "y" {
			t.Fatalf("array %+v", fields)
		}
		r.write([]string{"ARSET", "arr", "9", "z"}, r.loadKey)
		testutil.WaitFor(t, tt, "the set", func() bool { return !r.loadingKey.Peek() && len(r.fields.Peek()) == 3 })
		r.fieldRow.Set(0)
		tt.Frame()
		if err := tt.Click("Remove Chosen"); err != nil {
			t.Fatal(err)
		}
		if a.Confirm == nil {
			t.Fatal("Remove Chosen does not ask")
		}
		confirmDialog(a)
		testutil.WaitFor(t, tt, "the removal", func() bool { return !r.loadingKey.Peek() && len(r.fields.Peek()) == 2 })
	})

	t.Run("vector set", func(t *testing.T) {
		rs.SkipOnValkey(t, "vector sets")
		r.open("vec")
		loaded(t, "the vector set")
		r.newName.Set("west")
		r.newValue.Set("-1, 0")
		r.newScore.Set(`{"n":3}`)
		r.addVector()
		testutil.WaitFor(t, tt, "the element", func() bool { return !r.loadingKey.Peek() && len(r.fields.Peek()) == 3 })
		r.fieldRow.Set(slices.IndexFunc(r.fields.Peek(), func(f db.Field) bool { return f.Name == "east" }))
		testutil.WaitFor(t, tt, "the vector", func() bool { return r.vector.element.Peek() == "east" && !r.vector.loading.Peek() })
		if vec, sim, attrs := r.vector.vector.Peek(), r.vector.similar.Peek(), r.vector.attrs.Peek(); len(vec) != 2 || len(sim) == 0 || sim[0].Name != "north" || attrs != `{"n":1}` {
			t.Fatalf("east: %v, similar %+v, attributes %s", vec, sim, attrs)
		}
		r.vector.attrs.Set(`{"n":2}`)
		tt.Frame()
		if err := tt.Click("Save Attributes"); err != nil {
			t.Fatal(err)
		}
		testutil.WaitFor(t, tt, "the attributes", func() bool {
			v, _ := kv.Do(ctx, []string{"VGETATTR", "vec", "east"})
			return v == `{"n":2}`
		})
		testutil.Snapshot(t, tt, "redis-vector-set")
	})

	// A time series charts by buckets; a sample adds to it.
	t.Run("time series", func(t *testing.T) {
		rs.SkipOnValkey(t, "time series")
		kv.Do(ctx, []string{"TS.CREATE", "temp", "LABELS", "room", "kitchen"})
		for i := range 50 {
			kv.Do(ctx, []string{"TS.ADD", "temp", strconv.Itoa(1000 + i*1000), strconv.Itoa(i)})
		}
		r.open("temp")
		loaded(t, "the series")
		r.series.span.Set(len(seriesSpans) - 1)
		testutil.WaitFor(t, tt, "the chart", func() bool { return !r.series.loading.Peek() && r.series.source.Peek() != nil })
		if src := r.series.source.Peek(); r.series.err.Peek() != "" || len(src.Rows) == 0 || r.series.last.Peek().UnixMilli() != 50_000 {
			t.Fatalf("series %q, %d points, last %v", r.series.err.Peek(), len(src.Rows), r.series.last.Peek())
		}
		r.series.newAt.Set("60000")
		r.series.newValue.Set("99")
		r.addSample()
		testutil.WaitFor(t, tt, "the sample", func() bool { return !r.series.loading.Peek() && r.series.last.Peek().UnixMilli() == 60_000 })
		testutil.Snapshot(t, tt, "redis-time-series")
	})

	// The Search panel lists the indexes, describes one, and searches it.
	kv.Do(ctx, []string{"HSET", "doc:1", "title", "hello world"})
	kv.Do(ctx, []string{"FT.CREATE", "docs", "ON", "HASH", "PREFIX", "1", "doc:", "SCHEMA", "title", "TEXT"})
	defer kv.Do(ctx, []string{"FT.DROPINDEX", "docs"})
	r.panel.Set(panelSearch)
	testutil.WaitFor(t, tt, "the indexes", func() bool { return r.search.asked && !r.search.loading.Peek() && len(r.search.indexes.Peek()) > 0 })
	r.search.index.Set(slices.Index(r.search.indexes.Peek(), "docs"))
	r.loadIndexes()
	testutil.WaitFor(t, tt, "the index", func() bool { return !r.search.loading.Peek() && r.search.info.Peek() != nil })
	r.search.query.Set("hello")
	testutil.WaitFor(t, tt, "the document indexed", func() bool {
		if !r.search.loading.Peek() {
			r.runSearch()
		}
		return r.search.total.Peek() == 1
	})
	r.open(r.search.hits.Peek()[0].Key)
	loaded(t, "the document")
	if r.selected.Peek() != "doc:1" || r.info.Peek().Type != "hash" {
		t.Fatalf("a hit opened %q, a %s", r.selected.Peek(), r.info.Peek().Type)
	}

	r.open("bloom")
	loaded(t, "the Bloom filter")
	if !tt.HasText("The browser has no viewer for a Bloom filter: read and change it with its commands in the console.") {
		t.Fatal("a type without a viewer says nothing")
	}
}

// TestConsoleLogCap keeps the newest lines when the log passes its limit.
func TestConsoleLogCap(t *testing.T) {
	ui.TakeTurn(t)
	r := &Tab{}
	for i := range consoleLogLimit {
		r.logConsole(consoleLine{text: strconv.Itoa(i)})
	}
	r.logConsole(consoleLine{text: "a"}, consoleLine{text: "b"})
	log := r.consoleLog.Peek()
	if len(log) != consoleLogLimit {
		t.Fatalf("%d lines", len(log))
	}
	if first, last := log[0].text, log[len(log)-1].text; first != "2" || last != "b" {
		t.Fatalf("first %q, last %q", first, last)
	}
}

// Start turns to Stop in the same button: it eases to the new label's
// width, its right edge where it was, rather than one control popping in
// for another.
func TestMonitorMorphs(t *testing.T) {
	testutil.Integration(t)
	rs := redisserver.Get(t)
	a := hosttest.NewFakeHost(t)
	cn := a.AddConn(db.Config{ID: "r", Name: "Cache", Engine: db.Engine(rs.Engine), Host: redisserver.Host, Port: rs.Port, Database: "2", Env: db.Staging})
	tt := testutil.NewTester(t, a.View, 1360, 860)
	a.Connect(cn, func() { a.AddTab(New(a, cn)) })
	testutil.WaitFor(t, tt, "redis tab", func() bool { return len(a.Tabs) == 1 })
	r := a.Tabs[0].(*Tab)
	r.panel.Set(panelMonitor)
	tt.Frame()
	start, ok := tt.Find("Start")
	if !ok {
		t.Fatalf("no Start: %q", tt.Texts())
	}
	if err := tt.Click("Start"); err != nil {
		t.Fatal(err)
	}
	if r.monitor.cancel == nil {
		t.Fatal("Start did not start the monitor")
	}
	tt.Frame()
	first, ok := tt.Find("Stop")
	if !ok {
		t.Fatalf("no Stop: %q", tt.Texts())
	}
	stop := testutil.Settled(t, tt, "Stop")
	if first.W <= stop.W {
		t.Fatalf("Stop took its width at once, %v then %v: no morph from Start at %v", first, stop, start)
	}
	if end, was := stop.X+stop.W, start.X+start.W; end < was-0.5 || end > was+0.5 {
		t.Fatalf("Stop ends at %v, Start ended at %v", end, was)
	}
	r.monitor.cancel()
	testutil.WaitFor(t, tt, "the monitor to stop", func() bool { return r.monitor.cancel == nil })
	testutil.WaitFor(t, tt, "Start back", func() bool { return tt.HasText("Start") && !tt.HasText("Stop") })
}

// Up and Down walk the history and Tab completes, each leaving the caret at
// the end of the line and the focus in the input.
func TestConsoleHistoryUpDownAndTabCompletion(t *testing.T) {
	ui.TakeTurn(t)
	r := &Tab{
		redisConsole: redisConsole{
			history: []string{"GET a", "GET b"},
			histIdx: 2,
			docs:    ui.NewSignalFunc(map[string]db.CommandDoc{"HGET": {Name: "HGET"}, "HSET": {Name: "HSET"}}, nil),
		},
	}
	tt := testutil.NewTester(t, r.consoleView, 1000, 600)
	if err := tt.Click("Command"); err != nil {
		t.Fatal(err)
	}
	step := func(key ui.Key, want string) {
		t.Helper()
		tt.Key(0, key)
		tt.Frame()
		if r.consoleIn.Peek() != want {
			t.Fatalf("after key %v: %q, want %q", key, r.consoleIn.Peek(), want)
		}
	}
	step(ui.KeyUp, "GET b")
	step(ui.KeyUp, "GET a")
	step(ui.KeyUp, "GET a")
	step(ui.KeyDown, "GET b")
	tt.Type("x")
	tt.Frame()
	if r.consoleIn.Peek() != "GET bx" {
		t.Fatalf("typed after a recall: %q, want the caret at the end", r.consoleIn.Peek())
	}
	step(ui.KeyDown, "")
	tt.Type("hge")
	step(ui.KeyTab, "HGET ")
	if !tt.Focused("Command") {
		t.Fatal("Tab moved the focus out of the input")
	}
	tt.Type("k")
	tt.Frame()
	if r.consoleIn.Peek() != "HGET k" {
		t.Fatalf("typed after a completion: %q, want the caret at the end", r.consoleIn.Peek())
	}
}

// A console command and a file of commands each end in a notice of the
// tab, saying where and how it went, without the command or its reply.
func TestRedisCommandNotifies(t *testing.T) {
	f := newFakeRedis(t, func(args []string) any {
		switch strings.ToUpper(args[0]) {
		case "GET":
			return "secret-reply"
		case "INCR":
			return errors.New("ERR value is not an integer")
		}
		return unhandled{}
	})
	a, tt, _, r := openFake(t, f, db.Development)
	r.runConsole("GET sensitive-key")
	testutil.WaitFor(t, tt, "the reply", func() bool { return len(a.Notified) == 1 })
	r.runConsole("INCR sensitive-key")
	testutil.WaitFor(t, tt, "the error", func() bool { return len(a.Notified) == 2 })
	path := filepath.Join(t.TempDir(), "cmds.redis")
	if err := os.WriteFile(path, []byte("GET a\nGET b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.runCommandFile(path)
	if a.Confirm != nil {
		a.Confirm.OnConfirm()
		a.Confirm = nil
	}
	testutil.WaitFor(t, tt, "the file", func() bool { return len(a.Notified) == 3 })
	for i, want := range []struct{ title, body string }{
		{"Command finished", "Cache · keys on Cache · "},
		{"Command failed", "Cache · keys on Cache · "},
		{"Command file finished", "2 of 2 commands"},
	} {
		n := a.Notified[i]
		if n.Title != want.title || !strings.Contains(n.Body, want.body) || n.Tab != r || n.Started.IsZero() {
			t.Errorf("notice %d: %+v", i, n)
		}
		// An error reply may quote the command's arguments: it stays out too.
		if strings.Contains(n.Body, "sensitive") || strings.Contains(n.Body, "secret-reply") || strings.Contains(n.Body, "not an integer") {
			t.Errorf("notice %d leaks the command or reply: %q", i, n.Body)
		}
	}
}

// Bulk deletes, exports and imports end in a notice with the count.
func TestRedisBulkNotifies(t *testing.T) {
	f := newFakeRedis(t, func(args []string) any {
		switch strings.ToUpper(args[0]) {
		case "SCAN":
			return []any{"0", []string{"a", "b"}}
		case "UNLINK", "DEL":
			return int64(len(args) - 1)
		}
		return unhandled{}
	})
	a, tt, _, r := openFake(t, f, db.Development)
	r.openBulk(bulkDelete)
	b := r.bulk.Peek()
	b.counted.Set("x*")
	b.count.Set(2)
	r.deleteKeys(b)
	a.Confirm.OnConfirm()
	a.Confirm = nil
	testutil.WaitFor(t, tt, "the deletion", func() bool { return len(a.Notified) == 1 })
	b.pattern.Set("x*")
	b.path.Set(filepath.Join(t.TempDir(), "missing", "keys.jsonl"))
	r.exportKeys(b)
	testutil.WaitFor(t, tt, "the export", func() bool { return len(a.Notified) == 2 })
	for i, want := range []struct{ title, body string }{
		{"Keys deleted", "2 keys"},
		{"Export failed", "keys.jsonl"},
	} {
		if n := a.Notified[i]; n.Title != want.title || !strings.Contains(n.Body, want.body) || n.Tab != r || n.Started.IsZero() {
			t.Errorf("notice %d: %+v", i, n)
		}
	}
}

// Console commands with secrets are redacted in the console log, in its
// history, and in server errors that echo them — including malformed lines
// and command-file failures — while ordinary commands stay unchanged.
func TestConsoleRedactsSecretsInLogHistoryAndErrors(t *testing.T) {
	f := newFakeRedis(t, func(args []string) any {
		switch strings.ToUpper(args[0]) {
		case "GET":
			return "ok-value"
		case "CONFIG":
			return errors.New("ERR Invalid argument 'cfgerrpw99' for CONFIG SET 'requirepass'")
		case "ACL":
			return errors.New("ERR Error in ACL SETUSER modifier '>aclerrpw99': Syntax error")
		case "MIGRATE":
			return errors.New("ERR IOERR target rejected 'migerrpw99'")
		}
		return unhandled{}
	})
	a, tt, _, r := openFake(t, f, db.Development)

	runAndWait := func(line string, waitNotify bool) {
		t.Helper()
		before := len(a.Notified)
		r.runConsole(line)
		if a.Confirm != nil {
			a.Confirm.OnConfirm()
			a.Confirm = nil
		}
		if waitNotify {
			testutil.WaitFor(t, tt, line, func() bool { return len(a.Notified) > before })
		}
	}

	runAndWait("GET user:1", true)
	runAndWait("AUTH default authsecret99", false)
	runAndWait("ACL SETUSER alice on >aclerrpw99 ~* +@all", true)
	runAndWait("CONFIG SET requirepass cfgerrpw99", true)
	runAndWait("MIGRATE target 6379 key 0 5000 AUTH migerrpw99", true)
	runAndWait(`AUTH default "auth unclosed99`, false)
	runAndWait(`ACL SETUSER bob on ">acl unclosed99`, false)
	runAndWait(`CONFIG SET requirepass "cfg unclosed99`, false)
	runAndWait(`CONFIG SET x requirepass "shiftedsecret99`, false)
	runAndWait(`MIGRATE target 6379 key 0 5000 AUTH "mig unclosed99`, false)

	// Command files redact echoed secrets from server error lines too.
	path := filepath.Join(t.TempDir(), "secrets.redis")
	if err := os.WriteFile(path, []byte("CONFIG SET requirepass cfgerrpw99\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := len(a.Notified)
	r.runCommandFile(path)
	if a.Confirm != nil {
		a.Confirm.OnConfirm()
		a.Confirm = nil
	}
	testutil.WaitFor(t, tt, "command file error", func() bool { return r.file.Peek() == nil && len(a.Notified) > before })

	if !slices.Contains(r.history, "GET user:1") {
		t.Fatalf("non-secret command missing from history: %q", r.history)
	}
	log := r.consoleLog.Peek()
	if !slices.ContainsFunc(log, func(l consoleLine) bool { return l.input && l.text == "> GET user:1" }) {
		t.Fatalf("non-secret command missing from console log: %+v", log)
	}

	secrets := []string{
		"authsecret99",
		"aclerrpw99",
		"cfgerrpw99",
		"migerrpw99",
		"unclosed99",
		"shiftedsecret99",
	}
	events := a.RecordedEvents()
	for _, s := range secrets {
		for _, h := range r.history {
			if strings.Contains(h, s) {
				t.Errorf("history leaked secret %q in %q", s, h)
			}
		}
		for _, l := range log {
			if strings.Contains(l.text, s) {
				t.Errorf("consoleLog leaked secret %q in %q", s, l.text)
			}
		}
		for _, ev := range events {
			if strings.Contains(ev.Statement, s) || strings.Contains(ev.Error, s) || (ev.Err != nil && strings.Contains(ev.Err.Error(), s)) {
				t.Errorf("audit event leaked secret %q in %+v", s, ev)
			}
		}
	}
}
