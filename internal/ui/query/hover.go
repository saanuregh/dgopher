package query

import (
	"fmt"
	"slices"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
	code "github.com/egoist/mygo/ui/editor"
)

// hoverKind is what a name under the pointer names.
type hoverKind uint8

const (
	hoverTable hoverKind = iota + 1
	hoverColumn
	hoverColumns // a column of more than one of the statement's tables
	hoverRoutine
	hoverFunction
	hoverParam
	hoverStar
	hoverDerived // a CTE, or a subquery's alias
)

// hoverTarget is what the text at an offset names, as a card shows it.
type hoverTarget struct {
	kind       hoverKind
	start, end int
	obj        db.Object // a table, or the table of a column
	alias      string    // the alias the statement gives obj
	col        db.Column
	tables     []string // the tables a hoverColumns column is in
	item       db.Item
	fn         string
	args       int    // the arguments of a function's call
	param      string // a parameter's key
	refs       []sqltext.TableRef
	derived    derivedTable
	used       map[string]bool // a table's columns the statement names
}

// String describes the target, for tests.
func (h hoverTarget) String() string {
	switch h.kind {
	case hoverTable:
		if h.alias != "" {
			return "table " + h.obj.Name + " as " + h.alias
		}
		return "table " + h.obj.Name
	case hoverColumn:
		return "column " + h.obj.Name + "." + h.col.Name
	case hoverColumns:
		return "column " + h.col.Name + " in " + strings.Join(h.tables, ", ")
	case hoverRoutine:
		return "routine " + h.item.Name
	case hoverFunction:
		return "function " + h.fn
	case hoverParam:
		return "parameter " + h.param
	case hoverStar:
		return "star"
	case hoverDerived:
		return "derived " + h.derived.name + ": " + strings.Join(h.derived.columns, ", ")
	}
	return "none"
}

// derivedTable is a table a statement makes itself: a CTE, or a
// subquery in FROM with its alias.
type derivedTable struct {
	name    string
	cte     bool
	columns []string
	at      int // where its name is defined
}

// hover answers the editor's question about the text at off: a card of
// what it names, or nothing.
func (q *Tab) hover(r code.HoverRequest) {
	off := r.Offset
	target, ok := q.hoverTarget(off)
	if !ok {
		return
	}
	if target.kind == hoverTable {
		target.used = q.usedNames(target.start)
	}
	key := fmt.Sprintf("editor:%p:%d:%d", q, target.start, target.end)
	q.Editor.State.ShowHover(target.start, target.end, "", func(c *ui.Context) {
		widgets.CardContent(c, key, func() { q.Editor.State.Run(code.Cancel) }, func(c *ui.Context, card *widgets.Card) {
			q.hoverCard(c, card, target)
		})
	})
}

// lexedText is the editor's text read once for each version: its
// significant tokens and its statements, which hovers and links, asked
// each frame while Cmd is held, read again and again.
type lexedText struct {
	version uint64
	dialect sqltext.Dialect
	split   sqltext.SplitOptions
	read    bool
	toks    []sqltext.Token
	stmts   []sqltext.Statement
}

func (q *Tab) lexed() *lexedText {
	e := q.Editor
	l := &q.lexedText
	if v := e.State.Buffer.Version(); !l.read || l.version != v || l.dialect != e.Dialect || l.split != e.SplitOptions {
		text := e.Text()
		*l = lexedText{version: v, dialect: e.Dialect, split: e.SplitOptions, read: true,
			stmts: sqltext.SplitWith(text, e.Dialect, e.SplitOptions)}
		for _, t := range sqltext.Tokenize(text, e.Dialect) {
			if t.Kind != sqltext.Whitespace && t.Kind != sqltext.Comment {
				l.toks = append(l.toks, t)
			}
		}
	}
	return l
}

// statementTokens are the significant tokens of the statement around off.
func (q *Tab) statementTokens(off int) []sqltext.Token {
	l := q.lexed()
	start, end := 0, len(q.Editor.Text())
	if i := slices.IndexFunc(l.stmts, func(s sqltext.Statement) bool { return off >= s.Start && off <= s.End }); i >= 0 {
		start, end = l.stmts[i].Start, max(l.stmts[i].End, off)
	}
	lo, _ := slices.BinarySearchFunc(l.toks, start, func(t sqltext.Token, at int) int { return t.Start - at })
	hi := lo
	for hi < len(l.toks) && l.toks[hi].End <= end {
		hi++
	}
	return l.toks[lo:hi]
}

// linkAt is the link holding off while Cmd is held: a name the catalog
// or the statement knows, which a click opens.
func (q *Tab) linkAt(off int) (start, end int, ok bool) {
	// Asked in each frame Cmd is held: worked out again only as the
	// pointer or the text moves.
	l := &q.lastLink
	if v := q.Editor.State.Buffer.Version(); !l.asked || l.off != off || l.version != v {
		*l = linkAsked{asked: true, off: off, version: v}
		if h, found := q.hoverTarget(off); found {
			switch h.kind {
			case hoverTable, hoverColumn, hoverRoutine, hoverDerived:
				l.start, l.end, l.ok = h.start, h.end, true
			}
		}
	}
	return l.start, l.end, l.ok
}

// linkAsked is the link linkAt last found, at an offset of a version of
// the text.
type linkAsked struct {
	asked, ok       bool
	off, start, end int
	version         uint64
}

// openLink opens what the link at off names: a CTE's or a subquery's
// definition in the text, else what Go to Definition opens.
func (q *Tab) openLink(off int) {
	if h, ok := q.hoverTarget(off); ok && h.kind == hoverDerived {
		q.GoTo(h.derived.at)
		return
	}
	q.GoTo(off)
	q.goToDefinition()
}
