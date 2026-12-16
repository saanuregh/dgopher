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
		draw func()
		want string
	}{
		{"form error", func() { FormError("The name is taken.") }, "The name is taken."},
		{"event time", func() { EventTime(at) }, "14:03:07.045"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ui.TakeTurn(t)
			tt := ui.NewTester(func() {
				ApplyTheme("")
				tc.draw()
			}, 400, 200)
			defer tt.Close()
			tt.Frame()
			if !tt.HasText(tc.want) {
				t.Fatalf("shown %q, want %q", tt.Texts(), tc.want)
			}
		})
	}
}
