package mongo

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/dataview/dataviewtest"
	"dgopher/internal/ui/host"

	"github.com/egoist/mygo/ui"
	"go.mongodb.org/mongo-driver/v2/bson"
)

// While the changes are being saved, Discard and Find are refused, from
// their keys, the find bar's Enter and the buttons alike, and say why:
// a save that fails part way applies what it saved to the documents it
// started from, so they must stay as they were. No server is needed: the
// tab is never connected.
func TestCollectionRefusesDiscardAndFindWhileSaving(t *testing.T) {
	h := testHost{dataviewtest.NewFakeHost(t)}
	cfg := offlineConfig(t)
	cn := h.AddConn(cfg)
	ct := NewCollection(h, cn, "shop", "orders")
	h.AddTab(ct)
	tt := testutil.NewTester(t, h.View, 1360, 820)

	ct.read = []bson.Raw{rawDoc(t, bson.D{{Key: "_id", Value: int32(1)}, {Key: "status", Value: "open"}})}
	ct.readVer++
	ct.edits.edit(ct.read, 0, rawDoc(t, bson.D{{Key: "_id", Value: int32(1)}, {Key: "status", Value: "paid"}}))
	ct.loadErr, ct.saving = "", true
	ct.bump()
	tt.Frame()

	refused := func(what string, do func()) {
		t.Helper()
		toasts := len(h.Toasts)
		do()
		tt.Frame()
		if ct.edits.count() != 1 {
			t.Errorf("%s dropped the changes being saved", what)
		}
		if ct.loadErr != "" || h.Pending != nil {
			t.Errorf("%s found the documents again: loadErr %q, asked %+v", what, ct.loadErr, h.Pending)
		}
		if len(h.Toasts) != toasts+1 || h.Toasts[len(h.Toasts)-1] != beingSaved {
			t.Errorf("%s did not say why: toasts %q", what, h.Toasts[toasts:])
		}
	}
	refused("Discard", ct.Discard)
	refused("Find", ct.Find)
	refused("the Discard key", func() { tt.Key(ui.Cmd, ui.KeyR) })
	refused("the Refresh key", func() { tt.Key(0, ui.KeyF5) })
	refused("Enter in the filter", func() {
		h.RequestFocus(host.FocusFilter)
		tt.Frame()
		if !tt.Focused("FILTER") {
			t.Fatal("the filter is not focused")
		}
		tt.Key(0, ui.KeyEnter)
	})
	for _, button := range []string{"Find", "Refresh", "Discard"} {
		toasts := len(h.Toasts)
		_ = tt.Click(button)
		tt.Frame()
		if ct.edits.count() != 1 || ct.loadErr != "" || h.Pending != nil || len(h.Toasts) != toasts {
			t.Errorf("the %s button acted while saving: %d pending, loadErr %q, toasts %q", button, ct.edits.count(), ct.loadErr, h.Toasts[toasts:])
		}
	}
	if !slices.Contains(tt.Texts(), ct.edits.summary()) {
		t.Errorf("the pending changes are not shown: %q", tt.Texts())
	}

	ct.saving = false
	ct.bump()
	ct.Discard()
	if ct.edits.count() != 0 {
		t.Error("Discard after the save did not drop the changes")
	}
}

