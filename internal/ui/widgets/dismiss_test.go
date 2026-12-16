package widgets_test

import (
	"testing"

	"dgopher/internal/testutil"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// form is a dialog with one input, and work that may run.
type form struct {
	open    *ui.Signal[bool]
	name    string
	running bool
	dismiss widgets.DismissGuard
}

func (f *form) view() {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill))
	ui.Dialog(f.open, func(ui.Element) { ui.Text("The form") })
	f.dismiss.Keep(f.open, func() any { return f.name }, func() bool { return f.running })
}

func openForm(t *testing.T) (*form, *ui.Tester) {
	t.Helper()
	f := &form{open: ui.NewSignal(true)}
	tt := testutil.NewTester(t, f.view, 600, 400)
	tt.Frame()
	return f, tt
}

// Escape or a click outside closes a dialog left as it opened.
func TestDismissGuardUntouchedCloses(t *testing.T) {
	f, tt := openForm(t)
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if f.open.Peek() {
		t.Fatal("an untouched dialog stayed open")
	}
	// Opened again, it compares with what it opens with now.
	f.name = "reopened"
	f.open.Set(true)
	tt.Frame()
	f.name = "typed, then taken back"
	tt.Frame()
	f.name = "reopened"
	tt.ClickAt(ui.Point{X: 5, Y: 5})
	tt.Frame()
	if f.open.Peek() {
		t.Fatal("a dialog changed back stayed open")
	}
}

// An edited dialog asks before its edits go; keeping them keeps it open.
func TestDismissGuardEditedAsks(t *testing.T) {
	f, tt := openForm(t)
	f.name = "orders"
	tt.Frame()
	tt.ClickAt(ui.Point{X: 5, Y: 5})
	tt.Frame()
	if !f.open.Peek() || !tt.HasText("Discard your changes?") {
		t.Fatalf("closed without asking: open %v, %q", f.open.Peek(), tt.Texts())
	}
	if err := tt.Click("Keep Editing"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !f.open.Peek() || tt.HasText("Discard your changes?") {
		t.Fatalf("keep editing: open %v, %q", f.open.Peek(), tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Key(0, ui.KeyEscape) // on the question: keep editing
	tt.Frame()
	if !f.open.Peek() || tt.HasText("Discard your changes?") {
		t.Fatalf("Escape on the question: open %v, %q", f.open.Peek(), tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if err := tt.Click("Discard"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if f.open.Peek() {
		t.Fatal("discarded, still open")
	}
}

// A dialog whose work runs stays open, without asking.
func TestDismissGuardRunningStays(t *testing.T) {
	f, tt := openForm(t)
	f.running = true
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.ClickAt(ui.Point{X: 5, Y: 5})
	tt.Frame()
	if !f.open.Peek() || tt.HasText("Discard your changes?") {
		t.Fatalf("running: open %v, %q", f.open.Peek(), tt.Texts())
	}
	f.running = false
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if f.open.Peek() {
		t.Fatal("done, still open")
	}
}

// What the dialog's work ran on is no edit to discard.
func TestDismissGuardUsed(t *testing.T) {
	f, tt := openForm(t)
	f.name = "orders"
	tt.Frame()
	f.dismiss.Used() // as a run starts
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if f.open.Peek() {
		t.Fatalf("asked about what ran: %q", tt.Texts())
	}
}

// A slice changed in place is an edit.
func TestDismissGuardInPlace(t *testing.T) {
	f := &struct {
		open    *ui.Signal[bool]
		tags    []string
		dismiss widgets.DismissGuard
	}{open: ui.NewSignal(true), tags: []string{"a"}}
	tt := testutil.NewTester(t, func() {
		ui.Dialog(f.open, func(ui.Element) { ui.Text("Tags") })
		f.dismiss.Keep(f.open, func() any { return f.tags }, nil)
	}, 600, 400)
	tt.Frame()
	f.tags[0] = "b"
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if !f.open.Peek() || !tt.HasText("Discard your changes?") {
		t.Fatal("an edit in place went unseen")
	}
}
