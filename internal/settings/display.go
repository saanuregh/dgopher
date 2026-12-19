package settings

import (
	"encoding/base64"
	"encoding/hex"
	"math/big"
	"strings"
	"time"
	"unicode"

	"dgopher/internal/db"

	"github.com/egoist/mygo/i18n"
)

// ViewFormat is how the grids show values; the zero value is the default:
// numbers ungrouped (with the regional decimal separator when known), and the
// rest as the database gives them.
type ViewFormat struct {
	// GroupNumbers adds thousands separators to numeric values. When formatted
	// via FormatColumn, integer keys and identifier/code columns stay ungrouped.
	GroupNumbers bool `json:"groupNumbers,omitempty"`
	// NonRegionalNumbers writes numbers with "." and "," rather than the
	// regional decimal and grouping separators. Regional numbers keep
	// every digit.
	NonRegionalNumbers bool `json:"nonRegionalNumbers,omitempty"`
	// Dates is "" for ISO 8601, "short" for "Oct 8, 2026 14:05", or
	// "regional" for the style of the user's regional formats.
	Dates string `json:"dates,omitempty"`
	// BoolTicks shows booleans as ✓ and ✗.
	BoolTicks bool `json:"boolTicks,omitempty"`
	// Binary is "" for text when it is UTF-8, else hex; "hex"; or "base64".
	Binary string `json:"binary,omitempty"`
	// NullText is how NULL shows: "" for NULL.
	NullText string `json:"nullText,omitempty"`
	// Raw shows values as the database gives them, ignoring the rest.
	Raw bool `json:"raw,omitempty"`
}

func (f ViewFormat) Format(v any) string {
	return f.format(v, f.GroupNumbers)
}

// FormatColumn formats v like Format, except when GroupNumbers is enabled and v
// is an integer in a primary/foreign key or identifier-named column, thousands
// grouping is skipped so IDs, codes, years, and ports stay ungrouped.
func (f ViewFormat) FormatColumn(v any, colName string, isKey bool) string {
	group := f.GroupNumbers
	if group && !f.Raw && isIntegerValue(v) && (isKey || IsIdentifierColumn(colName)) {
		group = false
	}
	return f.format(v, group)
}

func (f ViewFormat) format(v any, group bool) string {
	if f.Raw {
		return db.Display(v)
	}
	switch x := v.(type) {
	case nil:
		if f.NullText != "" {
			return f.NullText
		}
		return "NULL"
	case bool:
		if f.BoolTicks {
			if x {
				return "✓"
			}
			return "✗"
		}
	case []byte:
		switch f.Binary {
		case "hex":
			return `\x` + hex.EncodeToString(x)
		case "base64":
			return base64.StdEncoding.EncodeToString(x)
		}
	case time.Time:
		if f.Dates == "short" {
			if x.Hour() == 0 && x.Minute() == 0 && x.Second() == 0 {
				return x.Format("Jan 2, 2006")
			}
			return x.Format("Jan 2, 2006 15:04")
		}
		if f.Dates == "regional" && RegionLocale != "" {
			o := i18n.DateOptions{Date: i18n.MediumStyle, Time: i18n.ShortStyle}
			if x.Hour() == 0 && x.Minute() == 0 && x.Second() == 0 {
				o.Time = i18n.NoStyle
			}
			return i18n.FormatDate(RegionLocale, x, o)
		}
	}
	s := db.Display(v)
	if db.IsNumeric(v) {
		if !f.NonRegionalNumbers && RegionLocale != "" {
			return regionalNumber(s, group)
		}
		if group {
			return GroupDigits(s)
		}
	}
	return s
}

var identifierTokens = map[string]bool{
	"id": true, "ids": true,
	"code": true, "codes": true,
	"year": true, "port": true, "pid": true,
	"zip": true, "postal": true,
	"no": true, "num": true, "number": true,
	"seq": true, "key": true, "fk": true, "pk": true,
	"ref": true, "hash": true,
	"epoch": true, "ts": true, "ms": true, "ns": true,
}

// IsIdentifierColumn reports whether a column name names an identifier, code,
// year, port, or sequence (as the whole name or final word after splitting on
// _, -, ., whitespace, and camelCase boundaries).
func IsIdentifierColumn(name string) bool {
	runes := []rune(name)
	start, lastStart, lastEnd := -1, -1, -1
	flush := func(end int) {
		if start >= 0 && end > start {
			lastStart, lastEnd = start, end
		}
		start = -1
	}
	for i, r := range runes {
		if r == '_' || r == '-' || r == '.' || unicode.IsSpace(r) {
			flush(i)
			continue
		}
		if start >= 0 && unicode.IsUpper(r) {
			prev := runes[i-1]
			nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
				flush(i)
			}
		}
		if start < 0 {
			start = i
		}
	}
	flush(len(runes))
	if lastStart < 0 {
		return false
	}
	return identifierTokens[strings.ToLower(string(runes[lastStart:lastEnd]))]
}

func isIntegerValue(v any) bool {
	switch x := v.(type) {
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return true
	case *big.Int:
		return x != nil
	}
	return false
}

// ReadableNumber writes a decimal number's text to be read at a glance:
// with the regional separators where they are known, else its digits
// grouped.
func ReadableNumber(s string) string {
	whole, frac, _ := strings.Cut(strings.TrimPrefix(s, "-"), ".")
	switch {
	case whole == "" || !allDigits(whole) || !allDigits(frac):
		return s // not a plain decimal, as Infinity or a date
	case RegionLocale != "":
		return regionalNumber(s, true)
	}
	return GroupDigits(s)
}

// regionalNumber writes a decimal number's text with the regional
// separators, grouped or not, with as many fraction digits as it has so
// none is rounded; text that is not a plain decimal, as NaN, stays as it
// is.
func regionalNumber(s string, grouped bool) string {
	whole, frac, _ := strings.Cut(strings.TrimPrefix(s, "-"), ".")
	if whole == "" || !allDigits(whole) || !allDigits(frac) {
		return s
	}
	n := len(frac)
	return i18n.FormatNumber(RegionLocale, s, i18n.NumberOptions{MinFractionDigits: n, MaxFractionDigits: n, NoGrouping: !grouped})
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// GroupDigits puts thousands separators in the integer part of a number.
func GroupDigits(s string) string {
	sign := ""
	if strings.HasPrefix(s, "-") {
		sign, s = "-", s[1:]
	}
	whole, frac, hasFrac := strings.Cut(s, ".")
	if len(whole) <= 3 || strings.ContainsAny(whole, "eE") {
		return sign + s
	}
	var b strings.Builder
	for i, r := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	if hasFrac {
		return sign + b.String() + "." + frac
	}
	return sign + b.String()
}
