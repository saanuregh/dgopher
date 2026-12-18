package redis

import (
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// stringKey answers the commands that read a string key holding value.
func stringKey(key, value string, ttlMS int64) func(args []string) any {
	return func(args []string) any {
		switch strings.ToUpper(args[0]) {
		case "SCAN":
			return []any{"0", []string{key}}
		case "TYPE":
			return fakeStatus("string")
		case "PTTL":
			return ttlMS
		case "STRLEN":
			return int64(len(value))
		case "GETRANGE", "GET":
			return value
		case "SET", "EXPIRE", "PERSIST", "EVAL":
			return fakeStatus("OK")
		}
		return unhandled{}
	}
}

// A string that is not UTF-8 shows as hex, read only: typing in it
// cannot save the value with its bytes replaced.
func TestBinaryStringIsNotEditedRaw(t *testing.T) {
	value := "\xff\xfe\x00bin\x80"
	f := newFakeRedis(t, stringKey("blob", value, -1))
	_, tt, _, r := openFake(t, f, db.Development)
	r.open("blob")
	testutil.WaitFor(t, tt, "the value", func() bool { return !r.loadingKey.Peek() && r.info.Peek().Type == "string" })
	if err := tt.Click("Value"); err == nil {
		tt.Type("x")
		tt.Frame()
	}
	if tt.HasText("Save") {
		tt.Key(ui.Ctrl, ui.KeyS)
		testutil.WaitFor(t, tt, "the write", func() bool { return len(f.SentNamed("SET")) > 0 })
	}
	for _, set := range f.SentNamed("SET") {
		if !utf8.ValidString(set[2]) || strings.ContainsRune(set[2], utf8.RuneError) {
			t.Fatalf("SET wrote %q over the binary %q", set[2], value)
		}
	}
	if !tt.HasText("Not UTF-8: shown as hex, read only.") {
		t.Fatalf("no note that the value is binary: %v", slices.Compact(tt.Texts()))
	}
}

// Saving a string keeps its time to live and guards against concurrent
// deletion or type change: by SET XX GET KEEPTTL from Redis 6.2, and by
// an atomic script before.
func TestSaveStringKeepsTTL(t *testing.T) {
	for _, c := range []struct {
		version string
		sent    string
	}{
		{"7.4.0", "SET"},
		{"6.2.0", "SET"},
		{"6.0.20", "EVAL"},
		{"5.0.14", "EVAL"},
	} {
		f := newFakeRedis(t, stringKey("greeting", "hello", 90_000))
		f.version = c.version
		a, tt, _, r := openFake(t, f, db.Development)
		r.open("greeting")
		testutil.WaitFor(t, tt, "the value", func() bool { return !r.loadingKey.Peek() && r.info.Peek().Type == "string" })
		r.saveString("greeting", "hi")
		testutil.WaitFor(t, tt, "the write", func() bool { return len(f.SentNamed(c.sent)) > 0 || len(a.Errors) > 0 })
		if len(a.Errors) > 0 {
			t.Fatalf("Redis %s: %v", c.version, a.Errors)
		}
		args := f.SentNamed(c.sent)[0]
		switch c.sent {
		case "SET":
			if !slices.Equal(args, []string{"SET", "greeting", "hi", "XX", "GET", "KEEPTTL"}) {
				t.Fatalf("Redis %s: sent %q", c.version, args)
			}
		case "EVAL":
			if !strings.Contains(args[1], "PX") || !slices.Equal(args[2:], []string{"1", "greeting", "hi"}) {
				t.Fatalf("Redis %s: sent %q", c.version, args)
			}
		}
	}
}

// Load All asks first for a string larger than 10 MiB, and reads a
// smaller one at once.
func TestLoadAllAsksAboveTenMiB(t *testing.T) {
	big := strings.Repeat("x", stringStart+1)
	f := newFakeRedis(t, func(args []string) any {
		if strings.EqualFold(args[0], "STRLEN") {
			return int64(11 << 20)
		}
		return stringKey("big", big, -1)(args)
	})
	a, tt, _, r := openFake(t, f, db.Development)
	r.open("big")
	testutil.WaitFor(t, tt, "the value", func() bool { return !r.loadingKey.Peek() && r.info.Peek().Type == "string" })
	if err := tt.Click("Load All"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.Confirm == nil || len(f.SentNamed("GET")) > 0 {
		t.Fatalf("an 11 MiB string loads without asking: confirm %+v", a.Confirm)
	}
	a.Confirm.OnConfirm()
	a.Confirm = nil
	testutil.WaitFor(t, tt, "the whole string", func() bool { return r.whole.Peek() })
}

// stringKeyRanged answers string commands honoring GETRANGE bounds.
func stringKeyRanged(key, value string) func(args []string) any {
	return func(args []string) any {
		switch strings.ToUpper(args[0]) {
		case "GETRANGE":
			end := min(len(value), stringStart)
			return value[:end]
		default:
			return stringKey(key, value, -1)(args)
		}
	}
}

// A UTF-8 string larger than 64 KiB stays read-only after Load All with a
// Copy All action and ignores Save, an exact-64 KiB string becomes editable
// after Load All, and a <=64 KiB string edited past 64 KiB still saves.
func TestStringLoadAllAboveCapIsReadOnlyWithCopyAll(t *testing.T) {
	t.Run("above cap stays read-only with Copy All", func(t *testing.T) {
		full := `{"data":"` + strings.Repeat("a", stringStart+100) + `"}`
		f := newFakeRedis(t, stringKeyRanged("huge", full))
		a, tt, _, r := openFake(t, f, db.Development)
		r.open("huge")
		testutil.WaitFor(t, tt, "the value", func() bool { return !r.loadingKey.Peek() && r.info.Peek().Type == "string" })
		if r.whole.Peek() {
			t.Fatal("initial load marked >64 KiB string whole")
		}
		if err := tt.Click("Load All"); err != nil {
			t.Fatal(err)
		}
		testutil.WaitFor(t, tt, "the whole string", func() bool { return !r.loadingKey.Peek() && r.whole.Peek() })
		tt.Frame()

		if !r.valueArea.ReadOnly {
			t.Fatal("editor became writable for >64 KiB string after Load All")
		}
		if tt.HasText("Format JSON") {
			t.Fatal("Format JSON shown on read-only >64 KiB string")
		}
		if !tt.HasText("too large to edit here") {
			t.Fatalf("missing read-only truncation note: %v", slices.Compact(tt.Texts()))
		}
		if err := tt.Click("Copy All"); err != nil {
			t.Fatalf("Copy All button missing: %v", err)
		}
		if a.Clipboard != full {
			t.Fatalf("Copy All copied %d bytes, want %d", len(a.Clipboard), len(full))
		}
		// Even if editDirty is set, Save must not show or fire on keymap.Save.
		r.editDirty.Set(true)
		tt.Frame()
		if tt.HasText("Save") {
			t.Fatal("Save button shown for truncated >64 KiB string")
		}
		tt.Key(ui.Ctrl, ui.KeyS)
		tt.Frame()
		if sets := f.SentNamed("SET"); len(sets) > 0 {
			t.Fatalf("keymap.Save wrote truncated value: %d SET commands", len(sets))
		}
	})

	t.Run("exact 64 KiB string is editable after Load All", func(t *testing.T) {
		exact := strings.Repeat("b", stringStart)
		f := newFakeRedis(t, stringKeyRanged("exact", exact))
		_, tt, _, r := openFake(t, f, db.Development)
		r.open("exact")
		testutil.WaitFor(t, tt, "the value", func() bool { return !r.loadingKey.Peek() && r.info.Peek().Type == "string" })
		if err := tt.Click("Load All"); err != nil {
			t.Fatal(err)
		}
		testutil.WaitFor(t, tt, "the whole string", func() bool { return !r.loadingKey.Peek() && r.whole.Peek() })
		tt.Frame()

		if r.valueArea.ReadOnly {
			t.Fatal("exact 64 KiB string should be editable after Load All")
		}
		if tt.HasText("Copy All") {
			t.Fatal("Copy All should not appear for exact 64 KiB string")
		}
		edited := "z" + exact[1:]
		r.editValue.Set(edited)
		r.editDirty.Set(true)
		testutil.Settled(t, tt, "Save")
		if err := tt.Click("Save"); err != nil {
			t.Fatalf("Save button missing for exact 64 KiB string: %v", err)
		}
		testutil.WaitFor(t, tt, "SET", func() bool { return len(f.SentNamed("SET")) > 0 })
		if got := f.SentNamed("SET")[0][2]; got != edited {
			t.Fatalf("SET wrote %d bytes, want %d", len(got), len(edited))
		}
	})

	t.Run("small string edited past 64 KiB still saves", func(t *testing.T) {
		f := newFakeRedis(t, stringKeyRanged("small", "hello"))
		_, tt, _, r := openFake(t, f, db.Development)
		r.open("small")
		testutil.WaitFor(t, tt, "the value", func() bool { return !r.loadingKey.Peek() && r.whole.Peek() })
		tt.Frame()

		pasted := strings.Repeat("p", stringStart+200)
		r.editValue.Set(pasted)
		r.editDirty.Set(true)
		testutil.Settled(t, tt, "Save")
		if err := tt.Click("Save"); err != nil {
			t.Fatalf("Save button missing after pasting past 64 KiB: %v", err)
		}
		testutil.WaitFor(t, tt, "SET", func() bool { return len(f.SentNamed("SET")) > 0 })
		if got := f.SentNamed("SET")[0][2]; got != pasted {
			t.Fatalf("SET wrote %d bytes, want %d", len(got), len(pasted))
		}
	})

	t.Run("ReJSON-RL above cap stays read-only with Copy All", func(t *testing.T) {
		full := `{"data":"` + strings.Repeat("j", stringStart+100) + `"}`
		f := newFakeRedis(t, func(args []string) any {
			switch strings.ToUpper(args[0]) {
			case "SCAN":
				return []any{"0", []string{"bigdoc"}}
			case "TYPE":
				return fakeStatus("ReJSON-RL")
			case "PTTL":
				return int64(-1)
			case "JSON.GET":
				return full
			case "JSON.SET":
				return fakeStatus("OK")
			}
			return unhandled{}
		})
		a, tt, _, r := openFake(t, f, db.Development)
		r.open("bigdoc")
		testutil.WaitFor(t, tt, "json doc", func() bool { return !r.loadingKey.Peek() && r.info.Peek().Type == "ReJSON-RL" })
		tt.Frame()

		if !r.whole.Peek() {
			t.Fatal("ReJSON-RL doc should be marked whole")
		}
		if !r.jsonArea.ReadOnly {
			t.Fatal("ReJSON-RL >64 KiB doc should be read-only")
		}
		if tt.HasText("Not JSON.") || tt.HasText("Format") {
			t.Fatalf("unexpected edit controls on truncated ReJSON-RL: %v", slices.Compact(tt.Texts()))
		}
		if err := tt.Click("Copy All"); err != nil {
			t.Fatalf("Copy All button missing on truncated ReJSON-RL: %v", err)
		}
		if a.Clipboard != r.value.Peek() || len(a.Clipboard) <= stringStart {
			t.Fatalf("Copy All copied %d bytes, want full %d bytes", len(a.Clipboard), len(r.value.Peek()))
		}
		r.editDirty.Set(true)
		tt.Frame()
		tt.Key(ui.Ctrl, ui.KeyS)
		tt.Frame()
		if sets := f.SentNamed("JSON.SET"); len(sets) > 0 {
			t.Fatalf("keymap.Save sent JSON.SET for truncated doc")
		}
	})
}

func TestSaveStringGuardsDeleteAndTypeChange(t *testing.T) {
	t.Run("version routing", func(t *testing.T) {
		for _, ver := range []string{"", "6.2.0", "7.2.4", "7.4.0", "8.0.0"} {
			got := setKeepingTTL("k", "v", ver)
			want := []string{"SET", "k", "v", "XX", "GET", "KEEPTTL"}
			if !slices.Equal(got, want) {
				t.Errorf("version %q: setKeepingTTL = %q, want %q", ver, got, want)
			}
		}
		for _, ver := range []string{"5.0.14", "6.0.20"} {
			got := setKeepingTTL("k", "v", ver)
			if len(got) != 5 || got[0] != "EVAL" || got[2] != "1" || got[3] != "k" || got[4] != "v" {
				t.Fatalf("version %q: setKeepingTTL = %q, want EVAL", ver, got)
			}
			for _, sub := range []string{"TYPE", ".ok", "none", "string", "PTTL", "ttl == 0", "PX"} {
				if !strings.Contains(got[1], sub) {
					t.Errorf("version %q: saveStringScript missing %q", ver, sub)
				}
			}
		}
	})

	t.Run("deleted key preserves unsaved edit", func(t *testing.T) {
		f := newFakeRedis(t, func(args []string) any {
			if strings.EqualFold(args[0], "SET") {
				return nil // XX nil reply: key was deleted
			}
			return stringKey("greeting", "hello", -1)(args)
		})
		a, tt, _, r := openFake(t, f, db.Development)
		r.open("greeting")
		testutil.WaitFor(t, tt, "loaded", func() bool { return !r.loadingKey.Peek() && r.info.Peek().Type == "string" })
		r.editValue.Set("unsaved edit")
		r.editDirty.Set(true)
		r.saveString("greeting", "unsaved edit")
		testutil.WaitFor(t, tt, "error report", func() bool { return len(a.Reports) > 0 })
		if got := a.Reports[len(a.Reports)-1].Detail; !strings.Contains(got, "was deleted: reload it") {
			t.Fatalf("unexpected error report: %+v", a.Reports[len(a.Reports)-1])
		}
		if r.editValue.Peek() != "unsaved edit" || !r.editDirty.Peek() {
			t.Fatalf("unsaved edit lost: value=%q dirty=%v", r.editValue.Peek(), r.editDirty.Peek())
		}
	})

	t.Run("type changed key wraps WRONGTYPE and preserves unsaved edit", func(t *testing.T) {
		f := newFakeRedis(t, func(args []string) any {
			if strings.EqualFold(args[0], "SET") {
				return fakeError("WRONGTYPE Operation against a key holding the wrong kind of value")
			}
			return stringKey("greeting", "hello", -1)(args)
		})
		a, tt, _, r := openFake(t, f, db.Development)
		r.open("greeting")
		testutil.WaitFor(t, tt, "loaded", func() bool { return !r.loadingKey.Peek() && r.info.Peek().Type == "string" })
		r.editValue.Set("unsaved edit")
		r.editDirty.Set(true)
		r.saveString("greeting", "unsaved edit")
		testutil.WaitFor(t, tt, "error report", func() bool { return len(a.Reports) > 0 })
		detail := a.Reports[len(a.Reports)-1].Detail
		if !strings.Contains(detail, "is no longer a string: reload it") || !strings.Contains(detail, "WRONGTYPE") {
			t.Fatalf("unexpected error report: %+v", a.Reports[len(a.Reports)-1])
		}
		if r.editValue.Peek() != "unsaved edit" || !r.editDirty.Peek() {
			t.Fatalf("unsaved edit lost: value=%q dirty=%v", r.editValue.Peek(), r.editDirty.Peek())
		}
	})

	t.Run("nil KV fails cleanly without panic", func(t *testing.T) {
		f := newFakeRedis(t, stringKey("greeting", "hello", -1))
		a, _, cn, r := openFake(t, f, db.Development)
		orig := cn.Store
		cn.Store = nil
		defer func() { cn.Store = orig }()
		r.serverVersion = ""
		r.saveString("greeting", "hi")
		if len(a.Errors) == 0 || !strings.Contains(a.Errors[len(a.Errors)-1], "not connected") {
			t.Fatalf("expected not-connected error, got %v", a.Errors)
		}
	})

	t.Run("closed tab during version lookup skips write", func(t *testing.T) {
		infoStarted := make(chan struct{}, 1)
		releaseInfo := make(chan struct{})
		f := newFakeRedis(t, func(args []string) any {
			if strings.EqualFold(args[0], "INFO") {
				select {
				case infoStarted <- struct{}{}:
				default:
				}
				<-releaseInfo
				return "# Server\r\nredis_version:7.4.0\r\n"
			}
			return stringKey("greeting", "hello", -1)(args)
		})
		a, tt, _, r := openFake(t, f, db.Development)
		r.serverVersion = ""
		r.saveString("greeting", "hi")
		<-infoStarted
		r.Close()
		close(releaseInfo)
		// Pump frames so the background callback runs on the UI thread.
		for range 10 {
			tt.Frame()
		}
		if len(f.SentNamed("SET"))+len(f.SentNamed("EVAL")) > 0 || len(a.Errors) > 0 || len(a.Reports) > 0 {
			t.Fatalf("closed tab ran write: sent=%v errors=%v reports=%v", f.Sent(), a.Errors, a.Reports)
		}
	})
}

type fakeError string

func (e fakeError) Error() string { return string(e) }

// Format JSON debounces PrettyValue behind a fast prefix/size guard and reuses
// the cached pretty text on click with zero reparse; blank key/vector loaders
// show DelayedSpinner after ShowAfter; Production shows compact EnvBadge,
// RunsOn, EnvModal, and reactive TrackConn updates.
func TestRedisDebouncedFormatAndLoaders(t *testing.T) {
	t.Run("debounced format JSON reuses cache and skips non-JSON", func(t *testing.T) {
		origPretty := prettyValue
		calls := 0
		prettyValue = func(s string) string {
			calls++
			return origPretty(s)
		}
		defer func() { prettyValue = origPretty }()

		f := newFakeRedis(t, stringKey("doc", `{"a":1}`, -1))
		_, tt, cn, r := openFake(t, f, db.Development)
		if tt.HasExactText("DEV") || tt.HasExactText("PROD") {
			t.Fatalf("development toolbar showed compact env badge: %q", tt.Texts())
		}
		r.open("doc")
		// Wait for the background GET without testutil.WaitFor's 300ms settle
		// advance, which exceeds formatDebounce (150ms) when a frame is pending.
		deadline := time.Now().Add(5 * time.Second)
		for r.loadingKey.Peek() || r.info.Peek().Type != "string" {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for doc to load")
			}
			if tt.FrameRequested() {
				tt.Frame()
			} else {
				time.Sleep(time.Millisecond)
			}
		}
		tt.Frame()

		// Before 150ms debounce: zero PrettyValue calls and no Format JSON button.
		if calls != 0 {
			t.Fatalf("PrettyValue ran synchronously on load: calls=%d", calls)
		}
		if tt.HasText("Format JSON") {
			t.Fatalf("Format JSON shown before debounce")
		}

		// Rapid keystrokes reset the debounce without synchronous parsing.
		r.editValue.Set(`{"a":2}`)
		tt.Frame()
		tt.Advance(80 * time.Millisecond)
		tt.Frame()
		r.editValue.Set(`{"a":3}`)
		tt.Frame()
		if calls != 0 {
			t.Fatalf("PrettyValue ran during rapid edits: calls=%d", calls)
		}

		// After 150ms idle, PrettyValue runs once and caches the result.
		tt.Advance(formatDebounce + 20*time.Millisecond)
		tt.Frame()
		if calls != 1 {
			t.Fatalf("after debounce: calls=%d, want 1", calls)
		}
		if !tt.HasText("Format JSON") {
			t.Fatalf("Format JSON did not appear after debounce: %q", tt.Texts())
		}

		// Clicking Format JSON reuses cached pretty text with zero reparse.
		if err := tt.Click("Format JSON"); err != nil {
			t.Fatalf("click Format JSON: %v", err)
		}
		tt.Frame()
		wantPretty := "{\n  \"a\": 3\n}"
		if got := r.editValue.Peek(); got != wantPretty {
			t.Fatalf("formatted value = %q, want %q", got, wantPretty)
		}
		tt.Advance(formatDebounce + 20*time.Millisecond)
		tt.Frame()
		if calls != 1 {
			t.Fatalf("Format JSON click reparsed: calls=%d, want 1", calls)
		}

		// Non-JSON text bypasses PrettyValue completely via prefix guard.
		r.editValue.Set("plain text value")
		tt.Frame()
		tt.Advance(formatDebounce + 20*time.Millisecond)
		tt.Frame()
		if calls != 1 || tt.HasText("Format JSON") {
			t.Fatalf("non-JSON triggered PrettyValue or button: calls=%d texts=%q", calls, tt.Texts())
		}

		// Flipping ReadOnly reactively hides write controls via TrackConn.
		cn.Config.ReadOnly = true
		cn.OnChange()
		tt.Frame()
		if _, ok := tt.AccessNamed("Rename"); ok {
			t.Fatalf("Rename still shown after ReadOnly=true")
		}
		if tt.HasText("Set TTL") {
			t.Fatalf("Set TTL still shown after ReadOnly=true")
		}
	})

	t.Run("delayed spinners, Production badge, RunsOn, and EnvModal", func(t *testing.T) {
		f := newFakeRedis(t, stringKey("k", "v", -1))
		_, tt, _, r := openFake(t, f, db.Production)
		tt.Frame()

		if !tt.HasExactText("PROD") {
			t.Fatalf("Production toolbar missing compact PROD badge: %q", tt.Texts())
		}
		if _, ok := tt.AccessNamed("Runs on Cache, Production"); !ok {
			t.Fatalf("console missing RunsOn Production badge: %q", tt.Texts())
		}

		// Empty key value panel uses EmptyState before selection.
		if !tt.HasText("Choose a key") {
			t.Fatalf("missing empty state: %q", tt.Texts())
		}

		// Blank key loading state shows DelayedSpinner only after ShowAfter.
		r.selected.Set("slow")
		r.info.Set(db.KeyInfo{})
		r.loadingKey.Set(true)
		tt.Frame()
		if _, ok := tt.AccessNamed("Loading key"); ok {
			t.Fatal("key loading spinner appeared before ShowAfter")
		}
		tt.Advance(widgets.ShowAfter + 50*time.Millisecond)
		tt.Frame()
		if _, ok := tt.AccessNamed("Loading key"); !ok {
			t.Fatal("key loading spinner did not appear after ShowAfter")
		}
		r.loadingKey.Set(false)

		// New Key and Bulk modals show EnvBand on Production.
		r.newKey.Set(newNewKeyForm())
		tt.Frame()
		if !tt.HasText("Cache · Production") {
			t.Fatalf("New Key modal missing EnvBand: %q", tt.Texts())
		}
		r.newKey.Set(nil)
		tt.Frame()

		r.openBulk(bulkDelete)
		tt.Frame()
		if !tt.HasText("Cache · Production") {
			t.Fatalf("Bulk delete modal missing EnvBand: %q", tt.Texts())
		}
		r.bulk.Set(nil)
		tt.Frame()

		// Vector detail loading state shows DelayedSpinner only after ShowAfter.
		r.selected.Set("vecs")
		r.info.Set(db.KeyInfo{Type: "vectorset", Length: 1})
		r.fields.Set([]db.Field{{Name: "item1", Value: `{"a":1}`}})
		r.vector.element.Set("item1")
		r.vector.loading.Set(true)
		r.fieldRow.Set(0)
		tt.Frame()
		if _, ok := tt.AccessNamed("Loading vector"); ok {
			t.Fatal("vector loading spinner appeared before ShowAfter")
		}
		tt.Advance(widgets.ShowAfter + 50*time.Millisecond)
		tt.Frame()
		if _, ok := tt.AccessNamed("Loading vector"); !ok {
			t.Fatal("vector loading spinner did not appear after ShowAfter")
		}
		r.vector.loading.Set(false)
		tt.Frame()
	})
}
