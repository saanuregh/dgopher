package sqltext

import (
	"reflect"
	"testing"
)

func TestSQLTextParamsBoundedAndTypedValidation(t *testing.T) {
	t.Parallel()
	type p struct {
		Name string
		Kind ParamKind
	}
	tests := []struct {
		name string
		d    Dialect
		src  string
		want []p
	}{
		{"single-quoted close", Postgres, "SELECT ${unclosed, 'a } b', :id", []p{{"id", ParamNamed}}},
		{"double-quoted close", Postgres, `SELECT ${unclosed, "a } b", :id`, []p{{"id", ParamNamed}}},
		{"backtick-quoted close", MySQL, "SELECT ${unclosed, `a } b`, :id", []p{{"id", ParamNamed}}},
		{"backtick in generic", Generic, "SELECT ${unclosed, `a } b`, :id", []p{{"id", ParamNamed}}},
		{"line comment close", Postgres, "SELECT ${unclosed -- }\nSELECT :id", []p{{"id", ParamNamed}}},
		{"block comment close", Postgres, "SELECT ${unclosed /* } */, :id", []p{{"id", ParamNamed}}},
		{"dollar quote close", Postgres, "SELECT ${unclosed $$ } $$, :id", []p{{"id", ParamNamed}}},
		{"dollar quote in generic", Generic, "SELECT ${unclosed $$ } $$, :id", []p{{"id", ParamNamed}}},
		{"newline boundary", Postgres, "SELECT ${unclosed\nSELECT ${real}", []p{{"real", ParamVar}}},
		{"crlf boundary", Generic, "SELECT ${unclosed\r\nSELECT ${real}", []p{{"real", ParamVar}}},
		{"nested open brace", Postgres, "SELECT ${unclosed ${real}", []p{{"real", ParamVar}}},
		{"semicolon boundary", Postgres, "SELECT ${unclosed; SELECT ${real}", []p{{"real", ParamVar}}},
		{"empty var", Generic, "SELECT ${}", nil},
		{"preserves spaces and dots", Generic, "SELECT ${a.b c}", []p{{"a.b c", ParamVar}}},
		{"preserves unicode", Postgres, "SELECT ${naïve}", []p{{"naïve", ParamVar}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			params := Params(tt.src, tt.d)
			var got []p
			for _, x := range params {
				got = append(got, p{x.Name, x.Kind})
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Params(%q) = %+v, want %+v", tt.src, got, tt.want)
			}
		})
	}
}
