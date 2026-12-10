package settings

import "testing"

func TestGroupDigits(t *testing.T) {
	for in, want := range map[string]string{
		"0":          "0",
		"999":        "999",
		"1000":       "1,000",
		"1234567":    "1,234,567",
		"-1234":      "-1,234",
		"-12":        "-12",
		"12345.678":  "12,345.678",
		"1.5e+10":    "1.5e+10",
		"12345e3":    "12345e3",
		"1000000000": "1,000,000,000",
	} {
		if got := GroupDigits(in); got != want {
			t.Errorf("GroupDigits(%q) = %q, want %q", in, got, want)
		}
	}
}
