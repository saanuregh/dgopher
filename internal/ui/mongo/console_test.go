package mongo

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/mongosh"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/dataview/dataviewtest"
	"dgopher/internal/ui/widgets"

	"go.mongodb.org/mongo-driver/v2/bson"
	mongodrv "go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// A statement runs on the console's database, which use changes: the
// question of dropDatabase names it. No server is needed: the statement
// is only asked about.
func TestConsoleDropDatabaseNamesTheDatabase(t *testing.T) {
	h := testHost{dataviewtest.NewFakeHost(t)}
	cfg := offlineConfig(t)
	con := NewConsole(h, h.AddConn(cfg), "shop")
	con.Database = "other" // as use other leaves it
	con.running = true
	con.runGen++
	con.step(con.runGen, statementsOf("db.dropDatabase()", 0), 0)
	want := "dropDatabase removes the database other and all of its collections"
	if h.Confirm == nil || !slices.Contains(h.Confirm.Reasons, want) {
		t.Fatalf("asked %+v, want the reason %q", h.Confirm, want)
	}
}

// The ▶ before each statement follows the text, which is split again only
// when it changes, not on every frame.
func TestConsoleRunLinesFollowTheText(t *testing.T) {
	h := testHost{dataviewtest.NewFakeHost(t)}
	con := NewConsole(h, h.AddConn(offlineConfig(t)), "shop")
	h.AddTab(con)
	tt := testutil.NewTester(t, h.View, 1200, 760)
	con.Editor.SetText("db.a.find()\n\ndb.b.find()")
	tt.Frame()
	if !slices.Equal(con.Editor.RunLines, []int{0, 2}) {
		t.Fatalf("run lines %v", con.Editor.RunLines)
	}
	first := &con.stmts[0]
	tt.Frame()
	if &con.stmts[0] != first {
		t.Error("the text was split again without a change")
	}
	con.Editor.SetText("db.a.find()\ndb.b.find()\ndb.c.find()")
	tt.Frame()
	if !slices.Equal(con.Editor.RunLines, []int{0, 1, 2}) {
		t.Errorf("run lines after a change %v", con.Editor.RunLines)
	}
}

// A MongoDB tab opens on the database asked for, else the connection's,
// else test, as mongosh does; the console the same.
func TestDatabaseFor(t *testing.T) {
	h := testHost{dataviewtest.NewFakeHost(t)}
	cn := h.AddConn(offlineConfig(t))
	if got := DatabaseFor(cn, ""); got != "test" {
		t.Errorf("no database: %s", got)
	}
	if got := NewConsole(h, cn, "").Database; got != "test" {
		t.Errorf("the console: %s", got)
	}
	cn.Config.Database = "shop"
	if got, other := DatabaseFor(cn, ""), DatabaseFor(cn, "other"); got != "shop" || other != "other" {
		t.Errorf("the connection's: %s, asked: %s", got, other)
	}
}

