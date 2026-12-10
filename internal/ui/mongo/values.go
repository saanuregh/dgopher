package mongo

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"dgopher/internal/mongosh"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// Cells and types, for the grid.

// missing is a field a document does not have, as its cell shows it.
const missing = ""

// cellValue is a field's value as the grid shows it: scalars as values
// the grid formats, an object as its keys, an array as its length.
func cellValue(v bson.RawValue) any {
	switch v.Type {
	case 0:
		return missing
	case bson.TypeEmbeddedDocument:
		els, _ := v.Document().Elements()
		keys := make([]string, 0, 4)
		for i, e := range els {
			if i == 3 {
				keys = append(keys, "…")
				break
			}
			keys = append(keys, e.Key())
		}
		if len(keys) == 0 {
			return "{ }"
		}
		return "{ " + strings.Join(keys, ", ") + " }"
	case bson.TypeArray:
		vals, _ := v.Array().Values()
		return fmt.Sprintf("[ %d ]", len(vals))
	case bson.TypeString:
		return v.StringValue()
	case bson.TypeDouble:
		return v.Double()
	case bson.TypeInt32:
		return int64(v.Int32())
	case bson.TypeInt64:
		return v.Int64()
	case bson.TypeDecimal128:
		return v.Decimal128().String()
	case bson.TypeBoolean:
		return v.Boolean()
	case bson.TypeNull, bson.TypeUndefined:
		return nil
	case bson.TypeObjectID:
		return v.ObjectID().Hex()
	case bson.TypeDateTime:
		return v.Time().UTC()
	}
	return mongosh.FormatValue(v)
}

// typeName is a value's type as the column headers and the tree name it.
func typeName(t bson.Type) string {
	switch t {
	case bson.TypeDouble:
		return "double"
	case bson.TypeString:
		return "string"
	case bson.TypeEmbeddedDocument:
		return "object"
	case bson.TypeArray:
		return "array"
	case bson.TypeBinary:
		return "binary"
	case bson.TypeObjectID:
		return "ObjectId"
	case bson.TypeBoolean:
		return "bool"
	case bson.TypeDateTime:
		return "date"
	case bson.TypeNull, bson.TypeUndefined:
		return "null"
	case bson.TypeRegex:
		return "regex"
	case bson.TypeInt32:
		return "int"
	case bson.TypeInt64:
		return "long"
	case bson.TypeDecimal128:
		return "decimal"
	case bson.TypeTimestamp:
		return "timestamp"
	}
	return t.String()
}

// column is a top-level field of the documents shown.
type column struct {
	name string
	// typ is the type of its values: "number" when they are numbers of
	// several types, as MongoDB's $type names them, "mixed" when they
	// differ otherwise; null values and documents without the field do
	// not count.
	typ string
}

// columnsOf are the top-level fields of docs, _id first and the others
// in the order they first appear.
func columnsOf(docs []bson.Raw) []column {
	var cols []column
	at := map[string]int{}
	add := func(name string, t bson.Type) {
		i, ok := at[name]
		if !ok {
			i = len(cols)
			at[name] = i
			cols = append(cols, column{name: name})
		}
		if t == 0 || t == bson.TypeNull || t == bson.TypeUndefined {
			return
		}
		switch tn := typeName(t); {
		case cols[i].typ == "" || cols[i].typ == tn:
			cols[i].typ = tn
		case numericTypes[tn] && (numericTypes[cols[i].typ] || cols[i].typ == "number"):
			cols[i].typ = "number"
		default:
			cols[i].typ = "mixed"
		}
	}
	add("_id", 0)
	for _, d := range docs {
		els, _ := d.Elements()
		for _, e := range els {
			add(e.Key(), e.Value().Type)
		}
	}
	if !hasField(docs, "_id") {
		cols = cols[1:]
	}
	for i := range cols {
		if cols[i].typ == "" {
			cols[i].typ = "null"
		}
	}
	return cols
}

var numericTypes = map[string]bool{"int": true, "long": true, "double": true, "decimal": true}

func hasField(docs []bson.Raw, name string) bool {
	for _, d := range docs {
		if _, err := d.LookupErr(name); err == nil {
			return true
		}
	}
	return false
}

// Values typed.

// parseValue reads one value written as the console writes it; "" is
// nil, no value.
func parseValue(text string) (mongosh.Value, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	// The value is read as the argument of a statement, on its own lines,
	// so that an error's column is the value's; its line is one less.
	op, err := mongosh.Parse("db.c.find(\n" + text + "\n)")
	if err != nil {
		return nil, valueError(err)
	}
	if op.Collection != "c" || op.Method != "find" || op.Database != "" || len(op.Args) != 1 || len(op.Chain) > 0 {
		return nil, errors.New("expected one value")
	}
	return op.Args[0], nil
}

var position = regexp.MustCompile(`^(\d+):(\d+): `)

// valueError is the parser's error about a value parseValue wrapped,
// its line as the value's own.
func valueError(err error) error {
	m := position.FindStringSubmatch(err.Error())
	if m == nil {
		return err
	}
	line, _ := strconv.Atoi(m[1])
	rest := err.Error()[len(m[0]):]
	if line <= 1 {
		return errors.New(rest)
	}
	return fmt.Errorf("%d:%s: %s", line-1, m[2], rest)
}

// parseDocument reads a document, what naming it in the error.
func parseDocument(text, what string) (bson.D, error) {
	v, err := parseValue(text)
	if err != nil || v == nil {
		return nil, err
	}
	d, ok := v.(bson.D)
	if !ok {
		return nil, fmt.Errorf("%s is not a document: write it in braces, as { name: 1 }", what)
	}
	return d, nil
}

// rawOf is a document as BSON.
func rawOf(d bson.D) (bson.Raw, error) {
	b, err := bson.Marshal(d)
	return bson.Raw(b), err
}

// elementsOf are a document's fields, keys and values, in order.
func elementsOf(d bson.Raw) bson.D {
	els, _ := d.Elements()
	out := make(bson.D, len(els))
	for i, e := range els {
		out[i] = bson.E{Key: e.Key(), Value: e.Value()}
	}
	return out
}

// fieldOf is a document's field.
func fieldOf(d bson.D, key string) (any, bool) {
	for _, e := range d {
		if e.Key == key {
			return e.Value, true
		}
	}
	return nil, false
}

// sameValue reports whether two values are the same BSON.
func sameValue(a, b bson.RawValue) bool {
	return a.Type == b.Type && bytes.Equal(a.Value, b.Value)
}