// While the documents are read, they cannot be edited or saved: a find
// drops the edits when it ends. While the changes are saved, no more
// documents are read: a save that fails part way applies what it saved
// to the documents it started from.
func TestCollectionRefusesEditsWhileReadingAndReadsWhileSaving(t *testing.T) {
	h := testHost{dataviewtest.NewFakeHost(t)}
	cn := h.AddConn(offlineConfig(t))
	ct := NewCollection(h, cn, "shop", "orders")
	h.AddTab(ct)
	tt := testutil.NewTester(t, h.View, 1360, 820)
	ct.read = []bson.Raw{rawDoc(t, bson.D{{Key: "_id", Value: int32(1)}, {Key: "status", Value: "open"}})}
	ct.readVer++
	ct.edits.edit(ct.read, 0, rawDoc(t, bson.D{{Key: "_id", Value: int32(1)}, {Key: "status", Value: "paid"}}))
	ct.loadErr, ct.loading = "", true
	ct.bump()
	tt.Frame()

	ct.Save()
	if h.Confirm != nil || len(h.Errors) != 1 || h.Errors[0] != "Not saved: "+beingRead {
		t.Errorf("Save while reading: confirm %v, errors %q", h.Confirm, h.Errors)
	}
	ct.view.grid.SetSelRow(&ct.view.src, 0)
	for what, edit := range map[string]func(){
		"delete": ct.deleteChosen,
		"insert": func() { ct.openInsert(bson.D{{Key: "n", Value: int32(1)}}); ct.keepInsert() },
		"field":  func() { ct.openFieldEdit(0, "status"); ct.field.Peek().text.Set(`"x"`); ct.keepField(false) },
	} {
		toasts := len(h.Toasts)
		edit()
		if ct.edits.count() != 1 || len(h.Toasts) != toasts+1 || h.Toasts[toasts] != beingRead {
			t.Errorf("%s while reading: %d pending, toasts %q", what, ct.edits.count(), h.Toasts[toasts:])
		}
	}

	ct.loading, ct.saving, ct.cursor, ct.done = false, true, &db.DocCursor{}, false
	ct.bump()
	tt.Frame()
	for what, read := range map[string]func(){"Load More": ct.LoadMore, "Fetch All": ct.FetchAll} {
		toasts := len(h.Toasts)
		read()
		if ct.loading || len(h.Toasts) != toasts+1 || h.Toasts[toasts] != beingSaved {
			t.Errorf("%s while saving: loading %v, toasts %q", what, ct.loading, h.Toasts[toasts:])
		}
	}
	for _, button := range []string{"Load More", "Fetch All"} {
		_ = tt.Click(button)
		tt.Frame()
		if ct.loading {
			t.Errorf("the %s button read while saving", button)
		}
	}
	ct.saving, ct.cursor = false, nil
	ct.bump()
}

// Pressing FocusFilter while the filter box already has focus still consumes
// the focus request so it cannot linger across tab switches.
func TestCollectionFocusFilterWhenAlreadyFocused(t *testing.T) {
	h := testHost{dataviewtest.NewFakeHost(t)}
	cn := h.AddConn(offlineConfig(t))
	ct := NewCollection(h, cn, "shop", "orders")
	h.AddTab(ct)
	tt := testutil.NewTester(t, h.View, 1360, 820)
	tt.Frame()

	h.RequestFocus(host.FocusFilter)
	tt.Frame()
	if !tt.Focused("FILTER") || h.FocusRequest().Target != host.FocusNone {
		t.Fatalf("first FocusFilter: focused=%v want=%q", tt.Focused("FILTER"), h.FocusRequest().Target)
	}

	h.RequestFocus(host.FocusFilter)
	tt.Frame()
	if h.FocusRequest().Target != host.FocusNone {
		t.Fatalf("second FocusFilter while already focused left focusWant=%q", h.FocusRequest().Target)
	}
	if !tt.Focused("FILTER") {
		t.Fatal("filter lost focus")
	}
}

// offlineConfig is a MongoDB connection the test never connects.
func offlineConfig(t *testing.T) db.Config {
	t.Helper()
	cfg, err := db.ParseURL("mongodb://127.0.0.1:1/")
	if err != nil {
		t.Fatal(err)
	}
	cfg.ID, cfg.Name, cfg.Env = "mg", "catalog", db.Development
	return cfg
}