type fakeMongoDialer struct {
	dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

func (f fakeMongoDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return f.dial(ctx, network, addr)
}

func fakeDoc(t *testing.T, timeoutMS int, dial func(ctx context.Context, network, addr string) (net.Conn, error)) *db.Doc {
	t.Helper()
	opts := options.Client().
		ApplyURI("mongodb://127.0.0.1:27017/?directConnection=true").
		SetServerSelectionTimeout(time.Duration(timeoutMS) * time.Millisecond).
		SetDialer(fakeMongoDialer{dial: dial})
	client, err := mongodrv.Connect(opts)
	if err != nil {
		t.Fatal(err)
	}
	return &db.Doc{Client: client}
}

// fakeMongoErrorDoc connects a *db.Doc to an in-process wire stub that accepts
// hello/isMaster and rejects every database command with errmsg.
func fakeMongoErrorDoc(t *testing.T, errmsg string) *db.Doc {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	helloDoc, err := bson.Marshal(bson.D{
		{Key: "ok", Value: int32(1)},
		{Key: "isWritablePrimary", Value: true},
		{Key: "maxWireVersion", Value: int32(21)},
		{Key: "minWireVersion", Value: int32(0)},
		{Key: "maxBsonObjectSize", Value: int32(16777216)},
		{Key: "maxMessageSizeBytes", Value: int32(48000000)},
		{Key: "maxWriteBatchSize", Value: int32(100000)},
	})
	if err != nil {
		t.Fatal(err)
	}
	errDoc, err := bson.Marshal(bson.D{
		{Key: "ok", Value: int32(0)},
		{Key: "code", Value: int32(11000)},
		{Key: "codeName", Value: "DuplicateKey"},
		{Key: "errmsg", Value: errmsg},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeMsg := func(conn net.Conn, reqID int32, opCode int32, doc []byte) error {
		if opCode == 2004 { // OP_QUERY -> OP_REPLY
			buf := make([]byte, 16+20+len(doc))
			binary.LittleEndian.PutUint32(buf[0:4], uint32(len(buf)))
			binary.LittleEndian.PutUint32(buf[4:8], uint32(reqID+1))
			binary.LittleEndian.PutUint32(buf[8:12], uint32(reqID))
			binary.LittleEndian.PutUint32(buf[12:16], 1) // OP_REPLY
			binary.LittleEndian.PutUint32(buf[32:36], 1) // numberReturned
			copy(buf[36:], doc)
			_, err := conn.Write(buf)
			return err
		}
		// OP_MSG -> OP_MSG
		buf := make([]byte, 16+5+len(doc))
		binary.LittleEndian.PutUint32(buf[0:4], uint32(len(buf)))
		binary.LittleEndian.PutUint32(buf[4:8], uint32(reqID+1))
		binary.LittleEndian.PutUint32(buf[8:12], uint32(reqID))
		binary.LittleEndian.PutUint32(buf[12:16], 2013) // OP_MSG
		copy(buf[21:], doc)
		_, err := conn.Write(buf)
		return err
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				var hdr [16]byte
				for {
					if _, err := io.ReadFull(c, hdr[:]); err != nil {
						return
					}
					msgLen := int(binary.LittleEndian.Uint32(hdr[0:4]))
					reqID := int32(binary.LittleEndian.Uint32(hdr[4:8]))
					opCode := int32(binary.LittleEndian.Uint32(hdr[12:16]))
					if msgLen < 16 || msgLen > 1<<20 {
						return
					}
					body := make([]byte, msgLen-16)
					if _, err := io.ReadFull(c, body); err != nil {
						return
					}
					reply := helloDoc
					if opCode == 2013 && len(body) > 5 {
						if els, err := bson.Raw(body[5:]).Elements(); err == nil && len(els) > 0 {
							cmd := strings.ToLower(els[0].Key())
							if cmd != "hello" && cmd != "ismaster" && cmd != "ping" {
								reply = errDoc
							}
						}
					}
					if err := writeMsg(c, reqID, opCode, reply); err != nil {
						return
					}
				}
			}(conn)
		}
	}()
	opts := options.Client().
		ApplyURI("mongodb://" + ln.Addr().String() + "/?directConnection=true").
		SetServerSelectionTimeout(2 * time.Second)
	client, err := mongodrv.Connect(opts)
	if err != nil {
		t.Fatal(err)
	}
	return &db.Doc{Client: client}
}

func TestMongoUIRedactsTooltipAndErrors(t *testing.T) {
	const secret = "SuperSecretMongoPass99"

	h := testHost{dataviewtest.NewFakeHost(t)}
	cn := h.AddConn(offlineConfig(t))
	cn.Store = fakeMongoErrorDoc(t, `duplicate key error: { password: "`+secret+`" }`)

	con := NewConsole(h, cn, "shop")
	h.AddTab(con)
	tt := testutil.NewTester(t, h.View, 1200, 760)

	// 1. Pill tooltip must redact passwords in res.op.Text.
	op, err := mongosh.Parse(`db.users.find({ password: "` + secret + `" })`)
	if err != nil {
		t.Fatal(err)
	}
	res := &consoleResult{op: op, database: "shop", docs: []bson.Raw{}, done: true, view: newDocView()}
	res.syncView()
	con.results = []*consoleResult{res}
	con.shown = 0
	con.bumpResults()
	con.bump()
	tt.Frame()
	if info, ok := tt.AccessNamed(res.title()); !ok {
		t.Fatalf("result pill %q not found", res.title())
	} else if strings.Contains(info.Description, secret) || !strings.Contains(info.Description, "•••") {
		t.Errorf("pill tooltip leaked secret: %q", info.Description)
	}

	// 2. Parse error in console must redact echoed secret.
	con.running = true
	con.runGen++
	con.step(con.runGen, statementsOf(`db.auth("alice", `+secret+`)`, 0), 0)
	if len(con.output) == 0 {
		t.Fatal("expected parse error output")
	}
	if got := con.output[len(con.output)-1].text; strings.Contains(got, secret) {
		t.Errorf("parse error leaked secret: %q", got)
	}

	// 3. countThenAsk error note must redact echoed secret from filter.
	cn.Config.Env = db.Production
	h.Confirm = nil
	con.running = true
	con.runGen++
	con.step(con.runGen, statementsOf(`db.users.deleteMany({ password: "`+secret+`" })`, 0), 0)
	testutil.WaitFor(t, tt, "countThenAsk confirm", func() bool { return h.Confirm != nil })
	if len(h.Confirm.Notes) == 0 {
		t.Fatal("expected count note on confirm")
	}
	if got := h.Confirm.Notes[len(h.Confirm.Notes)-1]; strings.Contains(got, secret) || !strings.Contains(got, "•••") {
		t.Errorf("countThenAsk note leaked secret: %q", got)
	}
	h.Confirm.Answered = true
	h.Confirm.Open.Set(false)
	h.Confirm = nil
	con.running = false
	cn.Config.Env = db.Development

	// 4. exec error in console must redact echoed secret.
	outBefore := len(con.output)
	con.running = true
	con.runGen++
	con.exec(con.runGen, op, func() {})
	testutil.WaitFor(t, tt, "exec error", func() bool { return !con.running && len(con.output) > outBefore })
	if got := con.output[len(con.output)-1].text; strings.Contains(got, secret) {
		t.Errorf("exec error leaked secret: %q", got)
	}

	// 5. CollectionTab runFind error must redact echoed secret.
	ct := NewCollectionFiltered(h, cn, "shop", "users", `{ password: "`+secret+`" }`)
	h.AddTab(ct)
	testutil.WaitFor(t, tt, "runFind error", func() bool { return !ct.loading && ct.loadErr != "" })
	if strings.Contains(ct.loadErr, secret) || !strings.Contains(ct.loadErr, "•••") {
		t.Errorf("runFind loadErr leaked secret: %q", ct.loadErr)
	}

	// 6. CollectionTab fetch (LoadMore) error must redact echoed secret.
	ct.loadErr = ""
	ct.cursor, ct.done = &db.DocCursor{}, false
	t.Cleanup(func() { ct.cursor = nil })
	ct.fetchPage = func(context.Context, *db.DocCursor, int) ([]bson.Raw, bool, error) {
		return nil, false, errors.New(`cursor failed near "` + secret + `"`)
	}
	ct.LoadMore()
	testutil.WaitFor(t, tt, "fetch error", func() bool { return !ct.loading && ct.loadErr != "" })
	if strings.Contains(ct.loadErr, secret) || !strings.Contains(ct.loadErr, "•••") {
		t.Errorf("fetch loadErr leaked secret: %q", ct.loadErr)
	}

	// 7. CollectionTab Save/apply error report must redact echoed secret.
	ct.edits.inserted = []bson.Raw{rawDoc(t, bson.D{{Key: "_id", Value: int32(1)}, {Key: "password", Value: secret}})}
	plan, err := ct.edits.plan(ct.read, ct.Collection)
	if err != nil {
		t.Fatal(err)
	}
	reportsBefore := len(h.Reports)
	ct.apply(plan)
	testutil.WaitFor(t, tt, "apply error report", func() bool { return !ct.saving && len(h.Reports) > reportsBefore })
	if got := h.Reports[len(h.Reports)-1].Detail; strings.Contains(got, secret) || !strings.Contains(got, "•••") {
		t.Errorf("save error report Detail leaked secret: %q", got)
	}
}

func TestCountThenAskNilDocAndCancel(t *testing.T) {
	// 1. Nil Doc() fails cleanly without panic or wedging con.running.
	h := testHost{dataviewtest.NewFakeHost(t)}
	cfg := offlineConfig(t)
	cfg.Env = db.Production // writes with a filter go through countThenAsk
	cn := h.AddConn(cfg)
	con := NewConsole(h, cn, "shop")
	h.AddTab(con)
	tt := testutil.NewTester(t, h.View, 1200, 760)

	con.running = true
	con.runGen++
	con.step(con.runGen, statementsOf(`db.orders.deleteMany({ status: "old" })`, 0), 0)
	tt.Frame()
	if con.running {
		t.Fatal("con.running stayed true after countThenAsk with nil Doc()")
	}
	if h.Confirm != nil {
		t.Fatalf("unexpected confirm dialog with nil Doc(): %+v", h.Confirm)
	}
	if len(con.output) == 0 || !strings.Contains(con.output[len(con.output)-1].text, "is not connected") {
		t.Fatalf("expected not-connected output, got %+v", con.output)
	}
	if len(h.Reports) != 0 {
		t.Fatalf("unexpected panic/error report with nil Doc(): %+v", h.Reports)
	}

	// 2. Stop() cancels an in-flight countThenAsk promptly and does not open confirm.
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	cn.Store = fakeDoc(t, 10000, func(ctx context.Context, _, _ string) (net.Conn, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-done:
			return nil, errors.New("closed")
		}
	})
	recorded := make(chan audit.Event, 4)
	h.AfterRecord = func(e audit.Event) { recorded <- e }
	con.running = true
	con.runGen++
	con.step(con.runGen, statementsOf(`db.orders.deleteMany({ status: "old" })`, 0), 0)
	if con.cancel == nil {
		t.Fatal("expected con.cancel to be set while countThenAsk is running")
	}
	start := time.Now()
	con.Stop()
	if con.running || con.cancel != nil {
		t.Fatalf("Stop did not reset running=%v cancel=%v", con.running, con.cancel)
	}
	var ev audit.Event
	select {
	case ev = <-recorded:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop did not cancel count promptly")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("Stop did not cancel count promptly: took %v", elapsed)
	}
	tt.Frame()
	if h.Confirm != nil {
		t.Fatalf("cancelled countThenAsk still opened confirm: %+v", h.Confirm)
	}
	if ev.Purpose != purposeCount || !errors.Is(ev.Err, context.Canceled) {
		t.Errorf("count audit event: purpose=%q err=%v, want %q / context.Canceled", ev.Purpose, ev.Err, purposeCount)
	}

	// 3. Stale generation passed to exec does nothing.
	op, err := mongosh.Parse(`db.orders.find()`)
	if err != nil {
		t.Fatal(err)
	}
	jobsBefore := len(h.JobTitles)
	con.exec(con.runGen-1, op, func() {})
	if len(h.JobTitles) != jobsBefore {
		t.Errorf("stale exec started a job: %v", h.JobTitles[jobsBefore:])
	}
}

