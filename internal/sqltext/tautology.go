package sqltext

import (
	"math/big"
	"slices"
	"strings"
)

// whereEnds are the clauses that end an UPDATE's or a DELETE's WHERE.
var whereEnds = []string{"RETURNING", "ORDER", "LIMIT"}

// maxTautologyDepth caps nesting of parenthesized boolean groups and CAST
// peels in alwaysTrue; exceeding it or the work budget fails closed.
const maxTautologyDepth = 64

type tautologyBudget struct {
	depth int
	work  int
}

func newTautologyBudget(n int) *tautologyBudget {
	return &tautologyBudget{work: max(16*n+1024, 16384)}
}

func (b *tautologyBudget) over() bool {
	if b.depth > maxTautologyDepth {
		b.work = -1
	}
	return b.work < 0
}

func (b *tautologyBudget) charge(n int) bool {
	b.work -= n
	return b.over()
}

// alwaysTrue reports whether a WHERE condition holds for every row, as
// TRUE, 1 = 1 or a column compared with itself does: the slip of a
// condition left to be filled in. toks are the condition's tokens.
func alwaysTrue(toks []Token) bool {
	return alwaysTrueWith(toks, newTautologyBudget(len(toks)))
}

func alwaysTrueWith(toks []Token, b *tautologyBudget) bool {
	if b.over() || b.charge(len(toks)+1) {
		return true
	}
	for len(toks) > 0 && isPunct(toks[len(toks)-1], ";") {
		toks = toks[:len(toks)-1]
	}
	dep := depths(toks)
	// One term of an OR at the top always true makes the whole so.
	for _, term := range splitTop(toks, dep, "OR") {
		if allTrue(term, b) || b.over() {
			return true
		}
	}
	return false
}

// allTrue reports whether every part of a term's top-level AND always
// holds.
func allTrue(toks []Token, b *tautologyBudget) bool {
	if b.over() {
		return true
	}
	for _, part := range splitTop(toks, depths(toks), "AND") {
		if !trueTerm(part, b) {
			return b.over()
		}
		if b.over() {
			return true
		}
	}
	return true
}

// splitTop splits tokens at a word outside parentheses; at AND, at
// MySQL's && as well, which no other engine reads as a condition's, but
// not at the AND of a BETWEEN.
func splitTop(toks []Token, dep []int, sep string) [][]Token {
	between := false
	return splitTopLevel(toks, dep, func(i int) bool {
		w := word(toks[i])
		if w == "BETWEEN" {
			between = true
		}
		if between && sep == "AND" && w == "AND" {
			between = false
			return false
		}
		return w == sep || sep == "AND" && isOperator(toks[i], "&&")
	})
}

// trueTerm reports whether a condition without a top-level OR or AND
// always holds: a constant true, a comparison of a thing with itself, a
// constant IN, BETWEEN or IS NULL test that holds, or a group in
// parentheses always true. Casts are read through: TRUE::bool and
// CAST(1 AS int) are constants.
func trueTerm(toks []Token, b *tautologyBudget) bool {
	if b.over() || b.charge(len(toks)+1) {
		return true
	}
	if u := unwrapParens(toks); len(u) < len(toks) {
		b.depth++
		res := alwaysTrueWith(u, b)
		b.depth--
		return res || b.over()
	}
	dep := depths(toks)
	for i := 1; i < len(toks)-1; i++ {
		if toks[i].Kind != Operator || toks[i].Text == "::" || dep[i] != 0 {
			continue
		}
		left, _ := stripCasts(toks[:i], b)
		right, _ := stripCasts(toks[i+1:], b)
		if b.over() {
			return true
		}
		if !sameTokens(left, right) && !sameColumn(left, right) {
			return constantsCompare(left, right, toks[i].Text)
		}
		switch toks[i].Text {
		case "=", "==", "<=", ">=", "<=>":
			return true
		}
		return false
	}
	if i := topLevelIndexAt(toks, dep, "BETWEEN"); i > 0 {
		return trueBetween(toks[:i], toks[i+1:], b)
	}
	if i := topLevelIndexAt(toks, dep, "IN"); i > 0 {
		return trueIn(toks[:i], toks[i+1:], b)
	}
	if i := topLevelIndexAt(toks, dep, "IS"); i > 0 {
		return trueIsNull(toks[:i], toks[i+1:], b)
	}
	if len(toks) > 1 && word(toks[0]) == "NOT" {
		v, toBool := stripCasts(toks[1:], b)
		if b.over() {
			return true
		}
		return len(v) == 1 && falsy(v[0], toBool)
	}
	v, toBool := stripCasts(toks, b)
	if b.over() {
		return true
	}
	return len(v) == 1 && truthy(v[0], toBool)
}

