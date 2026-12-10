package datagen

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Column is what a suggestion of a column's generator goes by.
type Column struct {
	Name string
	// Type is the column's type; Canonical, its type as DuckDB names the
	// type that holds its values (db.CanonicalType).
	Type, Canonical string
	Nullable        bool
	AutoIncrement   bool
	// Generated is set for a column the server writes.
	Generated bool
	// PartOfForeignKey is set for a column of a foreign key of several,
	// whose values together must be another table's.
	PartOfForeignKey bool
	// Unique is set for the primary key's one column, and a unique
	// index's.
	Unique bool
	Enum   []string // an enum's values
	// References is set for the one column of a foreign key.
	References bool
}

var (
	// sizedText reads the length of text or bytes, as varchar(40),
	// Oracle's VARCHAR2(40 CHAR) and RAW(16), or varbinary(16).
	sizedText    = regexp.MustCompile(`(?i)(?:char[a-z0-9 ]*|raw|binary)\(\s*(\d+)(?:\s+(?:char|byte))?\s*\)`)
	decimalSizes = regexp.MustCompile(`^DECIMAL\((\d+),(\d+)\)$`)
	// smallInteger matches the types of numbers up to 127: MySQL's and
	// DuckDB's TINYINT, ClickHouse's Int8 (int8 is PostgreSQL's bigint).
	smallInteger = regexp.MustCompile(`^(?:(?:Nullable|LowCardinality)\()*(?:(?i:u?tinyint)|U?Int8)\b`)
	// clickhouseDate is ClickHouse's Date, which holds no day before 1970.
	clickhouseDate = regexp.MustCompile(`^(?:Nullable\()?Date\)?$`)
	nameWords      = regexp.MustCompile(`[a-z0-9]+`)
)

// Suggest is the generator a column most likely wants, by its type and
// its name.
func Suggest(c Column, now time.Time) Generator {
	g := Generator{Kind: Words, Unique: c.Unique}
	if m := sizedText.FindStringSubmatch(c.Type); m != nil {
		g.MaxLength, _ = strconv.Atoi(m[1])
	}
	if kind, ok := byConstraint(c); ok {
		g.Kind = kind
		if kind == OneOf {
			g.Values = c.Enum
		}
		return g
	}
	has := nameHas(c.Name)
	g, settled := byType(c, g, has, now)
	if settled || g.Kind != Words {
		return g
	}
	return byName(c, g, has)
}

// nameHas reports whether the words of a name, split at underscores,
// dashes and capitals, include any of the words asked.
func nameHas(name string) func(ws ...string) bool {
	var spaced strings.Builder
	for i, ch := range name {
		if i > 0 && ch >= 'A' && ch <= 'Z' {
			spaced.WriteByte(' ')
		}
		spaced.WriteRune(ch)
	}
	parts := nameWords.FindAllString(strings.ToLower(spaced.String()), -1)
	return func(ws ...string) bool {
		for _, p := range parts {
			for _, w := range ws {
				if p == w {
					return true
				}
			}
		}
		return false
	}
}

// byConstraint is the kind a column's keys, enum or server decide, if any.
func byConstraint(c Column) (Kind, bool) {
	switch {
	case c.AutoIncrement, c.Generated:
		return Default, true
	case c.PartOfForeignKey:
		// Values made one column at a time match no row it refers to.
		if c.Nullable {
			return Null, true
		}
		return Default, true
	case c.References:
		return Reference, true
	case len(c.Enum) > 0:
		return OneOf, true
	}
	return Default, false
}