// LoadMore shifts open detail, field edit, and tree fold state for inserted
// documents that follow read documents, preserves unsaved detailText edits,
// and Discard clears stale detail/field state pointing at dropped inserts.
func TestCollectionLoadMoreShiftsInsertedDetailAndDiscardClears(t *testing.T) {
	h := testHost{dataviewtest.NewFakeHost(t)}
	cn := h.AddConn(offlineConfig(t))
	ct := NewCollection(h, cn, "shop", "orders")
	h.AddTab(ct)
	tt := testutil.NewTester(t, h.View, 1360, 820)

	doc1 := rawDoc(t, bson.D{{Key: "_id", Value: int32(1)}, {Key: "status", Value: "read-1"}})
	doc2 := rawDoc(t, bson.D{{Key: "_id", Value: int32(2)}, {Key: "status", Value: "read-2"}})
	doc3 := rawDoc(t, bson.D{{Key: "_id", Value: int32(3)}, {Key: "status", Value: "read-3"}})
	doc4 := rawDoc(t, bson.D{{Key: "_id", Value: int32(4)}, {Key: "status", Value: "read-4"}})
	ins := rawDoc(t, bson.D{{Key: "_id", Value: int32(99)}, {Key: "status", Value: "draft"}})

	ct.read = []bson.Raw{doc1, doc2}
	ct.readVer++
	ct.loadErr = ""
	ct.cursor, ct.done = &db.DocCursor{}, false
	t.Cleanup(func() { ct.cursor = nil })
	ct.edits.inserted = []bson.Raw{ins}
	ct.edits.gen++
	ct.bump()

	// Open the inserted document (index 2) in JSON detail mode and select it in the grid.
	ct.showDetail(2)
	ct.detailJSON.Set(true)
	ct.openFieldEdit(2, "status")
	ct.view.tree.flipped = map[string]bool{"2": true, "2\x00status": true, "1": true}
	tt.Frame()
	ct.view.grid.SetSelRow(&ct.view.src, 2)

	unsaved := `{ _id: 99, status: "edited-draft" }`
	ct.detailText.Set(unsaved)
	tt.Frame()

	// LoadMore brings two more server documents ahead of the pending insert.
	ct.fetchPage = func(context.Context, *db.DocCursor, int) ([]bson.Raw, bool, error) {
		return []bson.Raw{doc3, doc4}, true, nil
	}
	ct.LoadMore()
	testutil.WaitFor(t, tt, "LoadMore", func() bool { return !ct.loading && len(ct.read) == 4 })
	tt.Frame()

	if ct.detail.Peek() != 4 {
		t.Fatalf("ct.detail = %d after LoadMore, want 4", ct.detail.Peek())
	}
	if got := ct.view.chosen(); got != 4 {
		t.Fatalf("ct.view.chosen() = %d after LoadMore, want 4", got)
	}
	if got := ct.view.grid.SelectedRows(&ct.view.src); len(got) != 1 || got[0] != 4 {
		t.Fatalf("SelectedRows = %v after LoadMore, want [4]", got)
	}
	if ct.detailText.Peek() != unsaved {
		t.Fatalf("unsaved detailText was overwritten after LoadMore: %q", ct.detailText.Peek())
	}
	if f := ct.field.Peek(); f == nil || f.place != 4 {
		t.Fatalf("ct.field.place = %v after LoadMore, want 4", f)
	}
	if !ct.view.tree.flipped["4"] || !ct.view.tree.flipped["4\x00status"] || ct.view.tree.flipped["2"] || !ct.view.tree.flipped["1"] {
		t.Fatalf("tree.flipped not shifted properly: %v", ct.view.tree.flipped)
	}

	// Keeping detail changes updates the inserted doc, NOT ct.read[2] (doc3).
	ct.keepDetail(ct.detail.Peek())
	tt.Frame()
	if got := ct.edits.changed[2]; got != nil {
		t.Fatalf("LoadMore shift bug: Keep Changes overwrote read[2] instead of inserted doc")
	}
	if got := ct.edits.inserted[0].Lookup("status").StringValue(); got != "edited-draft" {
		t.Fatalf("inserted doc status = %q, want edited-draft", got)
	}

	// Discard drops pending inserts and must clear stale detail, field, and grid selection pointing at them.
	ct.Discard()
	if ct.detail.Peek() != -1 {
		t.Fatalf("Discard left stale ct.detail = %d, want -1", ct.detail.Peek())
	}
	if ct.field.Peek() != nil {
		t.Fatalf("Discard left stale ct.field = %+v, want nil", ct.field.Peek())
	}
	if got := ct.view.chosen(); got >= len(ct.read) {
		t.Fatalf("Discard left stale ct.view.chosen() = %d (len(read)=%d)", got, len(ct.read))
	}

	// deleteChosen removing one of two pending inserts clears inserted selection
	// instead of silently shifting selection onto the remaining pending insert.
	ins1 := rawDoc(t, bson.D{{Key: "_id", Value: int32(101)}, {Key: "status", Value: "ins1"}})
	ins2 := rawDoc(t, bson.D{{Key: "_id", Value: int32(102)}, {Key: "status", Value: "ins2"}})
	ct.edits.inserted = []bson.Raw{ins1, ins2}
	ct.edits.gen++
	ct.bump()
	ct.view.grid.SetSelRow(&ct.view.src, len(ct.read)) // index 4 (ins1)
	tt.Frame()
	ct.deleteChosen()
	if len(ct.edits.inserted) != 1 || ct.edits.inserted[0].Lookup("status").StringValue() != "ins2" {
		t.Fatalf("deleteChosen left unexpected inserts: %d", len(ct.edits.inserted))
	}
	if got := ct.view.chosen(); got >= len(ct.read) {
		t.Fatalf("deleteChosen left selection on remaining insert index %d (len(read)=%d)", got, len(ct.read))
	}

	// Filtered grid where from-1 is hidden: deleting an inserted doc must never
	// land SelRow on a remaining pending insert (falls back to -1 when no read
	// row matches the filter, or to the last visible read row < len(read)).
	ct.edits.inserted = []bson.Raw{ins1, ins2}
	ct.edits.gen++
	ct.view.grid.Filter.Set("ins")
	ct.bump()
	ct.view.grid.SetSelRow(&ct.view.src, 0) // first filtered view row -> ins1 (data index 4)
	tt.Frame()
	ct.deleteChosen()
	if got := ct.view.chosen(); got != -1 {
		t.Fatalf("filtered deleteChosen (only inserts visible): chosen = %d, want -1", got)
	}
	if sel := ct.view.grid.SelectedRows(&ct.view.src); len(sel) != 0 {
		t.Fatalf("filtered deleteChosen (only inserts visible): SelectedRows = %v, want empty", sel)
	}

	// Filter matching doc0 (index 0) and inserts, while hiding from-1 (index 3).
	doc0Match := rawDoc(t, bson.D{{Key: "_id", Value: int32(1)}, {Key: "status", Value: "ins-read"}})
	ct.read[0] = doc0Match
	ct.readVer++
	ct.edits.inserted = []bson.Raw{ins1, ins2}
	ct.edits.gen++
	ct.bump()
	ct.view.grid.SetSelRow(&ct.view.src, 1) // filtered view order [0, 4, 5] -> ins1 (data index 4)
	tt.Frame()
	ct.deleteChosen()
	if got := ct.view.chosen(); got != 0 {
		t.Fatalf("filtered deleteChosen (doc0 visible, from-1 hidden): chosen = %d, want 0", got)
	}
}

