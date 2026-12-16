package decode

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Python's values while unpickling: a list, a dict, a set or an object
// are changed after they are made, and may be shared, so they are
// pointers until the value is whole.
type (
	pyList   struct{ items []any }
	pyDict   struct{ keys, values []any }
	pySet    struct{ items []any }
	pyGlobal struct{ module, name string }
	pyObject struct {
		class string
		args  any
		state any
	}
)

// pyMark is a mark on the unpickler's stack.
type pyMark struct{}

// pickleMachine is the unpickler's state: its stack, its memo and the
// bytes its _codecs.encode reductions have made so far.
type pickleMachine struct {
	r       *reader
	stack   []any
	memo    map[int64]any
	encoded int
}

// decodePickle reads a pickle as the values it holds, never running the
// code it names: an object is its class with its arguments and state.
func decodePickle(b []byte) (any, error) {
	m := &pickleMachine{r: &reader{b: b}, memo: map[int64]any{}}
	for {
		op, err := m.r.byte()
		if err != nil {
			return nil, err
		}
		if op == '.' { // STOP
			return m.stop()
		}
		if err := m.step(op); err != nil {
			return nil, err
		}
	}
}

func (m *pickleMachine) step(op byte) error {
	switch op {
	case 0x80, 0x95, '(', '0', '1', '2', 'N', 0x88, 0x89:
		return m.control(op)
	case 'I', 'J', 'K', 'M', 'L', 0x8a, 0x8b, 'F', 'G':
		return m.numbers(op)
	case 'S', 'T', 'U', 'B', 'C', 0x8e, 0x96, 'V', 'X', 0x8c, 0x8d:
		return m.texts(op)
	case ']', 'l', 'a', 'e', ')', 't', 0x85, 0x86, 0x87, '}', 'd', 's', 'u', 0x8f, 0x90, 0x91:
		return m.containers(op)
	case 'p', 'q', 'r', 0x94, 'g', 'h', 'j':
		return m.memoOps(op)
	case 'c', 0x93, 'R', 0x81, 0x92, 'b', 'P', 'Q', 0x82, 0x83, 0x84:
		return m.objects(op)
	default:
		return fmt.Errorf("0x%02x is not an opcode of pickle", op)
	}
}

func (m *pickleMachine) push(v any) {
	m.stack = append(m.stack, v)
}

func (m *pickleMachine) pop() (any, error) {
	if len(m.stack) == 0 {
		return nil, errors.New("the pickle takes from an empty stack")
	}
	v := m.stack[len(m.stack)-1]
	m.stack = m.stack[:len(m.stack)-1]
	return v, nil
}

func (m *pickleMachine) popMark() ([]any, error) {
	for i := len(m.stack) - 1; i >= 0; i-- {
		if _, ok := m.stack[i].(pyMark); ok {
			items := append([]any(nil), m.stack[i+1:]...)
			m.stack = m.stack[:i]
			return items, nil
		}
	}
	return nil, errors.New("the pickle takes to a mark it never set")
}

func (m *pickleMachine) top() (any, error) {
	if len(m.stack) == 0 {
		return nil, errors.New("the pickle reads an empty stack")
	}
	return m.stack[len(m.stack)-1], nil
}

func (m *pickleMachine) line() (string, error) {
	s, err := m.r.until('\n')
	return strings.TrimSuffix(s, "\r"), err
}

// le reads a number of n bytes: pickle's numbers are little-endian.
func (m *pickleMachine) le(n int) (uint64, error) {
	b, err := m.r.take(n)
	if err != nil {
		return 0, err
	}
	var v uint64
	for i := n - 1; i >= 0; i-- {
		v = v<<8 | uint64(b[i])
	}
	return v, nil
}

// sized reads bytes after their length, of n bytes.
func (m *pickleMachine) sized(n int) ([]byte, error) {
	size, err := m.le(n)
	if err != nil {
		return nil, err
	}
	if size > uint64(len(m.r.b)-m.r.pos) {
		return nil, errTruncated
	}
	return m.r.take(int(size))
}

func (m *pickleMachine) stop() (any, error) {
	v, err := m.pop()
	if err != nil {
		return nil, err
	}
	if err := m.r.done(); err != nil {
		return nil, err
	}
	w := newWalk()
	w.names = &m.r.names
	return plain(v, w)
}

// control handles the protocol, the frame, the marks and the constants.
func (m *pickleMachine) control(op byte) error {
	switch op {
	case 0x80: // PROTO
		if _, err := m.r.byte(); err != nil {
			return err
		}
	case 0x95: // FRAME
		if _, err := m.r.take(8); err != nil {
			return err
		}
	case '(':
		m.push(pyMark{})
	case '0':
		if _, err := m.pop(); err != nil {
			return err
		}
	case '1':
		if _, err := m.popMark(); err != nil {
			return err
		}
	case '2':
		v, err := m.top()
		if err != nil {
			return err
		}
		m.push(v)
	case 'N':
		m.push(nil)
	case 0x88:
		m.push(true)
	case 0x89:
		m.push(false)
	}
	return nil
}

