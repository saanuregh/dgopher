// Package params binds the values the user gives a statement's :name and
// ${var} parameters.
package params

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/sqltext"
)

// Key is a parameter as it is written: ":id", "@id", "${table}",
// "{id:UInt32}".
func Key(p sqltext.Parameter) string {
	switch p.Kind {
	case sqltext.ParamVar:
		return "${" + p.Name + "}"
	case sqltext.ParamTyped:
		return "{" + p.Name + ":" + p.Type + "}"
	}
	if p.Sigil == 0 {
		return ":" + p.Name
	}
	return string(p.Sigil) + p.Name
}

// Keys lists the parameters of statements, each once, in order.
func Keys(stmts []string, d sqltext.Dialect) []string {
	var keys []string
	seen := map[string]bool{}
	for _, s := range stmts {
		for _, p := range sqltext.Params(s, d) {
			if k := Key(p); !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		}
	}
	return keys
}

// Input is a value given to a parameter, and how to send it: one of
// Kinds.
type Input struct {
	Value, Kind string
}

// The kinds of Input. Kind stays a plain string, as the editors bind it
// to ui.Select, which takes a *string; it is also saved with the value.
const (
	KindAuto   = "auto"
	KindText   = "text"
	KindNumber = "number"
	KindNull   = "null"
)

var Kinds = []string{KindAuto, KindText, KindNumber, KindNull}

// IsSet reports whether a run takes the value without asking: one with
// a value, or of kind NULL.
func (in Input) IsSet() bool { return in.Value != "" || in.Kind == KindNull }

// NumberOf reads a number as a parameter or a filter sends it: an int64,
// else a finite float; ok is false for text, and for codes such as
// "0123" that a number would change.
func NumberOf(s string) (any, bool) {
	digits := strings.TrimLeft(s, "+-")
	if digits == "" || digits[0] < '0' || digits[0] > '9' || len(digits) > 1 && digits[0] == '0' && digits[1] != '.' {
		return nil, false
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return n, true
	}
	if strings.Trim(digits, "0123456789") == "" {
		return nil, false // an integer past int64: a float would round it
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		return nil, false
	}
	return f, true
}

// Value is what a parameter binds as. Auto sends NULL for "null";
// on PostgreSQL text, which the server reads as the type the statement
// needs; elsewhere a number when the value reads as one, else text.
func Value(in Input, e db.Engine) (any, error) {
	switch in.Kind {
	case KindNull:
		return nil, nil
	case KindText:
		return in.Value, nil
	case KindNumber:
		if n, ok := NumberOf(strings.TrimSpace(in.Value)); ok {
			return n, nil
		}
		return nil, fmt.Errorf("%q is not a number", in.Value)
	}
	if strings.EqualFold(strings.TrimSpace(in.Value), "null") {
		return nil, nil
	}
	if r, ok := db.SQL(e); ok && r.ParameterAsText() {
		return in.Value, nil
	}
	if n, ok := NumberOf(in.Value); ok {
		return n, nil
	}
	return in.Value, nil
}

func Literal(v any) string {
	switch x := v.(type) {
	case nil:
		return "NULL"
	case string:
		return "'" + strings.ReplaceAll(x, "'", "''") + "'"
	}
	return db.Display(v)
}

// Bind writes ${var}s into the statement as text and turns
// :names into the engine's placeholders with their values, args. shown
// lists the values, for the history and the audit log.
func Bind(sql string, e db.Engine, d sqltext.Dialect, values map[string]Input) (bound string, args []any, shown string, err error) {
	params := sqltext.Params(sql, d)
	if len(params) == 0 {
		return sql, nil, "", nil
	}
	if err := mixedStyles(sql, e, d, params); err != nil {
		return "", nil, "", err
	}
	sort.Slice(params, func(i, j int) bool { return params[i].Start < params[j].Start })
	dialect := db.DialectOf(e)
	var b strings.Builder
	var shownValues []string
	seen := map[string]bool{}
	at := 0
	for _, p := range params {
		b.WriteString(sql[at:p.Start])
		key := Key(p)
		in := values[key]
		switch p.Kind {
		case sqltext.ParamVar:
			b.WriteString(in.Value)
			if !seen[key] {
				shownValues = append(shownValues, key+" = "+in.Value)
			}
		case sqltext.ParamTyped:
			b.WriteString(sql[p.Start:p.End])
			v := in.Value
			switch in.Kind {
			case KindNull:
				v = `\N`
			case KindText:
			case KindNumber:
				trimmed := strings.TrimSpace(v)
				if _, ok := NumberOf(trimmed); !ok {
					return "", nil, "", fmt.Errorf("%s: %q is not a number", key, in.Value)
				}
				v = trimmed
			default: // "", KindAuto
				if strings.EqualFold(strings.TrimSpace(v), "null") {
					v = `\N`
				}
			}
			args = append(args, db.ServerParam{Name: p.Name, Value: v})
			if !seen[key] {
				shownValues = append(shownValues, key+" = "+v)
			}
		default:
			v, err := Value(in, e)
			if err != nil {
				return "", nil, "", fmt.Errorf("%s: %w", key, err)
			}
			args = append(args, v)
			b.WriteString(dialect.Placeholder(len(args)))
			if !seen[key] {
				shownValues = append(shownValues, key+" = "+Literal(v))
			}
		}
		seen[key] = true
		at = p.End
	}
	b.WriteString(sql[at:])
	return b.String(), args, strings.Join(shownValues, ", "), nil
}

// Placeholders counts the placeholders bound into a statement for engine
// e: its tokens the dialect reads as parameters, and the engine's own ?
// where the dialect reads ? as an operator, as DuckDB's PostgreSQL one
// does, though not on PostgreSQL itself, whose ? is jsonb's.
func Placeholders(sql string, e db.Engine, d sqltext.Dialect) int {
	question := db.DialectOf(e).Placeholder(1) == "?"
	n := 0
	for _, t := range sqltext.Tokenize(sql, d) {
		if t.Kind == sqltext.Param || question && t.Text == "?" {
			n++
		}
	}
	return n
}

// mixedStyles refuses a statement with both :name parameters and the
// engine's own placeholders, which would be numbered or ordered wrongly.
func mixedStyles(sql string, e db.Engine, d sqltext.Dialect, params []sqltext.Parameter) error {
	named := false
	for _, p := range params {
		named = named || p.Kind == sqltext.ParamNamed
	}
	if !named {
		return nil
	}
	dialect := db.DialectOf(e)
	if dialect == nil {
		return nil
	}
	style := dialect.Placeholder(1)
	if style != "$1" && style != "?" && style != "@p1" {
		return nil
	}
	for _, t := range sqltext.Tokenize(sql, d) {
		switch style {
		case "$1":
			if t.Kind == sqltext.Param && len(t.Text) > 1 && t.Text[0] == '$' && strings.Trim(t.Text[1:], "0123456789") == "" {
				return fmt.Errorf("this statement mixes :name parameters with $1-style placeholders; use one style")
			}
		case "?":
			if t.Text == "?" && (t.Kind == sqltext.Param || t.Kind == sqltext.Operator) {
				return fmt.Errorf("this statement mixes :name parameters with ? placeholders; use one style")
			}
		case "@p1":
			if t.Kind == sqltext.Param && len(t.Text) > 2 && t.Text[0] == '@' && (t.Text[1] == 'p' || t.Text[1] == 'P') && strings.Trim(t.Text[2:], "0123456789") == "" {
				return fmt.Errorf("this statement mixes :name parameters with @p1-style placeholders; use one style")
			}
		}
	}
	return nil
}
