package widgets

import (
	"regexp"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var linkPattern = regexp.MustCompile(`https?://[^\s<>"']+`)

// FirstLink is the first http or https link of text, as one a server
// sent, without the punctuation that ends its sentence; "" for none.
func FirstLink(text string) string {
	return strings.TrimRight(linkPattern.FindString(text), ".,;:)")
}

// ServerLink shows url, a link others wrote, as a server's message, as a
// link that opens in the browser only when clicked or activated, and only
// when it is safe to open there (ui.SafeToOpen).
func ServerLink(url string) ui.Element {
	c := ui.Current()
	return ui.Link(url, "").Style(s.FontSize(TextSmall)).Tooltip("Open in the browser").OnClick(func() {
		if ui.SafeToOpen(url) {
			c.OpenURL(url)
		}
	})
}
