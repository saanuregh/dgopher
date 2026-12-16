package widgets

import (
	"path"
	"regexp"
	"strconv"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"dgopher/internal/testutil/sourcetree"
)

// Text with no size of its own is the body's on every system, in the light
// look and the dark one: the toolkit's own differs from one system to the
// next.
func TestUnsizedTextIsThirteen(t *testing.T) {
	ui.TakeTurn(t)
	for _, dark := range []bool{false, true} {
		tt := ui.NewTester(func() {
			ApplyTheme("")
			ui.Column().Children(func() {
				ui.Text("unsized")
				ui.Text("sized").Style(s.FontSize(TextBody))
				ui.Button("pressed")
			})
		}, 300, 200)
		tt.SetDark(dark)
		tt.Frame()
		unsized, okU := tt.Find("unsized")
		sized, okS := tt.Find("sized")
		if !okU || !okS || unsized.H != sized.H {
			t.Errorf("dark %v: unsized text is %v high, text of the body's size %v", dark, unsized.H, sized.H)
		}
		tt.Close()
	}
}

// A size written as a number is one the scale does not know: text, icons
// and corners take theirs by name (sizes.go), so that the same kind of
// thing is the same size everywhere. Radii up to 3 shape small dots and
// bars.
func TestSizesAreNamed(t *testing.T) {
	fontSize := regexp.MustCompile(`FontSize\(\s*[0-9]`)
	radius := regexp.MustCompile(`\bRadius\(\s*([0-9.]+)\s*\)`)
	sourcetree.Lines(t, func(rel string, n int, line string) {
		if path.Base(rel) == "sizes.go" {
			return
		}
		if fontSize.MatchString(line) {
			t.Errorf("%s:%d: a font size as a number: %s", rel, n, strings.TrimSpace(line))
		}
		for _, m := range radius.FindAllStringSubmatch(line, -1) {
			if r, _ := strconv.ParseFloat(m[1], 64); r > 3 {
				t.Errorf("%s:%d: a corner as a number: %s", rel, n, strings.TrimSpace(line))
			}
		}
	})
}