// stripCasts returns the value toks cast, without its casts: "::type", any
// number of times, CAST(value AS type), and parentheses around the value.
// toBool reports a cast to boolean among them.
func stripCasts(toks []Token, b *tautologyBudget) (value []Token, toBool bool) {
	for iter := 0; ; iter++ {
		if b.charge(len(toks) + 1) {
			return toks, toBool
		}
		if u := unwrapParens(toks); len(u) < len(toks) && len(u) > 0 {
			toks = u
			continue
		}
		dep := depths(toks)
		cast := -1
		for i, t := range toks {
			if dep[i] == 0 && isOperator(t, "::") {
				cast = i
				break
			}
		}
		switch {
		case cast > 0:
			if iter >= maxTautologyDepth {
				b.work = -1
				return toks, toBool
			}
			// Each part after a top-level "::" is a type.
			types := toks[cast+1:]
			for _, part := range splitTopLevel(types, dep[cast+1:], func(j int) bool { return isOperator(types[j], "::") }) {
				toBool = toBool || boolType(part)
			}
			toks = toks[:cast]
		case len(toks) > 3 && word(toks[0]) == "CAST" && isPunct(toks[1], "(") && MatchingParen(toks, 1) == len(toks)-1:
			if iter >= maxTautologyDepth {
				b.work = -1
				return toks, toBool
			}
			as := -1
			for j := 2; j < len(toks)-1; j++ {
				if dep[j] == 1 && word(toks[j]) == "AS" {
					as = j
					break
				}
			}
			if as < 0 {
				return toks, toBool
			}
			toBool = toBool || boolType(toks[as+1:len(toks)-1])
			toks = toks[2:as]
		default:
			return toks, toBool
		}
	}
}

// boolType reports whether a cast's type is boolean: bool or boolean,
// qualified by a schema or not.
func boolType(toks []Token) bool {
	if len(toks) == 3 && isPunct(toks[1], ".") {
		toks = toks[2:]
	}
	if len(toks) != 1 {
		return false
	}
	name := word(toks[0])
	if toks[0].Kind == QuotedIdent {
		name = strings.ToUpper(DecodeQuoted(toks[0].Text, Postgres))
	}
	return name == "BOOL" || name == "BOOLEAN"
}

// boolValue reads text as PostgreSQL reads a boolean: true, yes, on or 1,
// false, no, off or 0, or a prefix only one of them starts with, in any
// case and with spaces around.
func boolValue(s string) (value, ok bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, b := range []struct {
		word  string
		least int
		value bool
	}{
		{"true", 1, true}, {"yes", 1, true}, {"on", 2, true}, {"1", 1, true},
		{"false", 1, false}, {"no", 1, false}, {"off", 2, false}, {"0", 1, false},
	} {
		if len(s) >= b.least && strings.HasPrefix(b.word, s) {
			return b.value, true
		}
	}
	return false, false
}

// truthy reports whether t is a true constant: TRUE, a number but 0, or,
// cast to boolean, a string that reads as true.
func truthy(t Token, toBool bool) bool {
	if word(t) == "TRUE" {
		return true
	}
	if toBool && t.Kind == String {
		v, ok := boolValue(DecodeQuoted(t.Text, Postgres))
		return ok && v
	}
	n, ok := number(t)
	return ok && n.Sign() != 0
}

// falsy reports whether t is a false constant, as truthy reads it.
func falsy(t Token, toBool bool) bool {
	if word(t) == "FALSE" {
		return true
	}
	if toBool && t.Kind == String {
		v, ok := boolValue(DecodeQuoted(t.Text, Postgres))
		return ok && !v
	}
	n, ok := number(t)
	return ok && n.Sign() == 0
}

func number(t Token) (*big.Rat, bool) {
	if t.Kind != Number {
		return nil, false
	}
	return new(big.Rat).SetString(t.Text)
}

// trueBetween reports whether "left [NOT] BETWEEN rest" holds of
// constants: 1 BETWEEN 0 AND 2.
func trueBetween(left, rest []Token, b *tautologyBudget) bool {
	if b.over() {
		return true
	}
	not := len(left) > 1 && word(left[len(left)-1]) == "NOT"
	if not {
		left = left[:len(left)-1]
	}
	symmetric := len(rest) > 0 && word(rest[0]) == "SYMMETRIC"
	if len(rest) > 0 && (symmetric || word(rest[0]) == "ASYMMETRIC") {
		rest = rest[1:]
	}
	and := topLevelIndex(rest, "AND")
	if and < 0 {
		return false
	}
	x, xok := constantNumber(left, b)
	lo, lok := constantNumber(rest[:and], b)
	hi, hok := constantNumber(rest[and+1:], b)
	if b.over() {
		return true
	}
	if !xok || !lok || !hok {
		return false
	}
	if symmetric && lo.Cmp(hi) > 0 {
		lo, hi = hi, lo
	}
	return (lo.Cmp(x) <= 0 && x.Cmp(hi) <= 0) != not
}

