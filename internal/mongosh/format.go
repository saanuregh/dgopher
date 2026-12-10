package mongosh

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// Values are shown and written as the console reads them (mongosh's
// syntax, which Parse takes back), so that a document shown can
// be edited and sent again with its types: a long stays NumberLong, a
// whole double keeps its ".0".

// FormatValue is v on one line.
func FormatValue(v bson.RawValue) string {
	var b strings.Builder
	writeValue(&b, v, "", false)
	return b.String()
}

// FormatDocument is a document on several lines, short objects and arrays
// inside it on one.
func FormatDocument(d bson.Raw) string {
	var b strings.Builder
	writeValue(&b, bson.RawValue{Type: bson.TypeEmbeddedDocument, Value: d}, "", true)
	return b.String()
}

// Format is a Go value, as a statement's argument, on one line.
func Format(v any) string {
	t, data, err := bson.MarshalValue(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return FormatValue(bson.RawValue{Type: t, Value: data})
}

// inlineWidth is how long an object or array inside a document may be to
// stay on one line.
const inlineWidth = 72

func writeValue(b *strings.Builder, v bson.RawValue, indent string, pretty bool) {
	switch v.Type {
	case bson.TypeEmbeddedDocument, bson.TypeArray:
		writeNested(b, v, indent, pretty)
	default:
		b.WriteString(scalarText(v))
	}
}

func writeNested(b *strings.Builder, v bson.RawValue, indent string, pretty bool) {
	open, close := "{", "}"
	var keys []string
	var vals []bson.RawValue
	if v.Type == bson.TypeArray {
		open, close = "[", "]"
		vals, _ = v.Array().Values()
	} else {
		els, _ := v.Document().Elements()
		for _, e := range els {
			keys = append(keys, e.Key())
			vals = append(vals, e.Value())
		}
	}
	if len(vals) == 0 {
		b.WriteString(open + close)
		return
	}
	entry := func(b *strings.Builder, i int, indent string, pretty bool) {
		if keys != nil {
			b.WriteString(shellKey(keys[i]) + ": ")
		}
		writeValue(b, vals[i], indent, pretty)
	}
	// One line first: kept when it is short, or when not pretty.
	var line strings.Builder
	line.WriteString(open + " ")
	for i := range vals {
		if i > 0 {
			line.WriteString(", ")
		}
		entry(&line, i, "", false)
	}
	line.WriteString(" " + close)
	if !pretty || indent != "" && len(line.String()) <= inlineWidth && !strings.Contains(line.String(), "\n") {
		b.WriteString(line.String())
		return
	}
	inner := indent + "  "
	b.WriteString(open + "\n")
	for i := range vals {
		b.WriteString(inner)
		entry(b, i, inner, true)
		if i < len(vals)-1 {
			b.WriteString(",")
		}
		b.WriteString("\n")
	}
	b.WriteString(indent + close)
}

var identifier = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)

// IsIdentifier reports whether s is a name the shell writes unquoted.
func IsIdentifier(s string) bool { return identifier.MatchString(s) }

// shellKey is a key unquoted when it is a name, as mongosh writes it.
func shellKey(k string) string {
	if IsIdentifier(k) {
		return k
	}
	return Quote(k)
}

// Quote is a string as JSON writes it, without escaping HTML.
func Quote(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s) // a string always encodes
	return strings.TrimSuffix(b.String(), "\n")
}

// scalarText is a value that is not an object or an array.
func scalarText(v bson.RawValue) string {
	switch v.Type {
	case bson.TypeString:
		return Quote(v.StringValue())
	case bson.TypeDouble:
		return doubleText(v.Double())
	case bson.TypeInt32:
		return strconv.FormatInt(int64(v.Int32()), 10)
	case bson.TypeInt64:
		return "NumberLong(" + strconv.FormatInt(v.Int64(), 10) + ")"
	case bson.TypeDecimal128:
		return `NumberDecimal("` + v.Decimal128().String() + `")`
	case bson.TypeBoolean:
		return strconv.FormatBool(v.Boolean())
	case bson.TypeNull:
		return "null"
	case bson.TypeUndefined:
		return "undefined"
	case bson.TypeObjectID:
		return `ObjectId("` + v.ObjectID().Hex() + `")`
	case bson.TypeDateTime:
		return `ISODate("` + v.Time().UTC().Format("2006-01-02T15:04:05.000Z") + `")`
	case bson.TypeTimestamp:
		t, i := v.Timestamp()
		return fmt.Sprintf("Timestamp({ t: %d, i: %d })", t, i)
	case bson.TypeBinary:
		sub, data := v.Binary()
		if sub == 4 && len(data) == 16 {
			return `UUID("` + uuidText(data) + `")`
		}
		return fmt.Sprintf(`BinData(%d, "%s")`, sub, base64.StdEncoding.EncodeToString(data))
	case bson.TypeRegex:
		pattern, options := v.Regex()
		if !strings.ContainsAny(pattern, "/\n") {
			return "/" + pattern + "/" + options
		}
	case bson.TypeMinKey:
		return "MinKey()"
	case bson.TypeMaxKey:
		return "MaxKey()"
	}
	// The rest, as JavaScript code, in Extended JSON.
	b, err := bson.MarshalExtJSON(bson.D{{Key: "v", Value: v}}, true, false)
	if err != nil {
		return v.String()
	}
	return string(b[len(`{"v":`) : len(b)-1])
}

func doubleText(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	}
	s := strconv.FormatFloat(f, 'g', -1, 64)
	if !strings.ContainsAny(s, ".eEn") {
		s += ".0" // read back as a double, not an integer
	}
	return s
}

func uuidText(b []byte) string {
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}
