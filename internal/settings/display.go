package settings

import (
	"encoding/base64"
	"encoding/hex"
	"strings"
	"time"

	"dgopher/internal/db"

	"github.com/egoist/mygo/i18n"
)

// ViewFormat is how the grids show values; the zero value is the default:
// numbers with the regional separators and grouped, as DBeaver shows them,
// and the rest as the database gives them. The number fields are inverted
// so that the default is the zero value and turning one off is what gets
// saved.
type ViewFormat struct {
	// UngroupedNumbers leaves out the thousands separators in numbers.
	UngroupedNumbers bool `json:"ungroupedNumbers,omitempty"`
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
	if !f.NonRegionalNumbers && RegionLocale != "" && db.IsNumeric(v) {
		return regionalNumber(s, !f.UngroupedNumbers)
	}
	if !f.UngroupedNumbers && db.IsNumeric(v) {
		return GroupDigits(s)
	}
	return s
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