// trueIn reports whether "left [NOT] IN (list)" holds: the list holds
// left, as 1 IN (2, 1) or id IN (id), or, for NOT IN, only constants
// that differ from a constant left.
func trueIn(left, list []Token, b *tautologyBudget) bool {
	if b.over() {
		return true
	}
	not := len(left) > 1 && word(left[len(left)-1]) == "NOT"
	if not {
		left = left[:len(left)-1]
	}
	if len(list) < 3 || !isPunct(list[0], "(") || !isPunct(list[len(list)-1], ")") || !closes(list) {
		return false
	}
	left, _ = stripCasts(left, b)
	if b.over() {
		return true
	}
	if len(left) == 1 && word(left[0]) == "NULL" {
		return false // NULL IN (...) is NULL, never true
	}
	inner := list[1 : len(list)-1]
	for _, item := range splitTopLevel(inner, depths(inner), func(i int) bool { return isPunct(inner[i], ",") }) {
		item, _ := stripCasts(item, b)
		if b.over() {
			return true
		}
		same := sameTokens(left, item) || sameColumn(left, item) || constantsCompare(left, item, "=")
		switch {
		case !not && same:
			return true
		case not && (same || !constantsCompare(left, item, "<>")):
			return false
		}
	}
	return not
}

// trueIsNull reports whether "left IS [NOT] NULL" holds of a constant:
// NULL IS NULL, 1 IS NOT NULL.
func trueIsNull(left, rest []Token, b *tautologyBudget) bool {
	if b.over() {
		return true
	}
	left, _ = stripCasts(left, b)
	if b.over() {
		return true
	}
	not := len(rest) > 0 && word(rest[0]) == "NOT"
	if not {
		rest = rest[1:]
	}
	if len(left) != 1 || len(rest) != 1 || word(rest[0]) != "NULL" {
		return false
	}
	if not {
		_, isNumber := number(left[0])
		return isNumber || word(left[0]) == "TRUE" || word(left[0]) == "FALSE"
	}
	return word(left[0]) == "NULL"
}

// constantNumber is the number toks hold, read through casts.
func constantNumber(toks []Token, b *tautologyBudget) (*big.Rat, bool) {
	v, _ := stripCasts(toks, b)
	if b.over() || len(v) != 1 {
		return nil, false
	}
	return number(v[0])
}

// sameColumn reports whether one side names a column by its qualified
// name and the other by its name alone, as t.id and id: in an UPDATE's or
// a DELETE's WHERE the bare name is the same column, or the server
// rejects it as ambiguous.
func sameColumn(a, b []Token) bool {
	if len(a) < len(b) {
		a, b = b, a
	}
	if len(b) != 1 || len(a) < 3 || len(a)%2 == 0 || !sameTokens(a[len(a)-1:], b) {
		return false
	}
	for i, t := range a {
		name := t.Kind == Identifier || t.Kind == QuotedIdent || t.Kind == Keyword
		if i%2 == 0 && !name || i%2 == 1 && !isPunct(t, ".") {
			return false
		}
	}
	return true
}

// sameTokens reports whether two runs of tokens read alike: the same
// column, or the same value.
func sameTokens(a, b []Token) bool {
	return slices.EqualFunc(a, b, func(x, y Token) bool { return x.Kind == y.Kind && x.Text == y.Text })
}

// constantsCompare reports whether two different constants compare true
// by op: 1 <> 2, 'a' != 'b'.
func constantsCompare(a, b []Token, op string) bool {
	if len(a) != 1 || len(b) != 1 {
		return false
	}
	x, xok := number(a[0])
	y, yok := number(b[0])
	switch {
	case xok && yok:
		c := x.Cmp(y)
		switch op {
		case "<>", "!=":
			return c != 0
		case "=", "==":
			return c == 0
		case "<":
			return c < 0
		case ">":
			return c > 0
		case "<=":
			return c <= 0
		case ">=":
			return c >= 0
		}
	case a[0].Kind == String && b[0].Kind == String:
		return op == "<>" || op == "!="
	}
	return false
}
