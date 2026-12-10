package db

import (
	"math/big"
	"testing"
)

func TestFloat(t *testing.T) {
	type myInt int16
	cases := []struct {
		name string
		in   any
		want float64
		ok   bool
	}{
		{"int", 3, 3, true},
		{"int8", int8(-4), -4, true},
		{"int16", int16(5), 5, true},
		{"int32", int32(6), 6, true},
		{"int64", int64(7), 7, true},
		{"uint", uint(8), 8, true},
		{"uint8", uint8(9), 9, true},
		{"uint16", uint16(10), 10, true},
		{"uint32", uint32(11), 11, true},
		{"uint64", uint64(12), 12, true},
		{"named int", myInt(13), 13, true},
		{"float32", float32(1.5), 1.5, true},
		{"float64", 2.25, 2.25, true},
		{"big int", big.NewInt(1 << 40), 1 << 40, true},
		{"numeric text", "3.5", 3.5, true},
		{"text with spaces", " 3.5", 0, false},
		{"text", "abc", 0, false},
		{"bool", true, 0, false},
		{"bytes", []byte("1"), 0, false},
		{"nil", nil, 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := Float(c.in)
			if ok != c.ok || (ok && got != c.want) {
				t.Fatalf("Float(%#v) = %v, %v; want %v, %v", c.in, got, ok, c.want, c.ok)
			}
		})
	}
}
