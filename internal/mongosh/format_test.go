package mongosh

import (
	"bytes"
	"math"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func rawDoc(t *testing.T, d bson.D) bson.Raw {
	t.Helper()
	raw, err := bson.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// rawValue is v as BSON.
func rawValue(t *testing.T, v any) bson.RawValue {
	t.Helper()
	if v == nil {
		return bson.RawValue{Type: bson.TypeNull}
	}
	typ, data, err := bson.MarshalValue(v)
	if err != nil {
		t.Fatal(err)
	}
	return bson.RawValue{Type: typ, Value: data}
}

func TestFormatValue(t *testing.T) {
	id, _ := bson.ObjectIDFromHex("6745ef3c1a2b3c4d5e6f77b2")
	dec, _ := bson.ParseDecimal128("1204.90")
	for _, c := range []struct {
		name string
		v    any
		want string
	}{
		{"string", `Ada "the first" <Lovelace>`, `"Ada \"the first\" <Lovelace>"`},
		{"int", int32(7), "7"},
		{"long", int64(7), "NumberLong(7)"},
		{"whole double", 259.0, "259.0"},
		{"double", 412.5, "412.5"},
		{"big double", 1e300, "1e+300"},
		{"NaN", math.NaN(), "NaN"},
		{"infinity", math.Inf(1), "Infinity"},
		{"minus infinity", math.Inf(-1), "-Infinity"},
		{"decimal", dec, `NumberDecimal("1204.90")`},
		{"bool", true, "true"},
		{"null", nil, "null"},
		{"undefined", bson.Undefined{}, "undefined"},
		{"ObjectId", id, `ObjectId("6745ef3c1a2b3c4d5e6f77b2")`},
		{"date", bson.NewDateTimeFromTime(time.Date(2026, 11, 26, 18, 2, 11, 345e6, time.UTC)), `ISODate("2026-11-26T18:02:11.345Z")`},
		{"timestamp", bson.Timestamp{T: 1700000000, I: 3}, "Timestamp({ t: 1700000000, i: 3 })"},
		{"UUID", bson.Binary{Subtype: 4, Data: []byte("0123456789abcdef")}, `UUID("30313233-3435-3637-3839-616263646566")`},
		{"binary", bson.Binary{Subtype: 0, Data: []byte{1, 2, 3}}, `BinData(0, "AQID")`},
		{"regex", bson.Regex{Pattern: "^ab+c", Options: "i"}, "/^ab+c/i"},
		{"regex with a slash", bson.Regex{Pattern: "a/b"}, `{"$regularExpression":{"pattern":"a/b","options":""}}`},
		{"MinKey", bson.MinKey{}, "MinKey()"},
		{"MaxKey", bson.MaxKey{}, "MaxKey()"},
		{"JavaScript", bson.JavaScript("x"), `{"$code":"x"}`},
		{"empty array", bson.A{}, "[]"},
		{"empty document", bson.D{}, "{}"},
		{"document", bson.D{{Key: "a b", Value: bson.A{int32(1), "x", bson.D{}}}, {Key: "$k_1", Value: "<&>"}}, `{ "a b": [ 1, "x", {} ], $k_1: "<&>" }`},
	} {
		if got := FormatValue(rawValue(t, c.v)); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
	if got := Format(bson.D{{Key: "n", Value: int32(-1)}}); got != "{ n: -1 }" {
		t.Errorf("Format: %s", got)
	}
	if got := Format(make(chan int)); got == "" {
		t.Error("Format of a value BSON cannot hold is empty")
	}
}

func TestFormatDocumentLines(t *testing.T) {
	raw := rawDoc(t, bson.D{{Key: "a", Value: int32(1)}, {Key: "customer", Value: bson.D{{Key: "name", Value: "Ada"}}},
		{Key: "long", Value: strings.Repeat("x", 80)}})
	want := "{\n  a: 1,\n  customer: { name: \"Ada\" },\n  long: \"" + strings.Repeat("x", 80) + "\"\n}"
	if got := FormatDocument(raw); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestQuoteAndIdentifier(t *testing.T) {
	if got := Quote("a\"<b>\n"); got != `"a\"<b>\n"` {
		t.Errorf("Quote: %s", got)
	}
	for name, want := range map[string]bool{"orders": true, "_a$1": true, "1a": false, "a b": false, "": false} {
		if got := IsIdentifier(name); got != want {
			t.Errorf("IsIdentifier(%q) = %v", name, got)
		}
	}
}

// What the console's syntax shows of a value parses back as the same
// BSON, so that a document edited as text keeps the types of its fields.
func TestFormatParsesBack(t *testing.T) {
	id, _ := bson.ObjectIDFromHex("6745ef3c1a2b3c4d5e6f77b2")
	dec, _ := bson.ParseDecimal128("1204.90")
	doc := bson.D{
		{Key: "_id", Value: id},
		{Key: "name", Value: `Ada "the first" <Lovelace>`},
		{Key: "int", Value: int32(7)},
		{Key: "long", Value: int64(7)},
		{Key: "whole", Value: 259.0},
		{Key: "frac", Value: 412.5},
		{Key: "big", Value: 1e300},
		{Key: "inf", Value: math.Inf(-1)},
		{Key: "dec", Value: dec},
		{Key: "yes", Value: true},
		{Key: "none", Value: nil},
		{Key: "at", Value: bson.NewDateTimeFromTime(time.Date(2026, 11, 26, 18, 2, 11, 345e6, time.UTC))},
		{Key: "ts", Value: bson.Timestamp{T: 1700000000, I: 3}},
		{Key: "uuid", Value: bson.Binary{Subtype: 4, Data: []byte("0123456789abcdef")}},
		{Key: "bin", Value: bson.Binary{Subtype: 0, Data: []byte{1, 2, 3}}},
		{Key: "re", Value: bson.Regex{Pattern: "^ab+c", Options: "i"}},
		{Key: "slash", Value: bson.Regex{Pattern: "a/b", Options: ""}},
		{Key: "min", Value: bson.MinKey{}},
		{Key: "max", Value: bson.MaxKey{}},
		{Key: "nested", Value: bson.D{{Key: "a b", Value: bson.A{int32(1), "x", bson.D{}}}}},
		{Key: "empty", Value: bson.A{}},
	}
	raw := rawDoc(t, doc)
	for _, text := range []string{FormatDocument(raw), FormatValue(bson.RawValue{Type: bson.TypeEmbeddedDocument, Value: raw})} {
		op, err := Parse("db.c.find(" + text + ")")
		if err != nil {
			t.Fatalf("%s\ndoes not parse: %v", text, err)
		}
		back, err := bson.Marshal(op.Args[0])
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(back, raw) {
			t.Errorf("%s\nparsed back as %s", text, FormatValue(bson.RawValue{Type: bson.TypeEmbeddedDocument, Value: back}))
		}
	}
}