// A tree with more than treeLines collapsed roots stops at treeLines and
// reports truncation instead of rendering every collapsed root.
func TestDocTreeCapsCollapsedRoots(t *testing.T) {
	const total = treeLines + 500
	doc := rawDoc(t, bson.D{{Key: "_id", Value: int32(1)}, {Key: "note", Value: "hello"}})
	roots := make([]treeRoot, total)
	for i := range roots {
		roots[i] = treeRoot{label: "Document " + strconv.Itoa(i+1), doc: doc}
	}
	var tree docTree
	tree.flipped = map[string]bool{"0": true} // collapse root 0 too so all roots are collapsed
	var truncated bool
	tt := testutil.NewTester(t, func() {
		truncated = tree.view(roots, treeLines)
	}, 800, 600)
	tt.Frame()

	if !truncated {
		t.Fatal("docTree.view reported truncated=false for >treeLines collapsed roots")
	}
	if tt.HasText("Document " + strconv.Itoa(total)) {
		t.Fatalf("docTree.view rendered Document %d past maxLines=%d", total, treeLines)
	}
	if tt.HasText("Document " + strconv.Itoa(treeLines+1)) {
		t.Fatalf("docTree.view rendered Document %d past maxLines=%d", treeLines+1, treeLines)
	}
	// Every text should stay within the capped rows.
	count := 0
	for _, s := range tt.Texts() {
		if strings.HasPrefix(s, "Document ") {
			count++
		}
	}
	if count != treeLines {
		t.Fatalf("rendered %d root labels, want %d", count, treeLines)
	}

	// An open array larger than maxLines also stops walking at maxLines.
	bigArr := make(bson.A, 5000)
	for i := range bigArr {
		bigArr[i] = int32(i)
	}
	arrDoc := rawDoc(t, bson.D{{Key: "items", Value: bigArr}})
	var arrTree docTree
	var arrTruncated bool
	ttArr := testutil.NewTester(t, func() {
		arrTruncated = arrTree.view([]treeRoot{{label: "Document 1", doc: arrDoc}}, 50)
	}, 800, 600)
	ttArr.Frame()
	if !arrTruncated {
		t.Fatal("docTree.view reported truncated=false for large open array")
	}
	if ttArr.HasText("4999") {
		t.Fatal("docTree.view walked array elements past maxLines")
	}
}