func TestMongoConsoleLoadMoreRaceAndStop(t *testing.T) {
	h := testHost{dataviewtest.NewFakeHost(t)}
	cn := h.AddConn(offlineConfig(t))
	con := NewConsole(h, cn, "shop")
	h.AddTab(con)
	tt := testutil.NewTester(t, h.View, 1200, 760)

	op, err := mongosh.Parse(`db.orders.find()`)
	if err != nil {
		t.Fatal(err)
	}
	makeRes := func() *consoleResult {
		r := &consoleResult{
			op:       op,
			database: "shop",
			docs:     []bson.Raw{rawDoc(t, bson.D{{Key: "_id", Value: int32(1)}})},
			done:     false,
			view:     newDocView(),
		}
		r.syncView()
		return r
	}

	// 1. Clicking Fetch All keeps completed pages when Stop cancels the next
	// in-flight page, retires the poisoned cursor, and hides dead Load More buttons.
	page2Started := make(chan struct{}, 1)
	canceled := make(chan struct{}, 1)
	pageCalls := 0
	con.fetchPage = func(ctx context.Context, _ *db.DocCursor, _ int) ([]bson.Raw, bool, error) {
		pageCalls++
		if pageCalls == 1 {
			return []bson.Raw{rawDoc(t, bson.D{{Key: "_id", Value: int32(2)}})}, false, nil
		}
		select {
		case page2Started <- struct{}{}:
		default:
		}
		<-ctx.Done()
		select {
		case canceled <- struct{}{}:
		default:
		}
		return nil, false, ctx.Err()
	}

	res := makeRes()
	con.results = []*consoleResult{res}
	con.shown = 0
	con.bumpResults()
	con.bump()
	tt.Frame()

	if err := tt.Click("Fetch All"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "page 1 committed and page 2 loading", func() bool {
		select {
		case <-page2Started:
			return true
		default:
			return false
		}
	})
	tt.Frame()
	if !res.loading || len(res.docs) != 2 || !tt.HasText("Stop") {
		t.Fatalf("expected loading=true, 2 docs, and Stop button, loading=%v docs=%d texts=%v", res.loading, len(res.docs), tt.Texts())
	}
	if err := tt.Click("Stop"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop did not cancel in-flight loadMore promptly")
	}
	tt.Frame()
	if res.loading || res.err != "" || len(res.docs) != 2 || !res.cursorClosed || tt.HasText("Stop") || tt.HasText("Load More") || tt.HasText("Fetch All") {
		t.Fatalf("after Stop: loading=%v err=%q docs=%d closed=%v texts=%v", res.loading, res.err, len(res.docs), res.cursorClosed, tt.Texts())
	}

	// 2. Multi-page Fetch All reads every page cleanly under -race.
	resMulti := makeRes()
	con.results = []*consoleResult{resMulti}
	con.shown = 0
	con.bumpResults()
	con.bump()
	tt.Frame()
	pages := 0
	con.fetchPage = func(_ context.Context, _ *db.DocCursor, _ int) ([]bson.Raw, bool, error) {
		pages++
		doc := rawDoc(t, bson.D{{Key: "_id", Value: int32(pages + 1)}})
		return []bson.Raw{doc}, pages >= 3, nil
	}
	con.loadMore(resMulti, true)
	testutil.WaitFor(t, tt, "multi-page fetch all", func() bool { return !resMulti.loading && resMulti.done })
	if len(resMulti.docs) != 4 || resMulti.err != "" {
		t.Fatalf("after multi-page fetch all: docs=%d err=%q", len(resMulti.docs), resMulti.err)
	}

	// 2b. Exported Stop() while !running cancels loadMore and bumps reactivity.
	resStop := makeRes()
	con.results = []*consoleResult{resStop}
	con.shown = 0
	con.bumpResults()
	con.bump()
	tt.Frame()
	stopStarted := make(chan struct{}, 1)
	stopCanceled := make(chan struct{}, 1)
	con.fetchPage = func(ctx context.Context, _ *db.DocCursor, _ int) ([]bson.Raw, bool, error) {
		select {
		case stopStarted <- struct{}{}:
		default:
		}
		<-ctx.Done()
		select {
		case stopCanceled <- struct{}{}:
		default:
		}
		return nil, false, ctx.Err()
	}
	con.loadMore(resStop, false)
	<-stopStarted
	tt.Frame()
	if !tt.HasText("Stop") {
		t.Fatalf("expected Stop button before con.Stop(), texts=%v", tt.Texts())
	}
	con.Stop()
	<-stopCanceled
	tt.Frame()
	if resStop.loading || tt.HasText("Stop") || tt.HasText("Load More") {
		t.Fatalf("after con.Stop(): loading=%v texts=%v", resStop.loading, tt.Texts())
	}

	// 3. Disconnected cancels in-flight loadMore, hides dead Load More buttons, and discards stale completion.
	res2 := makeRes()
	con.results = []*consoleResult{res2}
	con.shown = 0
	con.bumpResults()
	con.bump()
	tt.Frame()

	started2 := make(chan struct{}, 1)
	canceled2 := make(chan struct{}, 1)
	release2 := make(chan struct{})
	con.fetchPage = func(ctx context.Context, _ *db.DocCursor, _ int) ([]bson.Raw, bool, error) {
		select {
		case started2 <- struct{}{}:
		default:
		}
		<-ctx.Done()
		select {
		case canceled2 <- struct{}{}:
		default:
		}
		<-release2
		// Return a document even after cancel to verify stale completion is ignored.
		return []bson.Raw{rawDoc(t, bson.D{{Key: "_id", Value: int32(99)}})}, true, nil
	}
	con.loadMore(res2, false)
	<-started2
	con.Disconnected()
	select {
	case <-canceled2:
	case <-time.After(2 * time.Second):
		t.Fatal("Disconnected did not cancel in-flight loadMore promptly")
	}
	close(release2)
	for range 10 {
		tt.Frame()
	}
	if len(res2.docs) != 1 || res2.done || res2.err != "" || tt.HasText("Load More") || tt.HasText("Fetch All") {
		t.Fatalf("after Disconnected: docs=%d done=%v err=%q texts=%v", len(res2.docs), res2.done, res2.err, tt.Texts())
	}

	// 4. Close cancels in-flight loadMore and discards stale completion.
	res3 := makeRes()
	con.results = []*consoleResult{res3}
	con.shown = 0
	con.bumpResults()
	con.bump()
	tt.Frame()

	started3 := make(chan struct{}, 1)
	canceled3 := make(chan struct{}, 1)
	release3 := make(chan struct{})
	con.fetchPage = func(ctx context.Context, _ *db.DocCursor, _ int) ([]bson.Raw, bool, error) {
		select {
		case started3 <- struct{}{}:
		default:
		}
		<-ctx.Done()
		select {
		case canceled3 <- struct{}{}:
		default:
		}
		<-release3
		return []bson.Raw{rawDoc(t, bson.D{{Key: "_id", Value: int32(100)}})}, true, nil
	}
	con.loadMore(res3, false)
	<-started3
	con.Close()
	select {
	case <-canceled3:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not cancel in-flight loadMore promptly")
	}
	close(release3)
	for range 10 {
		tt.Frame()
	}
	if len(res3.docs) != 1 || res3.done || res3.err != "" {
		t.Fatalf("stale completion applied after Close: docs=%d done=%v err=%q", len(res3.docs), res3.done, res3.err)
	}
}

