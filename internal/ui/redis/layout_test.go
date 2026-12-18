package redis

import (
	"math"
	"strings"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
)

// The panel under the keys keeps its height in a taller window: the keys
// take the room, not an empty console.
func TestPanelKeepsItsHeightInATallWindow(t *testing.T) {
	f := newFakeRedis(t, stringKey("k", "v", -1))
	_, tt, _, _ := openFake(t, f, db.Development)
	heights := map[int]float32{}
	for _, h := range []int{700, 1100} {
		tt.Resize(1200, float32(h))
		tt.Frame()
		tt.Frame()
		panels, ok := tt.AccessNamed("Panels")
		if !ok {
			t.Fatalf("no panel bar at %d px: %q", h, tt.Texts())
		}
		heights[h] = float32(h) - panels.Bounds.Y
	}
	if heights[700] != heights[1100] {
		t.Errorf("the panel is %v high in a 700 px window and %v in a 1100 px one", heights[700], heights[1100])
	}
}

// The type filter sits beside the pattern, as both say which keys to
// list, and the count of keys with the button that reads more of them.
func TestTypeFilterIsBesideThePattern(t *testing.T) {
	f := newFakeRedis(t, stringKey("k", "v", -1))
	_, tt, _, _ := openFake(t, f, db.Development)
	tt.Frame()
	typ, okT := tt.AccessNamed("Type")
	var pattern, count struct{ y, h float32 }
	for _, n := range tt.AccessAll() {
		switch {
		case strings.HasPrefix(n.Name, "Pattern"):
			pattern.y, pattern.h = n.Bounds.Y, n.Bounds.H
		case strings.HasSuffix(n.Name, " keys"):
			count.y, count.h = n.Bounds.Y, n.Bounds.H
		}
	}
	if !okT || pattern.h == 0 {
		t.Fatalf("the type filter shows %v, the pattern box is %v high", okT, pattern.h)
	}
	if mid := typ.Bounds.Y + typ.Bounds.H/2; mid < pattern.y || mid > pattern.y+pattern.h {
		t.Errorf("the type filter at %v is not in the row of the pattern at %v", typ.Bounds, pattern)
	}
	testutil.Snapshot(t, tt, "redis-browser")
	if count.h == 0 || count.y < typ.Bounds.Y+200 {
		t.Errorf("the count of keys at %v is not under the keys", count)
	}
}