// byType picks the generator by the column's type, narrowing a number's
// or a date's range by its name. settled is set when no name-based text
// kind may replace it.
func byType(c Column, g Generator, has func(...string) bool, now time.Time) (_ Generator, settled bool) {
	inner := c.Type
	for m := wrapperType.FindStringSubmatch(inner); m != nil; m = wrapperType.FindStringSubmatch(inner) {
		inner = m[1]
	}
	typeName := strings.ToLower(strings.TrimSpace(typeArgs.ReplaceAllString(inner, "")))
	switch c.Canonical {
	case "BOOLEAN":
		g.Kind = Boolean
	case "BIGINT", "UBIGINT":
		g.Kind, g.From, g.To = Integer, "1", "1000"
		switch {
		case c.Unique:
			g.Kind, g.To = Sequence, ""
		case has("age"):
			g.From, g.To = "18", "90"
		case has("year"):
			g.From, g.To = strconv.Itoa(now.Year()-30), strconv.Itoa(now.Year())
		case has("qty", "quantity", "count", "stock", "rank", "position"):
			g.From, g.To = "0", "100"
		}
		switch {
		case g.Kind != Integer:
		case typeName == "year":
			// MySQL's YEAR holds 1901 to 2155.
			g.From, g.To = strconv.Itoa(now.Year()-30), strconv.Itoa(now.Year())
		case smallInteger.MatchString(c.Type):
			g.From, g.To = "0", "100"
		}
	case "FLOAT", "DOUBLE":
		g.Kind, g.From, g.To, g.Scale = Decimal, "0", "1000", 2
		switch {
		case has("lat", "latitude"):
			g.From, g.To, g.Scale = "-90", "90", 6
		case has("lng", "lon", "long", "longitude"):
			g.From, g.To, g.Scale = "-180", "180", 6
		}
	case "DATE":
		g.Kind, g.From, g.To = Date, now.AddDate(-3, 0, 0).Format(time.DateOnly), now.Format(time.DateOnly)
		if has("birth", "birthday", "dob", "born") {
			g.From, g.To = now.AddDate(-80, 0, 0).Format(time.DateOnly), now.AddDate(-18, 0, 0).Format(time.DateOnly)
			if clickhouseDate.MatchString(c.Type) && g.From < "1970-01-01" {
				g.From = "1970-01-01"
			}
		}
	case "TIMESTAMP", "TIMESTAMPTZ":
		g.Kind, g.From, g.To = Timestamp, now.AddDate(-1, 0, 0).Format("2006-01-02 15:04"), now.Format("2006-01-02 15:04")
	case "TIME":
		g.Kind = Time
	case "UUID":
		g.Kind = UUID
	case "JSON":
		g.Kind = JSON
	}
	if m := decimalSizes.FindStringSubmatch(c.Canonical); m != nil {
		precision, _ := strconv.Atoi(m[1])
		scale, _ := strconv.Atoi(m[2])
		top := 1000.0
		if digits := precision - scale; digits < 4 {
			top = math.Pow10(digits) - 1
		}
		g.Kind, g.From, g.To, g.Scale = Decimal, "0", strconv.FormatFloat(top, 'f', -1, 64), scale
		if c.Unique {
			g.Kind, g.From, g.To = Sequence, "1", ""
		}
	}
	if c.Canonical == "VARCHAR" && !textType(typeName) {
		// A type no generator writes, as an interval, an address or an
		// array, but a number without its sizes.
		switch typeName {
		case "numeric", "decimal", "number", "money":
			g.Kind, g.From, g.To, g.Scale = Decimal, "0", "1000", 2
			if c.Unique {
				g.Kind, g.From, g.To, g.Scale = Sequence, "1", "", 0
			}
		default:
			g.Kind = Default
			if c.Nullable {
				g.Kind = Null
			}
		}
		return g, true
	}
	return g, false
}

// byName picks a text column's generator by the words of its name.
func byName(c Column, g Generator, has func(...string) bool) Generator {
	if c.Unique {
		// A key of text: a UUID where it fits, else words marked unique.
		if g.MaxLength == 0 || g.MaxLength >= 36 {
			g.Kind = UUID
		}
		return g
	}
	switch {
	case has("email", "mail"):
		g.Kind = Email
	case has("firstname", "forename", "givenname") || has("first", "given") && has("name"):
		g.Kind = FirstName
	case has("lastname", "surname", "familyname") || has("last", "family") && has("name"):
		g.Kind = LastName
	case has("username", "login", "handle", "nick", "nickname") || has("user") && has("name"):
		g.Kind = Username
	case has("phone", "mobile", "tel", "telephone", "fax"):
		g.Kind = Phone
	case has("city", "town"):
		g.Kind = City
	case has("country"):
		g.Kind = Country
	case has("company", "organization", "organisation", "employer", "vendor", "supplier"):
		g.Kind = Company
	case has("address", "street"):
		g.Kind = Street
	case has("url", "website", "homepage", "link", "site"):
		g.Kind = URL
	case has("fullname") || has("name") && has("full", "display", "contact", "customer", "author", "owner", "person", "employee"):
		g.Kind = FullName
	case has("description", "notes", "note", "comment", "comments", "body", "bio", "summary", "about", "content", "message", "text"):
		g.Kind = Paragraph
		if g.MaxLength > 0 && g.MaxLength < 200 {
			g.Kind = Sentence
		}
	}
	return g
}

var (
	typeArgs = regexp.MustCompile(`\([^)]*\)`)
	// wrapperType matches ClickHouse's wrappers of a column's type.
	wrapperType = regexp.MustCompile(`^(?:Nullable|LowCardinality)\((.*)\)$`)
)

// textType reports whether a type, without its sizes, holds text: any
// type of SQLite's text affinity, or none, as other engines' text types.
func textType(name string) bool {
	switch {
	case name == "" || name == "name":
		return true
	case strings.HasSuffix(name, "]"):
		return false // an array
	}
	for _, w := range []string{"char", "text", "clob", "string"} {
		if strings.Contains(name, w) {
			return true
		}
	}
	return false
}
