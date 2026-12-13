package export

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/duckdb/duckdb-go/v2"

	"dgopher/internal/db"
)

// ---- value conversion for DuckDB columns ----

var timeLayouts = []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999Z07:00", "2006-01-02 15:04:05.999999999", "2006-01-02T15:04:05.999999999", "2006-01-02"}

func parseTime(s string, layouts ...string) (time.Time, bool) {
	for _, l := range layouts {
		if t, err := time.Parse(l, strings.TrimSpace(s)); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// rawText returns string and []byte values as text; ok is false for other kinds.
func rawText(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case []byte:
		if utf8.Valid(x) {
			return string(x), true
		}
	}
	return "", false
}

// convertDuck returns v in a form the appender accepts for column c; ok is false when it does not fit.
func convertDuck(c duckColumn, v any) (any, bool) {
	v = deref(v)
	switch c.kind {
	case kindBigint:
		return toInt64(v)
	case kindHugeint:
		return toHugeint(v)
	case kindDouble:
		return toFloat64(v)
	case kindDecimal:
		return toDecimal(v, c.width, c.scale)
	case kindBoolean:
		if b, ok := v.(bool); ok {
			return b, true
		}
		if s, ok := rawText(v); ok {
			if b, err := strconv.ParseBool(strings.TrimSpace(s)); err == nil {
				return b, true
			}
		}
		if i, ok := toInt64(v); ok && (i == 0 || i == 1) {
			return i == 1, true
		}
	case kindDate, kindTimestamp, kindTimestampTZ:
		if t, ok := v.(time.Time); ok {
			return t, true
		}
		if s, ok := rawText(v); ok {
			if t, ok := parseTime(s, timeLayouts...); ok {
				return t, true
			}
		}
	case kindTime:
		if t, ok := v.(time.Time); ok {
			return t, true
		}
		if s, ok := rawText(v); ok {
			if t, ok := parseTime(s, "15:04:05.999999999", "15:04:05.999999999Z07:00"); ok {
				return t, true
			}
		}
	case kindUUID:
		return toUUID(v)
	case kindBlob:
		switch x := v.(type) {
		case []byte:
			return x, true
		case string:
			return []byte(x), true
		}
	case kindJSON:
		if s, ok := rawText(v); ok {
			if json.Valid([]byte(s)) {
				return json.RawMessage(s), true
			}
			return nil, false
		}
		return json.RawMessage(jsonValue(v)), true
	default:
		return text(v), true
	}
	return nil, false
}

func toInt64(v any) (any, bool) {
	switch x := v.(type) {
	case bool:
		return nil, false
	case *big.Int:
		if x.IsInt64() {
			return x.Int64(), true
		}
		return nil, false
	case float32:
		return toInt64(float64(x))
	case float64:
		if x == math.Trunc(x) && x >= math.MinInt64 && x < math.MaxInt64 {
			return int64(x), true
		}
		return nil, false
	}
	if s, ok := rawText(v); ok {
		i, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
		return i, err == nil
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int(), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if u := rv.Uint(); u <= math.MaxInt64 {
			return int64(u), true
		}
	}
	return nil, false
}

// hugeintBound is 2^127: a HUGEINT holds -2^127 to 2^127-1.
var hugeintBound = new(big.Int).Lsh(big.NewInt(1), 127)

func toHugeint(v any) (any, bool) {
	var i *big.Int
	switch x := v.(type) {
	case *big.Int:
		i = x
	default:
		if n, ok := toInt64(v); ok {
			return big.NewInt(n.(int64)), true
		}
		if u, ok := v.(uint64); ok {
			return new(big.Int).SetUint64(u), true
		}
		s, ok := rawText(v)
		if !ok {
			s, ok = scalarText(v)
		}
		if !ok {
			return nil, false
		}
		if i, ok = new(big.Int).SetString(strings.TrimSpace(s), 10); !ok {
			return nil, false
		}
	}
	if i.Cmp(hugeintBound) >= 0 || i.Cmp(new(big.Int).Neg(hugeintBound)) < 0 {
		return nil, false
	}
	return i, true
}

func toFloat64(v any) (any, bool) {
	if s, ok := rawText(v); ok {
		v = strings.TrimSpace(s)
	}
	if f, ok := db.Float(v); ok {
		return f, true
	}
	return nil, false
}

func toDecimal(v any, width, scale int) (any, bool) {
	var r *big.Rat
	switch x := v.(type) {
	case bool:
		return nil, false
	case *big.Int:
		r = new(big.Rat).SetInt(x)
	case float32, float64:
		// The float's shortest decimal, as it shows, not its binary
		// expansion, which no DECIMAL scale holds.
		f, _ := toFloat64(x)
		if ff := f.(float64); !math.IsNaN(ff) && !math.IsInf(ff, 0) {
			bits := 64
			if _, single := x.(float32); single {
				bits = 32
			}
			r, _ = new(big.Rat).SetString(strconv.FormatFloat(ff, 'g', -1, bits))
		}
	default:
		s, ok := rawText(v)
		if !ok {
			s, ok = scalarText(v)
		}
		if ok {
			r, _ = new(big.Rat).SetString(strings.TrimSpace(s))
		}
	}
	if r == nil {
		return nil, false
	}
	// A value with more decimals than the scale fails: it is not rounded.
	scaled := new(big.Rat).Mul(r, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(scale)), nil)))
	if !scaled.IsInt() {
		return nil, false
	}
	unscaled := scaled.Num()
	if len(strings.TrimPrefix(unscaled.String(), "-")) > width {
		return nil, false
	}
	return duckdb.Decimal{Width: uint8(width), Scale: uint8(scale), Value: unscaled}, true
}

func toUUID(v any) (any, bool) {
	var id duckdb.UUID
	switch x := v.(type) {
	case [16]byte:
		return duckdb.UUID(x), true
	case []byte:
		if len(x) == len(id) {
			copy(id[:], x)
			return id, true
		}
	}
	if s, ok := rawText(v); ok {
		b, err := hex.DecodeString(strings.ReplaceAll(strings.Trim(strings.TrimSpace(s), "{}"), "-", ""))
		if err == nil && len(b) == len(id) {
			copy(id[:], b)
			return id, true
		}
	}
	if s, ok := v.(fmt.Stringer); ok {
		return toUUID(s.String())
	}
	return nil, false
}
