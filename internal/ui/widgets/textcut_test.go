package widgets

import (
	"testing"
	"time"
)

func TestShortDuration(t *testing.T) {
	for in, want := range map[time.Duration]string{
		30 * time.Second:                        "30s",
		time.Minute:                             "1m",
		90 * time.Second:                        "1m30s",
		time.Hour:                               "1h",
		time.Hour + 30*time.Minute:              "1h30m",
		1500 * time.Millisecond:                 "1.5s",
		2*time.Hour + 5*time.Second:             "2h0m5s",
		time.Hour + time.Minute + 0*time.Second: "1h1m",
	} {
		if got := ShortDuration(in); got != want {
			t.Errorf("ShortDuration(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestCut(t *testing.T) {
	cases := []struct {
		in   string
		n    int
		want string
	}{
		{"short", 12, "short"},
		{"exactly12chr", 12, "exactly12chr"},
		{"thirteen char", 12, "thirteen ch…"},
		{"日本語のテキスト", 4, "日本語…"},
		{"", 3, ""},
	}
	for _, c := range cases {
		if got := Cut(c.in, c.n); got != c.want {
			t.Errorf("Cut(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
}
