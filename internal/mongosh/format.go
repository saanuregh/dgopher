package mongosh

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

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

// PreviewValue is the start of FormatValue(v), bounded to roughly maxBytes
// bytes so short summaries need not format huge documents.
func PreviewValue(v bson.RawValue, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	w := boundedWriter{limit: maxBytes, preview: true}
	w.writeValue(v)
	if w.over {
		return w.b.String() + "…"
	}
	return w.b.String()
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
	// Nested values try a bounded one-line form before decoding all elements;
	// top-level always wraps.
	if pretty && indent != "" {
		if line, ok := tryInline(v); ok {
			b.WriteString(line)
			return
		}
	}
	open, close := "{", "}"
	var keys []string
	var vals []bson.RawValue
	if v.Type == bson.TypeArray {
		open, close = "[", "]"
		vals, _ = v.Array().Values()
	} else {
		els, _ := v.Document().Elements()
		keys = make([]string, len(els))
		vals = make([]bson.RawValue, len(els))
		for i, e := range els {
			keys[i] = e.Key()
			vals[i] = e.Value()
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
	if !pretty {
		b.WriteString(open + " ")
		for i := range vals {
			if i > 0 {
				b.WriteString(", ")
			}
			entry(b, i, "", false)
		}
		b.WriteString(" " + close)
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

// tryInline formats a nested object or array on one line if it fits within
// inlineWidth bytes with no newlines, aborting immediately once the budget
// is exceeded.
func tryInline(v bson.RawValue) (string, bool) {
	w := boundedWriter{limit: inlineWidth, noNewline: true}
	w.writeValue(v)
	if w.over {
		return "", false
	}
	return w.b.String(), true
}

// boundedWriter writes single-line mongosh text up to limit bytes.
// In preview mode it keeps a valid UTF-8 prefix; otherwise it aborts cleanly.
type boundedWriter struct {
	b         strings.Builder
	limit     int
	noNewline bool
	preview   bool
	over      bool
}

func (w *boundedWriter) rem() int { return w.limit - w.b.Len() }

func (w *boundedWriter) writeString(s string) {
	if w.over {
		return
	}
	if w.noNewline && strings.ContainsRune(s, '\n') {
		w.over = true
		return
	}
	if len(s) <= w.rem() {
		w.b.WriteString(s)
		return
	}
	if w.preview {
		w.b.WriteString(cutUTF8(s, w.rem()))
	}
	w.over = true
}

func (w *boundedWriter) writeKey(k string) {
	if w.over {
		return
	}
	if len(k)+2 > w.rem() {
		if w.preview {
			w.writeString(cutUTF8(k, w.rem()))
		}
		w.over = true
		return
	}
	w.writeString(shellKey(k) + ": ")
}

func (w *boundedWriter) writeValue(v bson.RawValue) {
	if w.over {
		return
	}
	switch v.Type {
	case bson.TypeEmbeddedDocument:
		w.writeRawDoc(v.Document())
	case bson.TypeArray:
		w.writeRawArray(v.Array())
	case bson.TypeString:
		raw, ok := rawStringBytes(v.Value)
		if ok && len(raw)+2 > w.rem() {
			if w.preview {
				w.writeString(Quote(string(cutUTF8(raw, w.rem()))))
			}
			w.over = true
			return
		}
		w.writeString(Quote(v.StringValue()))
	case bson.TypeBinary:
		sub, data := v.Binary()
		if !(sub == 4 && len(data) == 16) && 13+base64.StdEncoding.EncodedLen(len(data)) > w.rem() {
			if w.preview {
				need := min(len(data), (w.rem()/4+2)*3)
				w.writeString(fmt.Sprintf(`BinData(%d, "%s`, sub, base64.StdEncoding.EncodeToString(data[:need])))
			}
			w.over = true
			return
		}
		w.writeString(scalarText(v))
	case bson.TypeRegex:
		// BSON regex is two NUL-terminated cstrings, so len(v.Value) == 2 + len(pattern) + len(options).
		if len(v.Value) > w.rem() {
			if w.preview {
				head := v.Value[:min(len(v.Value), w.rem())]
				if nul := bytes.IndexByte(head, 0); nul >= 0 {
					head = head[:nul]
				}
				w.writeString("/" + string(cutUTF8(head, w.rem())))
			}
			w.over = true
			return
		}
		w.writeString(scalarText(v))
	case bson.TypeJavaScript:
		raw, ok := rawStringBytes(v.Value)
		if ok && len(raw)+11 > w.rem() {
			if w.preview {
				w.writeString(`{"$code":` + Quote(string(cutUTF8(raw, w.rem()))))
			}
			w.over = true
			return
		}
		w.writeString(scalarText(v))
	case bson.TypeCodeWithScope, bson.TypeSymbol, bson.TypeDBPointer:
		if len(v.Value) > w.rem() {
			if w.preview {
				switch v.Type {
				case bson.TypeCodeWithScope:
					// BSON code_w_s is int32 total_len followed by a BSON string (code) and a BSON document (scope).
					if len(v.Value) > 4 {
						if raw, ok := rawStringBytes(v.Value[4:]); ok {
							w.writeString(`{"$code":` + Quote(string(cutUTF8(raw, w.rem()))))
						}
					}
				case bson.TypeSymbol:
					if raw, ok := rawStringBytes(v.Value); ok {
						w.writeString(`{"$symbol":` + Quote(string(cutUTF8(raw, w.rem()))))
					}
				case bson.TypeDBPointer:
					if raw, ok := rawStringBytes(v.Value); ok {
						w.writeString(`{"$dbPointer":{"$ref":` + Quote(string(cutUTF8(raw, w.rem()))))
					}
				}
			}
			w.over = true
			return
		}
		w.writeString(scalarText(v))
	default:
		w.writeString(scalarText(v))
	}
}

func (w *boundedWriter) writeRawDoc(d bson.Raw) {
	first, err := d.IndexErr(0)
	if err != nil {
		w.writeString("{}")
		return
	}
	w.writeString("{ ")
	for i := uint(0); !w.over; i++ {
		el := first
		if i > 0 {
			el, err = d.IndexErr(i)
			if err != nil {
				break
			}
			w.writeString(", ")
		}
		w.writeKey(el.Key())
		w.writeValue(el.Value())
	}
	w.writeString(" }")
}

func (w *boundedWriter) writeRawArray(a bson.RawArray) {
	first, err := a.IndexErr(0)
	if err != nil {
		w.writeString("[]")
		return
	}
	w.writeString("[ ")
	for i := uint(0); !w.over; i++ {
		val := first
		if i > 0 {
			val, err = a.IndexErr(i)
			if err != nil {
				break
			}
			w.writeString(", ")
		}
		w.writeValue(val)
	}
	w.writeString(" ]")
}

// rawStringBytes slices the UTF-8 payload out of a BSON string or JavaScript
// raw value without copying it into a Go string.
func rawStringBytes(raw []byte) ([]byte, bool) {
	if len(raw) < 5 {
		return nil, false
	}
	n := int(binary.LittleEndian.Uint32(raw[:4]))
	if n < 1 || 4+n > len(raw) || raw[4+n-1] != 0 {
		return nil, false
	}
	return raw[4 : 4+n-1], true
}

// cutUTF8 returns the longest valid UTF-8 prefix of s within maxBytes bytes.
func cutUTF8[S ~string | ~[]byte](s S, maxBytes int) S {
	if maxBytes <= 0 {
		var zero S
		return zero
	}
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for i := 0; i < utf8.UTFMax-1 && n > 0 && !utf8.RuneStart(s[n]); i++ {
		n--
	}
	return s[:n]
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