// The MongoDB console's Run/Stop action uses MorphToolButton so it morphs in
// place without unmounting (preserving keyboard focus and ticking its clock),
// fixes the empty-output double space, and reacts live to TrackSettings.
func TestMongoConsoleMorphToolButton(t *testing.T) {
	h := testHost{dataviewtest.NewFakeHost(t)}
	cn := h.AddConn(offlineConfig(t))
	con := NewConsole(h, cn, "shop")
	h.AddTab(con)
	tt := testutil.NewTester(t, h.View, 1200, 760)
	tt.Frame()

	// Empty output hint has no double space before shortcut.
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "with  (") {
			t.Fatalf("empty output hint has double space: %q", txt)
		}
	}

	// Idle state shows Run; clicking focuses the persistent button.
	info, ok := tt.AccessNamed("Run")
	if !ok || info.Busy {
		t.Fatalf("idle Run button access = (%+v, %v)", info, ok)
	}
	if err := tt.Click("Run"); err != nil {
		t.Fatalf("click Run: %v", err)
	}
	tt.Frame()
	if !tt.Focused("Run") {
		t.Fatal("Run button did not receive focus")
	}

	// Start a run: button stays Run before ShowAfter, then morphs to Stop in place
	// while keeping focus and ticking elapsed time without polluting accessible Name.
	con.running = true
	con.runStart = h.Now()
	con.bump()
	tt.Frame()
	if _, ok := tt.AccessNamed("Stop"); ok {
		t.Fatal("Stop appeared before ShowAfter")
	}
	tt.Advance(widgets.ShowAfter + 50*time.Millisecond)
	tt.Frame()
	stopInfo, ok := tt.AccessNamed("Stop")
	if !ok || !stopInfo.Busy || stopInfo.Name != "Stop" {
		t.Fatalf("morphed Stop button access = (%+v, %v)", stopInfo, ok)
	}
	if !tt.Focused("Stop") {
		t.Fatal("morphing Run -> Stop lost keyboard focus")
	}
	if !tt.HasExactText("0:00") {
		t.Fatalf("morphed Stop missing elapsed clock: %q", tt.Texts())
	}

	// Ending the run morphs Stop -> Run in place while preserving focus.
	con.running = false
	con.bump()
	tt.Frame()
	if !tt.Focused("Run") {
		t.Fatal("morphing Stop -> Run lost keyboard focus")
	}

	// Live TrackSettings updates console editor font size without manual SyncSettings.
	beforeFont := con.Editor.State.Font.Size
	h.Settings().EditorFont = 18
	h.NotifySettingsChanged()
	tt.Frame()
	if got := con.Editor.State.Font.Size; got <= beforeFont {
		t.Fatalf("Editor font size after NotifySettingsChanged = %v, want > %v", got, beforeFont)
	}
}