func (m *pickleMachine) numbers(op byte) error {
	switch op {
	case 'I':
		s, err := m.line()
		if err != nil {
			return err
		}
		switch s {
		case "01":
			m.push(true)
		case "00":
			m.push(false)
		default:
			n, err := strconv.ParseInt(s, 10, 64)
			if err != nil {
				return err
			}
			m.push(n)
		}
	case 'J':
		v, err := m.le(4)
		if err != nil {
			return err
		}
		m.push(int64(int32(v)))
	case 'K':
		v, err := m.r.byte()
		if err != nil {
			return err
		}
		m.push(int64(v))
	case 'M':
		v, err := m.le(2)
		if err != nil {
			return err
		}
		m.push(int64(v))
	case 'L':
		s, err := m.line()
		if err != nil {
			return err
		}
		if len(s) > maxDigits {
			return fmt.Errorf("a number of more than %d digits", maxDigits)
		}
		n, ok := new(big.Int).SetString(strings.TrimSuffix(s, "L"), 10)
		if !ok {
			return fmt.Errorf("%q is not a number", s)
		}
		m.push(bigValue(n))
	case 0x8a, 0x8b: // LONG1, LONG4
		size := 1
		if op == 0x8b {
			size = 4
		}
		b, err := m.sized(size)
		if err != nil {
			return err
		}
		if len(b) > maxDigits/2 {
			return fmt.Errorf("a number of more than %d bytes", maxDigits/2)
		}
		m.push(bigValue(littleSigned(b)))
	case 'F':
		s, err := m.line()
		if err != nil {
			return err
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return err
		}
		m.push(floatValue(f))
	case 'G':
		v, err := m.r.uint(8)
		if err != nil {
			return err
		}
		m.push(floatValue(math.Float64frombits(v)))
	}
	return nil
}

func (m *pickleMachine) texts(op byte) error {
	switch op {
	case 'S':
		s, err := m.line()
		if err != nil {
			return err
		}
		u, err := strconv.Unquote(pyQuoted(s))
		if err != nil {
			return fmt.Errorf("the string %s: %w", s, err)
		}
		m.push(bytesValue(u))
	case 'T', 'U', 'B', 'C', 0x8e, 0x96: // strings of Python 2, bytes, bytearray
		var size int
		switch op {
		case 'U', 'C':
			size = 1
		case 'T', 'B':
			size = 4
		default:
			size = 8
		}
		b, err := m.sized(size)
		if err != nil {
			return err
		}
		m.push(bytesValue(b))
	case 'V':
		s, err := m.line()
		if err != nil {
			return err
		}
		m.push(rawUnicode(s))
	case 'X', 0x8c, 0x8d: // BINUNICODE, SHORT_BINUNICODE, BINUNICODE8
		size := 4
		switch op {
		case 0x8c:
			size = 1
		case 0x8d:
			size = 8
		}
		b, err := m.sized(size)
		if err != nil {
			return err
		}
		if !utf8.Valid(b) {
			return errors.New("a string that is not UTF-8")
		}
		m.push(string(b))
	}
	return nil
}

func (m *pickleMachine) containers(op byte) error {
	switch op {
	case ']':
		m.push(&pyList{})
	case 'l':
		items, err := m.popMark()
		if err != nil {
			return err
		}
		m.push(&pyList{items: items})
	case 'a', 'e':
		return m.appendTo(op)
	case ')':
		m.push([]any{})
	case 't':
		items, err := m.popMark()
		if err != nil {
			return err
		}
		m.push(items)
	case 0x85, 0x86, 0x87: // TUPLE1, TUPLE2, TUPLE3
		n := int(op - 0x84)
		if len(m.stack) < n {
			return errors.New("the pickle takes from an empty stack")
		}
		items := append([]any(nil), m.stack[len(m.stack)-n:]...)
		m.stack = append(m.stack[:len(m.stack)-n], items)
	case '}':
		m.push(&pyDict{})
	case 'd':
		items, err := m.popMark()
		if err != nil {
			return err
		}
		d := &pyDict{}
		if err := d.add(items); err != nil {
			return err
		}
		m.push(d)
	case 's', 'u':
		return m.setItems(op)
	case 0x8f:
		m.push(&pySet{})
	case 0x90:
		items, err := m.popMark()
		if err != nil {
			return err
		}
		t, err := m.top()
		if err != nil {
			return err
		}
		s, ok := t.(*pySet)
		if !ok {
			return fmt.Errorf("ADDITEMS to a %T", t)
		}
		s.items = append(s.items, items...)
	case 0x91:
		items, err := m.popMark()
		if err != nil {
			return err
		}
		m.push(&pySet{items: items})
	}
	return nil
}

