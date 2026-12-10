package lists

import (
	"slices"
	"testing"
)

func TestUniqueNames(t *testing.T) {
	cases := []struct {
		name     string
		in       []string
		foldCase bool
		want     []string
	}{
		{"none repeated", []string{"a", "b"}, false, []string{"a", "b"}},
		{"repeated", []string{"a", "a", "a"}, false, []string{"a", "a_2", "a_3"}},
		{"case differs, exact", []string{"A", "a"}, false, []string{"A", "a"}},
		{"case differs, folded", []string{"A", "a"}, true, []string{"A", "a_2"}},
		{"suffix taken", []string{"a", "a_2", "a"}, false, []string{"a", "a_2", "a_3"}},
		{"empty", nil, false, []string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := UniqueNames(c.in, c.foldCase); !slices.Equal(got, c.want) {
				t.Fatalf("UniqueNames(%q, %v) = %q, want %q", c.in, c.foldCase, got, c.want)
			}
		})
	}
}
