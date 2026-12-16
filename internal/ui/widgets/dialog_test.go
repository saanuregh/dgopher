package widgets

import (
	"path"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"dgopher/internal/testutil/sourcetree"
)

// A dialog's content is as wide as the width it is given, whichever of
// the four, and in a window narrower than that it leaves the window's
// edges their room.
func TestDialogWidths(t *testing.T) {
	ui.TakeTurn(t)
	const window = 1300
	for _, width := range []float32{DialogSmall, DialogMedium, DialogLarge, DialogWide} {
		open := ui.NewSignal(true)
		tt := ui.NewTester(func() {
			ApplyTheme("")
			Modal(open, width, func() {
				ui.Box().Style(s.Width(s.Fill), s.Height(10)).Label("content")
			})
		}, window, 700)
		// Come in: a dialog grows into its place.
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		content, ok := tt.AccessNamed("content")
		if !ok || content.Bounds.W != width {
			t.Errorf("a dialog of %v: its content is %v wide (found %v)", width, content.Bounds.W, ok)
		}
		tt.Resize(500, 700)
		tt.Frame()
		content, _ = tt.AccessNamed("content")
		if left, right := content.Bounds.X, 500-content.Bounds.X-content.Bounds.W; content.Bounds.W >= width || left < 20 || right < 20 {
			t.Errorf("a dialog of %v in a window of 500: content %v wide, %v and %v from its edges", width, content.Bounds.W, left, right)
		}
		tt.Close()
	}
}

// Every dialog's panel is built here, by Dialog, Picker or Prompt: one
// built elsewhere, or the toolkit's own alert, would have a border, a
// corner and a fit to the window of its own.
func TestDialogsShareOneShell(t *testing.T) {
	sourcetree.Lines(t, func(rel string, n int, line string) {
		if path.Dir(rel) != "ui/widgets" && strings.Contains(line, "ui.DialogBase(") {
			t.Errorf("%s:%d: a dialog's panel built outside widgets: %s", rel, n, strings.TrimSpace(line))
		}
		if strings.Contains(line, "ui.AlertDialog(") {
			t.Errorf("%s:%d: the toolkit's alert, in place of Prompt: %s", rel, n, strings.TrimSpace(line))
		}
	})
}
