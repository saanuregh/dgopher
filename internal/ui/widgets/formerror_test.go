package widgets

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestFormErrorAndEventTime(t *testing.T) {
	at := time.Date(2026, 12, 9, 14, 3, 7, 45e6, time.UTC)
	cases := []struct {
		name string
		draw func(c *ui.Context)
		want string
	}{
		{"form error", func(c *ui.Context) { FormError(c, "The name is taken.") }, "The name is taken."},
		{"event time", func(c *ui.Context) { EventTime(c, at) }, "14:03:07.045"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tt := ui.NewTester(func(c *ui.Context) {
				ApplyTheme(c, "")
				tc.draw(c)
			}, 400, 200)
			tt.Frame()
			if !tt.HasText(tc.want) {
				t.Fatalf("shown %q, want %q", tt.Texts(), tc.want)
			}
		})
	}
}
