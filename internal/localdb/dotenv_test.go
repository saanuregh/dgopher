package localdb

import (
	"slices"
	"testing"
)

// A .env file's lines read as Docker Compose and the dotenv libraries
// read them.
func TestDotenvLines(t *testing.T) {
	for _, c := range []struct {
		text string
		want []string
	}{
		{"A=1", []string{"A=1"}},
		{"export B=2", []string{"B=2"}},
		{"# comment\n\n  C = x y # comment", []string{"C=x y"}},
		{"D=a#b", []string{"D=a#b"}},
		{"U=postgres://u:p@h/db?x=1#frag", []string{"U=postgres://u:p@h/db?x=1#frag"}},
		{"E='lit $A \\n' # c", []string{"E=lit $A \\n"}},
		{`A=1` + "\n" + `F="a\nb \"q\" \\ $A ${A}" # c`, []string{"A=1", "F=a\nb \"q\" \\ 1 1"}},
		{"A=1\nG=${A}x$A/$UNSET", []string{"A=1", "G=1x1/"}},
		{"G=$LATER\nLATER=1", []string{"G=", "LATER=1"}},
		{"I=\"multi\nline\"\nJ=2", []string{"J=2"}},
		{"I='multi\nline'\nJ=2", []string{"J=2"}},
		{"K\n=v\nL=", []string{"L="}},
		{"M=a=b", []string{"M=a=b"}},
	} {
		var got []string
		for _, e := range parseDotenv(c.text) {
			got = append(got, e.key+"="+e.value)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%q:\n got %q\nwant %q", c.text, got, c.want)
		}
	}
}

// Interpolation reads $VAR and ${VAR} with Compose's default and
// required forms, and names a required variable that is not set.
func TestInterpolate(t *testing.T) {
	vars := map[string]string{"A": "1", "E": ""}
	lookup := func(k string) (string, bool) { v, ok := vars[k]; return v, ok }
	for _, c := range []struct {
		in, out string
		missing []string
	}{
		{"$A", "1", nil},
		{"x${A}y", "x1y", nil},
		{"$A_B", "", nil},
		{"${B:-d}", "d", nil},
		{"${E:-d}", "d", nil},
		{"${E-d}", "", nil},
		{"${B-d}", "d", nil},
		{"${A:-d}", "1", nil},
		{"${B:?must be set}", "", []string{"B"}},
		{"${E:?must be set}", "", []string{"E"}},
		{"${E?must be set}", "", nil},
		{"$$A", "$A", nil},
		{"a$", "a$", nil},
		{"${A", "${A", nil},
		{"$B", "", nil},
	} {
		out, missing := interpolate(c.in, lookup)
		if out != c.out || !slices.Equal(missing, c.missing) {
			t.Errorf("%q: %q %q, want %q %q", c.in, out, missing, c.out, c.missing)
		}
	}
}