// The MongoDB console's database picker uses ToolbarSelectStyle (compact width
// for short names, capped for long names) and shows the active database in its
// tooltip.
func TestMongoConsoleDatabaseSelectCompactWidthAndTooltip(t *testing.T) {
	h := testHost{dataviewtest.NewFakeHost(t)}
	cn := h.AddConn(offlineConfig(t))
	cn.Store = fakeDoc(t, 50, func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("offline")
	})
	con := NewConsole(h, cn, "app")
	con.collsOf = "app"
	con.databases = []string{"app", "very_long_production_analytics_database_name"}
	h.AddTab(con)
	tt := testutil.NewTester(t, h.View, 1200, 760)
	tt.Frame()
	tt.Frame()

	dbInfo, ok := tt.AccessNamed("Database")
	if !ok {
		t.Fatalf("Database picker not found; texts=%q", tt.Texts())
	}
	if dbInfo.Bounds.W >= 120 {
		t.Errorf("short Mongo database picker width = %.1f DIPs, want < 120", dbInfo.Bounds.W)
	}
	if !strings.Contains(dbInfo.Description, "app") {
		t.Errorf("Database tooltip %q does not include active database 'app'", dbInfo.Description)
	}

	longDB := "very_long_production_analytics_database_name"
	con.Database = longDB
	con.dbSig.Set(longDB)
	con.collsOf = longDB
	con.bump()
	tt.Frame()
	if got, _ := tt.AccessNamed("Database"); !strings.Contains(got.Description, longDB) {
		t.Errorf("updated Database tooltip %q does not include %q", got.Description, longDB)
	}
}
