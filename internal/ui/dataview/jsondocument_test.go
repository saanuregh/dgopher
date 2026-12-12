package dataview

import "testing"

func TestIsJSONDocument(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]bool{
		`{"a":1}`:     true,
		`  [1, 2]  `:  true,
		"\n{}\n":      true,
		`[`:           false,
		`{"a":`:       false,
		`5`:           false,
		`"text"`:      false,
		``:            false,
		`not json`:    false,
		`[1] trailer`: false,
	} {
		if got := isJSONDocument(in); got != want {
			t.Errorf("isJSONDocument(%q) = %v, want %v", in, got, want)
		}
	}
}
