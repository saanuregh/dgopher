package decode

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// maxEncoded is how many bytes the _codecs.encode reductions of one
// pickle make together at most: each copies its text, which the memo may
// hand to any number of them.
const maxEncoded = 64 << 20

// construct makes the value a class makes of its arguments: the values
// of the classes the older protocols write bytes, sets and ordered dicts
// with, else an object of the class. encoded counts the bytes made.
func construct(class string, args any, encoded *int) (any, error) {
	list, _ := args.([]any)
	switch class {
	case "_codecs.encode":
		// Bytes, of protocol 0 to 2: their Latin-1 text.
		if len(list) == 2 {
			if s, ok := list[0].(string); ok && list[1] == "latin1" {
				if *encoded += len(s); *encoded > maxEncoded {
					return nil, fmt.Errorf("the pickle makes more than %d MB of bytes", maxEncoded>>20)
				}
				b := make([]byte, 0, len(s))
				for _, r := range s {
					b = append(b, byte(r))
				}
				return bytesValue(b), nil
			}
		}
	case "builtins.set", "__builtin__.set", "builtins.frozenset", "__builtin__.frozenset":
		if len(list) == 1 {
			if l, ok := list[0].(*pyList); ok {
				return &pySet{items: l.items}, nil
			}
		}
	case "collections.OrderedDict":
		if len(list) == 0 {
			return &pyDict{}, nil
		}
	}
	return &pyObject{class: class, args: args}, nil
}

func (d *pyDict) add(items []any) error {
	if len(items)%2 != 0 {
		return errors.New("a dict's keys without their values")
	}
	for i := 0; i < len(items); i += 2 {
		d.keys, d.values = append(d.keys, items[i]), append(d.values, items[i+1])
	}
	return nil
}

func appendItems(state any, items []any) any {
	l, _ := state.(*pyList)
	if l == nil {
		l = &pyList{}
	}
	l.items = append(l.items, items...)
	return l
}

func className(v any, n *names) string {
	if g, ok := v.(pyGlobal); ok {
		return n.name(g.module, ".", g.name)
	}
	return n.name(v)
}

// plain turns the unpickled values into those JSON writes: a list, a set
// or a tuple as an array, a dict as an object, an object as its class with
// its arguments and state; a value inside itself as a mark of it. Values
// shared count each time they show, up to maxValues and maxDepth.
func plain(v any, w *walk) (any, error) {
	if w.depth > maxDepth {
		return nil, errTooDeep
	}
	w.depth++
	defer func() { w.depth-- }()
	// Only a pointer can be around itself, and a slice is not a map's key.
	var self any
	switch v.(type) {
	case *pyList, *pyDict, *pySet, *pyObject:
		self = v
	}
	recursive, err := w.enter(self)
	if err != nil {
		return nil, err
	}
	switch x := v.(type) {
	case *pyList, *pyDict, *pySet, *pyObject:
		if recursive {
			return "<recursion>", nil
		}
		w.onPath[x] = true
		defer delete(w.onPath, x)
	}
	items := func(vs []any) ([]any, error) {
		out := make([]any, len(vs))
		for i, item := range vs {
			var err error
			if out[i], err = plain(item, w); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	switch x := v.(type) {
	case *pyList:
		return items(x.items)
	case *pySet:
		return items(x.items)
	case []any:
		return items(x)
	case *pyDict:
		m := &orderedMap{}
		for i, k := range x.keys {
			key, err := plain(k, w)
			if err != nil {
				return nil, err
			}
			value, err := plain(x.values[i], w)
			if err != nil {
				return nil, err
			}
			m.set(w.names.keyString(key), value)
		}
		return m, nil
	case *pyObject:
		m := &orderedMap{}
		m.set("__class", x.class)
		if args, ok := x.args.([]any); !ok || len(args) > 0 {
			a, err := plain(x.args, w)
			if err != nil {
				return nil, err
			}
			m.set("args", a)
		}
		if x.state != nil {
			s, err := plain(x.state, w)
			if err != nil {
				return nil, err
			}
			m.set("state", s)
		}
		return m, nil
	case pyGlobal:
		return w.names.name("<", x.module, ".", x.name, ">"), nil
	}
	return v, nil
}

// maxDigits is how long a number may be, as Python limits its text:
// longer ones convert slowly.
const maxDigits = 4300

// littleSigned reads a little-endian two's-complement number.
func littleSigned(b []byte) *big.Int {
	be := make([]byte, len(b))
	for i, c := range b {
		be[len(b)-1-i] = c
	}
	n := new(big.Int).SetBytes(be)
	if len(b) > 0 && b[len(b)-1]&0x80 != 0 {
		n.Sub(n, new(big.Int).Lsh(big.NewInt(1), uint(8*len(b))))
	}
	return n
}

// bigValue is a number as JSON writes it: an int64 where it fits, else
// its digits, which JSON's numbers would round.
func bigValue(n *big.Int) any {
	if n.IsInt64() {
		return n.Int64()
	}
	return n.String()
}

// floatValue is a float as JSON writes it: infinities and NaN as text.
func floatValue(f float64) any {
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return strconv.FormatFloat(f, 'g', -1, 64)
	}
	return f
}

// pyQuoted turns a Python string literal, 'x' or "x", into Go's.
func pyQuoted(s string) string {
	if len(s) < 2 || (s[0] != '\'' && s[0] != '"') || s[len(s)-1] != s[0] {
		return ""
	}
	quote := s[0]
	inner := s[1 : len(s)-1]
	var b strings.Builder
	b.Grow(len(s))
	b.WriteByte('"')
	for i := 0; i < len(inner); i++ {
		switch inner[i] {
		case '\\':
			if i+1 >= len(inner) {
				return ""
			}
			i++
			if inner[i] == '\'' {
				b.WriteByte('\'')
			} else {
				b.WriteByte('\\')
				b.WriteByte(inner[i])
			}
		case quote:
			return ""
		case '"':
			b.WriteString(`\"`)
		default:
			b.WriteByte(inner[i])
		}
	}
	b.WriteByte('"')
	return b.String()
}

// rawUnicode reads Python's raw-unicode-escape: \uXXXX and \UXXXXXXXX
// escapes, other bytes as Latin-1.
func rawUnicode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && (s[i+1] == 'u' || s[i+1] == 'U') {
			n := 4
			if s[i+1] == 'U' {
				n = 8
			}
			if i+2+n <= len(s) {
				if r, err := strconv.ParseUint(s[i+2:i+2+n], 16, 32); err == nil {
					b.WriteRune(rune(r))
					i += 1 + n
					continue
				}
			}
		}
		b.WriteRune(rune(s[i]))
	}
	return b.String()
}