// appendTo handles APPEND ('a') and APPENDS ('e').
func (m *pickleMachine) appendTo(op byte) error {
	var items []any
	if op == 'a' {
		v, err := m.pop()
		if err != nil {
			return err
		}
		items = []any{v}
	} else {
		var err error
		if items, err = m.popMark(); err != nil {
			return err
		}
	}
	t, err := m.top()
	if err != nil {
		return err
	}
	switch c := t.(type) {
	case *pyList:
		c.items = append(c.items, items...)
	case *pyObject:
		// A list's subclass: its items, kept as its state.
		c.state = appendItems(c.state, items)
	default:
		return fmt.Errorf("APPEND to a %T", t)
	}
	return nil
}

// setItems handles SETITEM ('s') and SETITEMS ('u').
func (m *pickleMachine) setItems(op byte) error {
	var items []any
	if op == 's' {
		v, err := m.pop()
		if err != nil {
			return err
		}
		k, err := m.pop()
		if err != nil {
			return err
		}
		items = []any{k, v}
	} else {
		var err error
		if items, err = m.popMark(); err != nil {
			return err
		}
	}
	t, err := m.top()
	if err != nil {
		return err
	}
	switch c := t.(type) {
	case *pyDict:
		return c.add(items)
	case *pyObject:
		d, _ := c.state.(*pyDict)
		if d == nil {
			d = &pyDict{}
			c.state = d
		}
		return d.add(items)
	default:
		return fmt.Errorf("SETITEM on a %T", t)
	}
}

func (m *pickleMachine) memoOps(op byte) error {
	switch op {
	case 'p', 'q', 'r', 0x94: // PUT, BINPUT, LONG_BINPUT, MEMOIZE
		var key int64
		switch op {
		case 'p':
			s, err := m.line()
			if err != nil {
				return err
			}
			if key, err = strconv.ParseInt(s, 10, 64); err != nil {
				return err
			}
		case 'q':
			v, err := m.r.byte()
			if err != nil {
				return err
			}
			key = int64(v)
		case 'r':
			v, err := m.le(4)
			if err != nil {
				return err
			}
			key = int64(v)
		default:
			key = int64(len(m.memo))
		}
		v, err := m.top()
		if err != nil {
			return err
		}
		m.memo[key] = v
	case 'g', 'h', 'j': // GET, BINGET, LONG_BINGET
		var key int64
		switch op {
		case 'g':
			s, err := m.line()
			if err != nil {
				return err
			}
			if key, err = strconv.ParseInt(s, 10, 64); err != nil {
				return err
			}
		case 'h':
			v, err := m.r.byte()
			if err != nil {
				return err
			}
			key = int64(v)
		default:
			v, err := m.le(4)
			if err != nil {
				return err
			}
			key = int64(v)
		}
		v, ok := m.memo[key]
		if !ok {
			return fmt.Errorf("the pickle reads %d, which it never kept", key)
		}
		m.push(v)
	}
	return nil
}

func (m *pickleMachine) objects(op byte) error {
	switch op {
	case 'c':
		module, err := m.line()
		if err != nil {
			return err
		}
		name, err := m.line()
		if err != nil {
			return err
		}
		m.push(pyGlobal{module, name})
	case 0x93: // STACK_GLOBAL
		name, err := m.pop()
		if err != nil {
			return err
		}
		module, err := m.pop()
		if err != nil {
			return err
		}
		m.push(pyGlobal{m.r.names.name(module), m.r.names.name(name)})
	case 'R', 0x81, 0x92: // REDUCE, NEWOBJ, NEWOBJ_EX
		if op == 0x92 {
			if _, err := m.pop(); err != nil { // the keyword arguments
				return err
			}
		}
		args, err := m.pop()
		if err != nil {
			return err
		}
		callable, err := m.pop()
		if err != nil {
			return err
		}
		v, err := construct(className(callable, &m.r.names), args, &m.encoded)
		if err != nil {
			return err
		}
		m.push(v)
	case 'b': // BUILD
		state, err := m.pop()
		if err != nil {
			return err
		}
		t, err := m.top()
		if err != nil {
			return err
		}
		if o, ok := t.(*pyObject); ok {
			o.state = state
		}
	case 'P', 'Q', 0x82, 0x83, 0x84: // persistent IDs and extensions
		return errors.New("the pickle refers to objects outside it, which only its program can read")
	}
	return nil
}