// Unsaved edits in the MongoDB document detail JSON view, insert dialog, and
// field edit dialog prompt before being discarded.
func TestMongoDialogsDismissGuard(t *testing.T) {
	h := testHost{dataviewtest.NewFakeHost(t)}
	cn := h.AddConn(offlineConfig(t))
	ct := NewCollection(h, cn, "shop", "orders")
	h.AddTab(ct)
	var reactiveMark string
	tt := testutil.NewTester(t, func() {
		// Mirror tabbar.go: subscribe to ct.Mark() before detailView mounts.
		ui.Effect(func() {
			reactiveMark = ct.Mark()
		})
		h.View()
	}, 1360, 820)

	ct.read = []bson.Raw{
		rawDoc(t, bson.D{{Key: "_id", Value: int32(1)}, {Key: "status", Value: "open"}}),
		rawDoc(t, bson.D{{Key: "_id", Value: int32(2)}, {Key: "status", Value: "shipped"}}),
	}
	ct.readVer++
	ct.loadErr, ct.loading = "", false
	ct.bump()
	tt.Frame()

	// clickDetail clicks the detail pane's button named label (rightmost match,
	// since the collection toolbar also has Tree and JSON mode buttons).
	clickDetail := func(label string) {
		t.Helper()
		var best ui.Rect
		found := false
		for _, n := range tt.AccessAll() {
			if n.Name == label && (!found || n.Bounds.X > best.X) {
				best, found = n.Bounds, true
			}
		}
		if !found {
			t.Fatalf("detail button %q not found", label)
		}
		tt.ClickAt(ui.Point{X: best.X + best.W/2, Y: best.Y + best.H/2})
		tt.Frame()
	}

	// 1. Document detail JSON -> Tree & Close prompt only when JSON is dirty.
	ct.showDetail(0)
	tt.Frame()
	clickDetail("JSON")
	if !ct.detailJSON.Peek() {
		t.Fatal("did not switch to JSON mode")
	}
	// Clean JSON -> Tree switches immediately without prompting.
	clickDetail("Tree")
	if ct.detailJSON.Peek() || h.Discard != nil {
		t.Fatalf("clean Tree switch: detailJSON=%v discard=%v", ct.detailJSON.Peek(), h.Discard != nil)
	}

	// Dirty JSON: re-clicking JSON must not disarm detailDirty; CloseReason/Mark
	// and a tab-bar-style reactive Mark() effect mounted before detailView report it.
	clickDetail("JSON")
	ct.detailText.Set(`{ _id: 1, status: "paid" }`)
	tt.Frame()
	if reactiveMark == "" {
		t.Fatal("reactive Mark() effect did not fire when detail JSON became dirty")
	}
	clickDetail("JSON")
	if ct.CloseReason() == "" || ct.Mark() == "" {
		t.Fatalf("dirty JSON not reported by CloseReason=%q Mark=%q after re-clicking JSON", ct.CloseReason(), ct.Mark())
	}
	// Unrelated pending edits (Insert or field edit on doc 1) must preserve
	// doc 0's unkept JSON edits.
	const dirtyDoc0 = `{ _id: 1, status: "paid" }`
	ct.openInsert(nil)
	ct.insert.Peek().text.Set(`{ status: "new" }`)
	ct.keepInsert()
	tt.Frame()
	if got := ct.detailText.Peek(); got != dirtyDoc0 {
		t.Fatalf("unrelated keepInsert overwrote dirty detailText: got %q, want %q", got, dirtyDoc0)
	}
	ct.openFieldEdit(1, "status")
	if ct.field.Peek() == nil {
		t.Fatal("openFieldEdit on unrelated doc 1 did not open")
	}
	ct.field.Peek().text.Set(`"delivered"`)
	ct.keepField(false)
	tt.Frame()
	if got := ct.detailText.Peek(); got != dirtyDoc0 {
		t.Fatalf("unrelated keepField overwrote dirty detailText: got %q, want %q", got, dirtyDoc0)
	}
	// Editing a field on the open dirty doc 0 itself prompts before discarding.
	ct.openFieldEdit(0, "status")
	if h.Discard == nil || ct.field.Peek() != nil {
		t.Fatalf("openFieldEdit on dirty doc 0 did not guard: discard=%v field=%v", h.Discard != nil, ct.field.Peek() != nil)
	}
	h.Discard = nil
	// Find (F5 / Refresh) prompts before AskPending even when kept edits exist.
	ct.Find()
	if h.Discard == nil {
		t.Fatal("Find() with kept edits did not guard unkept detail JSON edits")
	}
	h.Discard = nil
	// Clear kept edits so subsequent CloseReason/Mark assertions test detailDirty
	// alone; reactiveMark must stay non-empty even when edits.count() drops to 0.
	ct.edits.clear()
	ct.bump()
	tt.Frame()
	if reactiveMark == "" {
		t.Fatal("reactive Mark() dropped to empty when unrelated kept edits cleared while detail JSON was dirty")
	}
	// Discard prompts when discarding kept edits on the open dirty document.
	ct.edits.edit(ct.read, 0, rawDoc(t, bson.D{{Key: "_id", Value: int32(1)}, {Key: "status", Value: "pending"}}))
	ct.detailDoc = ct.shownDocs()[0]
	ct.detailOf = [2]int{ct.readVer, ct.edits.gen}
	ct.bump()
	tt.Frame()
	ct.Discard()
	if h.Discard == nil {
		t.Fatal("Discard() did not guard unkept detail JSON edits on edited document")
	}
	h.Discard = nil
	ct.edits.clear()
	ct.detailDoc = ct.shownDocs()[0]
	ct.detailOf = [2]int{ct.readVer, ct.edits.gen}
	ct.bump()
	tt.Frame()
	// Keeping whitespace-only JSON edits reformats detailText and clears dirty state.
	ct.detailText.Set(`{ _id: 1, status: "open" }`)
	tt.Frame()
	if !ct.detailDirty() {
		t.Fatal("whitespace-only edit did not register as detailDirty")
	}
	ct.keepDetail(0)
	tt.Frame()
	if ct.detailDirty() || reactiveMark != "" {
		t.Fatalf("keepDetail on whitespace-only JSON left dirty=%v reactiveMark=%q", ct.detailDirty(), reactiveMark)
	}
	// Restore dirty state for Find and subsequent showDetail/Tree/Close checks.
	ct.detailText.Set(dirtyDoc0)
	tt.Frame()
	// Find (F5 / Refresh) also prompts when no kept edits exist.
	ct.Find()
	if h.Discard == nil {
		t.Fatal("Find() did not guard unkept detail JSON edits")
	}
	h.Discard = nil
	// Switching to another document via showDetail prompts before discarding,
	// and reactive Mark() keeps tracking edits on the new document.
	ct.showDetail(1)
	if ct.detail.Peek() != 0 || h.Discard == nil {
		t.Fatalf("dirty showDetail(1) did not guard: detail=%d discard=%v", ct.detail.Peek(), h.Discard != nil)
	}
	switchDoc := h.Discard
	h.Discard = nil
	switchDoc()
	tt.Frame()
	if ct.detail.Peek() != 1 || reactiveMark != "" {
		t.Fatalf("after confirmed switch to doc 1: detail=%d reactiveMark=%q", ct.detail.Peek(), reactiveMark)
	}
	ct.detailText.Set(`{ _id: 2, status: "refunded" }`)
	tt.Frame()
	if reactiveMark == "" {
		t.Fatal("reactive Mark() effect did not fire after editing switched document JSON")
	}
	// Dirty JSON -> Tree asks before discarding.
	clickDetail("Tree")
	if !ct.detailJSON.Peek() || h.Discard == nil {
		t.Fatalf("dirty Tree switch did not guard: detailJSON=%v discard=%v", ct.detailJSON.Peek(), h.Discard != nil)
	}
	// Confirming discard completes the switch to Tree and clears CloseReason/Mark.
	discard := h.Discard
	h.Discard = nil
	discard()
	tt.Frame()
	if ct.detailJSON.Peek() {
		t.Fatal("confirmed Tree switch stayed in JSON mode")
	}
	if ct.CloseReason() != "" || ct.Mark() != "" || reactiveMark != "" {
		t.Fatalf("after discard, CloseReason=%q Mark=%q reactiveMark=%q, want empty", ct.CloseReason(), ct.Mark(), reactiveMark)
	}

	// Dirty JSON -> Close asks before closing detail pane.
	clickDetail("JSON")
	ct.detailText.Set(`{ _id: 2, status: "cancelled" }`)
	tt.Frame()
	clickDetail("Close")
	if ct.detail.Peek() != 1 || h.Discard == nil {
		t.Fatalf("dirty Close did not guard: detail=%d discard=%v", ct.detail.Peek(), h.Discard != nil)
	}
	discard = h.Discard
	h.Discard = nil
	discard()
	tt.Frame()
	if ct.detail.Peek() != -1 {
		t.Fatalf("confirmed Close left detail=%d", ct.detail.Peek())
	}

	// 2. Insert document dialog DismissGuard.
	ct.openInsert(nil)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if ct.insert.Peek() != nil {
		t.Fatal("untouched insert dialog stayed open on Escape")
	}

	ct.openInsert(nil)
	tt.Frame()
	ct.insert.Peek().text.Set(`{ status: "draft" }`)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if ct.insert.Peek() == nil || !ct.insert.Peek().open.Peek() || !tt.HasText("Discard your changes?") {
		t.Fatalf("dirty insert dialog closed without asking: insert=%v texts=%q", ct.insert.Peek() != nil, tt.Texts())
	}
	if err := tt.Click("Keep Editing"); err != nil {
		t.Fatalf("click Keep Editing on insert: %v", err)
	}
	tt.Frame()
	if ct.insert.Peek() == nil || tt.HasText("Discard your changes?") {
		t.Fatal("Keep Editing did not keep insert dialog open")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if err := tt.Click("Discard"); err != nil {
		t.Fatalf("click Discard on insert: %v", err)
	}
	tt.Frame()
	if ct.insert.Peek() != nil {
		t.Fatal("Discard did not close insert dialog")
	}

	// 3. Field edit dialog DismissGuard.
	ct.openFieldEdit(0, "status")
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if ct.field.Peek() != nil {
		t.Fatal("untouched field edit dialog stayed open on Escape")
	}

	ct.openFieldEdit(0, "status")
	tt.Frame()
	ct.field.Peek().text.Set(`"paid"`)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if ct.field.Peek() == nil || !ct.field.Peek().open.Peek() || !tt.HasText("Discard your changes?") {
		t.Fatalf("dirty field edit dialog closed without asking: field=%v texts=%q", ct.field.Peek() != nil, tt.Texts())
	}
	if err := tt.Click("Keep Editing"); err != nil {
		t.Fatalf("click Keep Editing on field: %v", err)
	}
	tt.Frame()
	if ct.field.Peek() == nil || tt.HasText("Discard your changes?") {
		t.Fatal("Keep Editing did not keep field dialog open")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if err := tt.Click("Discard"); err != nil {
		t.Fatalf("click Discard on field: %v", err)
	}
	tt.Frame()
	if ct.field.Peek() != nil {
		t.Fatal("Discard did not close field edit dialog")
	}
}

// CollectionTab shows compact EnvBadge only for Staging/Production, renders
// EnvModal bands on Insert, Field Edit, and Save Statements dialogs, and
// reacts live to TrackConn config changes.
func TestMongoDialogsEnvModal(t *testing.T) {
	h := testHost{dataviewtest.NewFakeHost(t)}
	cfg := offlineConfig(t)
	cfg.Name = "ProdMongo"
	cfg.Env = db.Production
	cn := h.AddConn(cfg)
	ct := NewCollection(h, cn, "shop", "orders")
	h.AddTab(ct)
	tt := testutil.NewTester(t, h.View, 1360, 820)
	ct.read = []bson.Raw{rawDoc(t, bson.D{{Key: "_id", Value: int32(1)}, {Key: "status", Value: "open"}})}
	ct.readVer++
	ct.loadErr = ""
	ct.bump()
	tt.Frame()

	// Production toolbar shows compact PROD badge.
	if !tt.HasExactText("PROD") {
		t.Fatalf("Production collection toolbar missing compact PROD badge: %q", tt.Texts())
	}

	// 1. Field Edit modal shows EnvBand.
	ct.openFieldEdit(0, "status")
	tt.Frame()
	if !tt.HasText("ProdMongo · Production") {
		t.Fatalf("Field Edit modal missing EnvBand: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// 2. Insert modal shows EnvBand.
	ct.openInsert(nil)
	tt.Frame()
	if !tt.HasText("ProdMongo · Production") {
		t.Fatalf("Insert modal missing EnvBand: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// 3. Save Statements modal shows EnvBand.
	ct.edits.edit(ct.read, 0, rawDoc(t, bson.D{{Key: "_id", Value: int32(1)}, {Key: "status", Value: "paid"}}))
	ct.bump()
	ct.openStatements()
	tt.Frame()
	if !tt.HasText("ProdMongo · Production") {
		t.Fatalf("Save Statements modal missing EnvBand: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	ct.Discard()
	tt.Frame()

	// Switching to Development hides the compact toolbar badge reactively.
	cn.Config.Env = db.Development
	cn.OnChange()
	tt.Frame()
	if tt.HasExactText("PROD") || tt.HasExactText("STAGING") || tt.HasExactText("DEV") {
		t.Fatalf("Development collection toolbar showed compact env badge: %q", tt.Texts())
	}

	// Switching to ReadOnly updates the status bar reactively via TrackConn.
	cn.Config.ReadOnly = true
	cn.OnChange()
	tt.Frame()
	if !tt.HasText("ProdMongo is read-only. Edit the connection to allow writes.") {
		t.Fatalf("read-only note missing after TrackConn update: %q", tt.Texts())
	}
}