// Disconnecting mid-session (cn.Store == nil) must never nil-deref KV across
// panels, menus, hash detail views, or async reload paths.
func TestRedisDisconnectNoNilPanic(t *testing.T) {
	f := newFakeRedis(t, stringKey("k", "v", -1))
	_, tt, cn, r := openFake(t, f, db.Development)
	r.open("k")
	testutil.WaitFor(t, tt, "loaded", func() bool { return !r.loadingKey.Peek() })

	orig := cn.Store
	cn.Store = nil
	defer func() { cn.Store = orig }()

	// Render every panel without panicking.
	for _, p := range []int{panelConsole, panelMonitor, panelSlowLog, panelMemory, panelPubSub, panelSearch} {
		r.panel.Set(p)
		tt.Frame()
	}

	// Open the type filter menu (keys.go) without panicking.
	if err := tt.Click("Type"); err != nil {
		t.Fatalf("click Type: %v", err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Render a hash key view (value.go itemColumns + addItemFields) without panicking.
	r.selected.Set("h")
	r.info.Set(db.KeyInfo{Type: "hash", Length: 1})
	r.fields.Set([]db.Field{{Name: "f1", Value: "v1"}})
	tt.Frame()

	// Trigger every async loader with nil KV: none panic, none stick loading, all report error.
	r.loadSlowLog()
	if r.slow.loading.Peek() || !strings.Contains(r.slow.err.Peek(), "not connected") {
		t.Fatalf("loadSlowLog: loading=%v err=%q", r.slow.loading.Peek(), r.slow.err.Peek())
	}
	r.loadIndexes()
	if r.search.loading.Peek() || !strings.Contains(r.search.err.Peek(), "not connected") {
		t.Fatalf("loadIndexes: loading=%v err=%q", r.search.loading.Peek(), r.search.err.Peek())
	}
	r.search.indexes.Set([]string{"idx"})
	r.search.index.Set(0)
	r.runSearch()
	if r.search.loading.Peek() || !strings.Contains(r.search.err.Peek(), "not connected") {
		t.Fatalf("runSearch: loading=%v err=%q", r.search.loading.Peek(), r.search.err.Peek())
	}
	r.loadChannels()
	if !strings.Contains(r.pubsub.err.Peek(), "not connected") {
		t.Fatalf("loadChannels: err=%q", r.pubsub.err.Peek())
	}
	r.loadKey()
	if r.loadingKey.Peek() || !strings.Contains(r.keyErr.Peek(), "not connected") {
		t.Fatalf("loadKey: loading=%v err=%q", r.loadingKey.Peek(), r.keyErr.Peek())
	}
	r.itemsDone.Set(false)
	r.loadMore()
	if r.loadingKey.Peek() || !strings.Contains(r.keyErr.Peek(), "not connected") {
		t.Fatalf("loadMore: loading=%v err=%q", r.loadingKey.Peek(), r.keyErr.Peek())
	}
	r.loadGroups()
	if r.stream.loading.Peek() || !strings.Contains(r.stream.err.Peek(), "not connected") {
		t.Fatalf("loadGroups: loading=%v err=%q", r.stream.loading.Peek(), r.stream.err.Peek())
	}
	r.loadSeries()
	if r.series.loading.Peek() || !strings.Contains(r.series.err.Peek(), "not connected") {
		t.Fatalf("loadSeries: loading=%v err=%q", r.series.loading.Peek(), r.series.err.Peek())
	}
	r.loadVector("el")
	if r.vector.loading.Peek() || !strings.Contains(r.vector.err.Peek(), "not connected") {
		t.Fatalf("loadVector: loading=%v err=%q", r.vector.loading.Peek(), r.vector.err.Peek())
	}
}

// Unsaved edits to a Redis key's value report a CloseReason and Mark so
// closing the tab or quitting prompts instead of silently discarding them.
func TestRedisCloseReasonEditDirty(t *testing.T) {
	f := newFakeRedis(t, stringKey("session:1", "initial", -1))
	_, tt, _, r := openFake(t, f, db.Development)
	r.open("session:1")
	testutil.WaitFor(t, tt, "loaded", func() bool { return !r.loadingKey.Peek() && r.info.Peek().Type == "string" })

	if got := r.CloseReason(); got != "" {
		t.Fatalf("clean CloseReason = %q, want empty", got)
	}
	if got := r.Mark(); got != "" {
		t.Fatalf("clean Mark = %q, want empty", got)
	}

	r.editValue.Set("modified")
	r.editDirty.Set(true)
	if got := r.CloseReason(); !strings.Contains(got, "session:1") || !strings.Contains(got, "unsaved") {
		t.Fatalf("dirty CloseReason = %q, want mention of key and unsaved edits", got)
	}
	if got := r.Mark(); got == "" {
		t.Fatal("dirty Mark = empty, want non-empty")
	}

	r.editDirty.Set(false)
	if got := r.CloseReason(); got != "" {
		t.Fatalf("reverted CloseReason = %q, want empty", got)
	}
}

// Pressing Tab in the Redis console completes when a command prefix advances,
// and lets keyboard focus move normally when empty, already complete, or on Shift+Tab.
func TestRedisConsoleTabNoTrap(t *testing.T) {
	f := newFakeRedis(t, stringKey("k", "v", -1))
	_, tt, _, r := openFake(t, f, db.Development)
	testutil.WaitFor(t, tt, "initial docs load", func() bool { return r.docs.Peek() != nil })
	r.docs.Set(map[string]db.CommandDoc{
		"HGET":    {Name: "HGET"},
		"HGETALL": {Name: "HGETALL"},
	})
	tt.Frame()

	// Empty input: Tab must move focus out of Command.
	if err := tt.Click("Command"); err != nil {
		t.Fatalf("click Command: %v", err)
	}
	tt.Frame()
	if !tt.Focused("Command") {
		t.Fatal("Command not focused after click")
	}
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if tt.Focused("Command") {
		t.Fatal("Tab on empty console input trapped focus")
	}

	// Partial prefix: Tab completes and keeps focus in Command.
	if err := tt.Click("Command"); err != nil {
		t.Fatalf("click Command: %v", err)
	}
	tt.Type("hge")
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if got := r.consoleIn.Peek(); got != "HGET" {
		t.Fatalf("completed = %q, want HGET", got)
	}
	if !tt.Focused("Command") {
		t.Fatal("Tab completion lost focus")
	}

	// Already at common prefix (no further completion): Tab releases focus.
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if tt.Focused("Command") {
		t.Fatal("Tab with no further completion trapped focus")
	}

	// Shift+Tab always moves focus backward even when a prefix could complete.
	r.consoleIn.Set("")
	if err := tt.Click("Command"); err != nil {
		t.Fatalf("click Command: %v", err)
	}
	tt.Type("hg")
	tt.Key(ui.Shift, ui.KeyTab)
	tt.Frame()
	if tt.Focused("Command") {
		t.Fatal("Shift+Tab trapped focus in Command")
	}
}

// Toggling inline key rename keeps the header buttons and key field at the
// same box metrics (0px vertical/horizontal jump), and Escape cancels cleanly.
func TestRedisKeyRenameZeroJump(t *testing.T) {
	f := newFakeRedis(t, stringKey("user:42", "Ada", -1))
	_, tt, _, r := openFake(t, f, db.Development)
	r.open("user:42")
	testutil.WaitFor(t, tt, "loaded", func() bool { return !r.loadingKey.Peek() && r.info.Peek().Type == "string" })
	tt.Frame()

	copyBefore, ok := tt.AccessNamed("Copy key name")
	if !ok {
		t.Fatal("Copy key name button not found")
	}
	renameBefore, ok := tt.AccessNamed("Rename")
	if !ok {
		t.Fatal("Rename button not found")
	}
	keyTextBefore, ok := tt.Find("user:42")
	if !ok {
		t.Fatal("key text user:42 not found")
	}

	if err := tt.Click("Rename"); err != nil {
		t.Fatalf("click Rename: %v", err)
	}
	tt.Frame()
	if !r.renaming.Peek() {
		t.Fatal("renaming did not activate")
	}

	copyAfter, ok := tt.AccessNamed("Copy key name")
	if !ok {
		t.Fatal("Copy key name button missing while renaming")
	}
	renameAfter, ok := tt.AccessNamed("Rename")
	if !ok {
		t.Fatal("Rename button missing while renaming")
	}
	inputBox, ok := tt.AccessNamed("New key name")
	if !ok {
		t.Fatal("New key name input not found")
	}

	if math.Abs(float64(copyAfter.Bounds.X-copyBefore.Bounds.X)) > 1 || math.Abs(float64(copyAfter.Bounds.Y-copyBefore.Bounds.Y)) > 1 {
		t.Fatalf("Copy button jumped on rename: before=%v after=%v", copyBefore.Bounds, copyAfter.Bounds)
	}
	if math.Abs(float64(renameAfter.Bounds.X-renameBefore.Bounds.X)) > 1 || math.Abs(float64(renameAfter.Bounds.Y-renameBefore.Bounds.Y)) > 1 {
		t.Fatalf("Rename button jumped on rename: before=%v after=%v", renameBefore.Bounds, renameAfter.Bounds)
	}
	if inputBox.Bounds.H < 24 {
		t.Fatalf("rename input height = %v, want >= 24", inputBox.Bounds.H)
	}
	if math.Abs(float64(keyTextBefore.Y-inputBox.Bounds.Y)) > 6 {
		t.Fatalf("key text Y jumped on rename: text=%v input=%v", keyTextBefore, inputBox.Bounds)
	}

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if r.renaming.Peek() {
		t.Fatal("Escape did not cancel renaming")
	}
}

// Memory panel's Namespaces and Types tables keep usable height at the default
// 200px panel height instead of crushing Namespaces to 0px.
func TestRedisMemoryNamespacesNotClipped(t *testing.T) {
	f := newFakeRedis(t, stringKey("user:1", "v", -1))
	_, tt, _, r := openFake(t, f, db.Development)
	r.panelH.Set(200)
	r.panel.Set(panelMemory)
	r.memory.byType = []string{"string", "hash"}
	r.memory.report.Set(&db.MemoryReport{
		Keys:   10,
		Total:  10,
		Memory: 1024,
		Largest: []db.KeyStat{
			{Key: "user:1", Type: "string", Memory: 512, TTL: -1},
		},
		Namespaces: []db.NamespaceStat{
			{Prefix: "user", Keys: 6, Memory: 600},
			{Prefix: "session", Keys: 4, Memory: 424},
		},
		ByType: map[string]db.KeySum{
			"string": {Keys: 6, Memory: 600},
			"hash":   {Keys: 4, Memory: 424},
		},
	})
	tt.Frame()
	tt.Frame()

	tableBounds := func(name string) ui.Rect {
		t.Helper()
		for _, n := range tt.AccessAll() {
			if n.Role == ui.RoleTable && n.Name == name {
				return n.Bounds
			}
		}
		t.Fatalf("%s table not found", name)
		return ui.Rect{}
	}

	ns := tableBounds("Namespaces")
	if ns.H < 100 {
		t.Fatalf("Namespaces table clipped at 200px panel: height=%v, want >= 100", ns.H)
	}

	// Scrolling the memory panel at 200px brings Types cleanly into view.
	tt.Scroll(ui.Point{X: ns.X + ns.W/2, Y: ns.Y + ns.H/2}, 0, 200)
	tt.Frame()
	typesScrolled := tableBounds("Types")
	if typesScrolled.H < 90 {
		t.Fatalf("Types table clipped after scrolling 200px panel: height=%v, want >= 90", typesScrolled.H)
	}

	// Growing the panel shows both Namespaces and Types expanded beyond their minimum height.
	r.panelH.Set(520)
	tt.Frame()
	tt.Frame()
	nsTall := tableBounds("Namespaces")
	typesTall := tableBounds("Types")
	if nsTall.H <= ns.H {
		t.Fatalf("Namespaces table did not grow in taller panel: 200px=%v 520px=%v", ns.H, nsTall.H)
	}
	if typesTall.H < 150 {
		t.Fatalf("Types table did not expand in 520px panel: height=%v, want >= 150", typesTall.H)
	}
}
