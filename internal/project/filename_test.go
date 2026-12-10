package project

import (
	"errors"
	"testing"
)

func TestCleanFileName(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr error
	}{
		{"  report.sql ", "report.sql", nil},
		{"billing", "billing", nil},
		{"", "", ErrNoFileName},
		{"   ", "", ErrNoFileName},
		{".", "", ErrNoFileName},
		{"..", "", ErrNoFileName},
		{"a/b", "", ErrFileNameCharacter},
		{`a\b`, "", ErrFileNameCharacter},
		{"bil?ling", "", ErrFileNameCharacter},
		{"a:b", "", ErrFileNameCharacter},
		{`a"b`, "", ErrFileNameCharacter},
		{"a<b>", "", ErrFileNameCharacter},
		{"a|b", "", ErrFileNameCharacter},
		{"a*b", "", ErrFileNameCharacter},
	}
	for _, tc := range cases {
		got, err := CleanFileName(tc.in)
		if got != tc.want || !errors.Is(err, tc.wantErr) {
			t.Errorf("CleanFileName(%q) = %q, %v; want %q, %v", tc.in, got, err, tc.want, tc.wantErr)
		}
	}
}
