package dataview

import (
	"testing"

	"dgopher/internal/db"
)

func TestColumnIsNumeric(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		typ         string
		values      []any
		numericText bool
		want        bool
	}{
		{"numeric type", "integer", []any{"x"}, false, true},
		{"numeric type, chart", "integer", nil, true, true},
		{"text type of digits, grid", "text", []any{"1", "2"}, false, false},
		{"text type of digits, chart", "text", []any{"1", "2"}, true, true},
		{"text type of words, chart", "text", []any{"1", "a"}, true, false},
		{"untyped number, grid", "", []any{nil, int64(4), "a"}, false, true},
		{"untyped digits, grid", "", []any{"4"}, false, false},
		{"untyped mixed, chart", "", []any{int64(4), "a"}, true, false},
		{"untyped numbers, chart", "", []any{nil, int64(4), 2.5}, true, true},
		{"only nulls, grid", "", []any{nil}, false, false},
		{"only nulls, chart", "", []any{nil}, true, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src := &Source{Cols: []db.ColumnInfo{{Name: "a", Type: c.typ}}}
			for _, v := range c.values {
				src.Rows = append(src.Rows, []any{v})
			}
			if got := columnIsNumeric(src, 0, c.numericText); got != c.want {
				t.Fatalf("columnIsNumeric = %v, want %v", got, c.want)
			}
		})
	}
}
