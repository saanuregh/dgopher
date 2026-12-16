package widgets

import (
	"regexp"
	"strings"
	"testing"

	"dgopher/internal/testutil/sourcetree"
)

// A tinted fill takes its strength by name (tints.go): a notice reads as
// strongly in one view as in another. Stronger fills, as a chart's or a
// plan's bars, are drawings, not tints.
func TestTintsAreNamed(t *testing.T) {
	raw := regexp.MustCompile(`Background\((?:func\(\)[^{]*\{[^}]*)?[^()]*(Danger|Warning|Success|Accent|col)\.Alpha\(0\.[0-2][0-9]*\)\)`)
	sourcetree.Lines(t, func(rel string, n int, line string) {
		if rel != "ui/widgets/tints.go" && raw.MatchString(line) {
			t.Errorf("%s:%d: a tint's strength as a number: %s", rel, n, strings.TrimSpace(line))
		}
	})
}

// A bar, which is a row with a rule under or over it, takes its padding
// by name (sizes.go): a toolbar's, a bar's, a section's or a status
// line's. Two bars pad their sides unevenly for what they hold, and are
// named here.
func TestBarsUseNamedPaddings(t *testing.T) {
	raw := regexp.MustCompile(`Padding\([0-9][0-9, ]*\).*BorderWidth\((0, 0, 1, 0|1, 0, 0, 0)\)|BorderWidth\((0, 0, 1, 0|1, 0, 0, 0)\).*Padding\([0-9][0-9, ]*\)`)
	uneven := map[string]bool{
		"ui/query/messages.go": true, // the Output's headline: flush with the log under it
		"ui/chat/view.go":      true, // the chat's composer: more room under its buttons
	}
	found := map[string]int{}
	sourcetree.Lines(t, func(rel string, n int, line string) {
		if !raw.MatchString(line) {
			return
		}
		if found[rel]++; !uneven[rel] || found[rel] > 1 {
			t.Errorf("%s:%d: a bar's padding as numbers: %s", rel, n, strings.TrimSpace(line))
		}
	})
	for rel, ok := range uneven {
		if !ok {
			t.Errorf("%s is listed in uneven with false: drop it", rel)
		} else if found[rel] == 0 {
			t.Errorf("%s is listed in uneven but has no matching bar: drop it", rel)
		}
	}
}

// A button drawn by hand is one the shared widgets do not cover, as a
// tab, a card or a chart's bar: each file's are counted here, so that a
// new one is either built from a widget (IconButton, RowButton, Pill,
// StatusButton, SmallIconButton) or added on purpose.
func TestHandBuiltButtonsAreCounted(t *testing.T) {
	want := map[string]int{
		"app/connform_options.go":   1, // the Options heading, which opens its section
		"app/connform_sections.go":  1, // the swatch of a color of the user's own, which opens a picker
		"app/startpage.go":          2, // a start page's cards
		"app/statusbar.go":          2, // the status bar's chips
		"app/tabbar.go":             2, // a tab, its close button
		"app/navfoot.go":            1, // the sidebar's foot's chip of the memory used, an icon before its figure
		"app/titlebar.go":           1, // a window button
		"app/txsafety.go":           1, // the title bar's chip of open transactions
		"ui/chat/input.go":          2, // a reply's buttons, Send
		"ui/chat/view.go":           4, // a suggestion, a reply's parts
		"ui/dataview/jsontree.go":   2, // a JSON tree's fold and key
		"ui/query/notebook_view.go": 1, // a Markdown cell, pressed to edit it
		"ui/query/plan.go":          3, // a plan's advice, step and flame bar
	}
	got := map[string]int{}
	sourcetree.Lines(t, func(rel string, _ int, line string) {
		if !strings.HasPrefix(rel, "ui/widgets/") {
			got[rel] += strings.Count(line, "ui.ButtonBase(")
		}
	})
	for rel, n := range got {
		if n != want[rel] {
			t.Errorf("%s builds %d buttons by hand, %d are counted", rel, n, want[rel])
		}
	}
	for rel, n := range want {
		if n <= 0 {
			t.Errorf("%s has non-positive count %d in want: drop it", rel, n)
			continue
		}
		if _, ok := got[rel]; !ok {
			t.Errorf("%s is in want (%d) but not found under internal/: drop it", rel, n)
		}
	}
}
