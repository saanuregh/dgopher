package dataview

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"dgopher/internal/db"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// gridCards holds the cell and column header hover-card state and callbacks.
type gridCards struct {
	// hasRefPreview reports whether a column's cells point at rows of another
	// table, whose card fillRefPreview fills: the viewer's, of a table.
	hasRefPreview  func(col int) bool
	fillRefPreview func(card *widgets.Card, src *Source, row, col int, v any)
	// fillHeaderCard fills a column header's card, reporting false for a
	// column that is no table's: the viewer's.
	fillHeaderCard func(card *widgets.Card, col int) bool
	// cardCell and cardHeader are the cell and the column header whose
	// card was last asked for; cardCellSel wakes only the matching cell.
	cardCell               *ui.Signal[gridCell]
	cardCellSel            *ui.Selector[gridCell]
	cardHeader             *ui.Signal[int]
	cardAskVer             *ui.Signal[uint64]
	headerAskVer           *ui.Signal[uint64]
	cardCellVal            gridCell
	cardHeaderVal          int
	cardAsked, headerAsked bool
	// headerPressed is set while a header is pressed in the frame, which
	// is no cell's Alt+click; suppressNextSort suppresses the sort change
	// triggered by Alt+clicking a column header.
	headerPressed    bool
	suppressNextSort bool
	cardRead         cellCardRead
}

func (g *Grid) showCellCard(data, col int) {
	cell := gridCell{data, col}
	g.cardCellVal = cell
	g.cardAsked = true
	g.cardCell.Set(cell)
	g.cardAskVer.Set(g.cardAskVer.Peek() + 1)
}

func (g *Grid) showHeaderCard(col int) {
	g.cardHeaderVal = col
	g.headerAsked = true
	g.cardHeader.Set(col)
	g.headerAskVer.Set(g.headerAskVer.Peek() + 1)
}

// cellCardKind is what a cell's card shows, by what its value is.
type cellCardKind uint8

const (
	cardNone cellCardKind = iota
	cardJSON
	cardRef // the row a foreign key points at
	cardTime
	cardText
	cardValue // a plain value, whole, with its column
)

func (k cellCardKind) String() string {
	return [...]string{"none", "json", "ref", "time", "text", "value"}[k]
}

// cellCardOf is the card of a cell with value v of a column, clipped
// when its text is wider than the cell: a JSON document's, a time's, or
// a long or cut text's; none for a value the cell shows whole.
func cellCardOf(v any, name, typ string, clipped bool) cellCardKind {
	lowerType := strings.ToLower(typ)
	switch x := v.(type) {
	case nil:
		return cardNone
	case time.Time:
		return cardTime
	case int64:
		if unixLike(x) && timeName(name) {
			return cardTime
		}
		return cardNone
	case int, int32, float64, float32, bool:
		return cardNone
	}
	s, ok := v.(string)
	if !ok {
		if t, ok := v.(db.Typed); ok {
			s = string(t)
		} else if b, ok := v.([]byte); ok && utf8.Valid(b) {
			s = string(b)
		} else {
			return cardNone
		}
	}
	if isJSONDocument(s) {
		return cardJSON
	}
	// A date kept as text, as SQLite keeps them, in a column named as one.
	if timeName(name) && s != "" {
		if _, _, ok := parseDateText(s, true); ok {
			return cardTime
		}
	}
	if dateType(lowerType) != "" {
		if _, _, ok := parseDateText(s, dateType(lowerType) == "datetime"); ok && s != "" {
			return cardTime
		}
	}
	if clipped || utf8.RuneCountInString(s) > cellTextRunes || strings.ContainsAny(s, "\r\n") {
		return cardText
	}
	return cardNone
}

// cellTextRunes is how many runes of a value a cell shows at most.
const cellTextRunes = 200

// unixLike reports whether n reads as a time since 1970 in seconds or
// milliseconds, between 2001 and 2100.
func unixLike(n int64) bool {
	return n >= 1e9 && n < 4.1e9 || n >= 1e12 && n < 4.1e12
}

// timeName reports whether a column's name says it holds times.
func timeName(name string) bool {
	n := strings.ToLower(name)
	for _, suffix := range []string{"_at", "_time", "time", "timestamp", "_ts", "_date", "date", "_on"} {
		if strings.HasSuffix(n, suffix) {
			return true
		}
	}
	return false
}

// jsonNode is a node of a JSON document, its keys in their order.
type jsonNode struct {
	key      string // its key in an object, "" else
	index    int    // its place in an array, -1 else
	kind     byte   // '{', '[', or 0 for a scalar
	scalar   string // a scalar as JSON writes it
	children []*jsonNode
	// parent is the node holding it; id tells it from the document's
	// others, by its path; label is its key, quoted, or its place.
	parent    *jsonNode
	id, label string
}

// path is the keys and places leading to the node from the document's
// top, as JSONPath takes them.
func (n *jsonNode) path() []any {
	var out []any
	for ; n.parent != nil; n = n.parent {
		if n.index >= 0 {
			out = append(out, n.index)
		} else {
			out = append(out, n.key)
		}
	}
	slices.Reverse(out)
	return out
}

// parseJSON reads a JSON document, keeping its keys' order, which a Go
// map would lose.
func parseJSON(s string) (*jsonNode, error) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	n, err := readJSON(dec, nil, "", -1)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("text after the document")
	}
	return n, nil
}

// readJSON reads a node of a document, the key or the place (-1 for
// none) parent holds it at.
func readJSON(dec *json.Decoder, parent *jsonNode, key string, index int) (*jsonNode, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	n := &jsonNode{key: key, index: index, parent: parent}
	if parent != nil {
		n.label = strconv.Quote(key)
		if index >= 0 {
			n.label = strconv.Itoa(index)
		}
		n.id = parent.id + "\x00" + n.label
	}
	switch t := tok.(type) {
	case json.Delim:
		n.kind = byte(t)
		for i := 0; dec.More(); i++ {
			key := ""
			if t == '{' {
				k, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, _ = k.(string)
			}
			index := -1
			if t == '[' {
				index = i
			}
			child, err := readJSON(dec, n, key, index)
			if err != nil {
				return nil, err
			}
			n.children = append(n.children, child)
		}
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
	case string:
		b, _ := json.Marshal(t)
		n.scalar = string(b)
	case json.Number:
		n.scalar = t.String()
	case bool:
		n.scalar = strconv.FormatBool(t)
	case nil:
		n.scalar = "null"
	}
	return n, nil
}

// JSONPath writes the expression reading a JSON column at path, keys and
// array places, as the engine reads it; leaf says a scalar is read, as
// text, rather than a part of the document.
func JSONPath(engine db.Engine, column string, path []any, leaf bool) string {
	col := db.QuoteIfNeeded(db.DialectOf(engine), column)
	return db.JSONPathSQL(engine, col, path, leaf)
}

// jsonCardMax is the longest document a card shows as a tree; a longer
// one shows its start, the value editor the rest.
const jsonCardMax = 256 << 10

// jsonTreeHeight is the most a tree takes of its card before it scrolls.
const jsonTreeHeight = 240

// jsonCardLines is how many lines of a tree a card shows at most.
const jsonCardLines = 400

// gridCell is a cell of a grid's rows: its row, as Source.Rows holds
// it, and its column.
type gridCell struct{ data, col int }

// cellCardRead is what the grid last worked out of the cell with a card:
// read again only when the cell, its value or its width changes, not in
// each frame the pointer is on it.
type cellCardRead struct {
	cell  gridCell
	value string
	width float32
	font  float32
	kind  cellCardKind
}

// cellCard gives a cell its card, when its value has more to show than
// the cell does, asked for by Alt+click or the cell's menu: the pointer
// crosses cells all the time, so none opens on a rest. Only the cell
// asked for does any work.
func (g *Grid) cellCard(a Host, src *Source, box ui.Element, data, col int) {
	cell := gridCell{data, col}
	ui.Show(func() bool { return g.cardCellSel.Is(cell) }, func() {
		c := ui.Current()
		if g.editing.Peek() != nil || g.isMasked(col) {
			return
		}
		v, _ := g.value(src, data, col)
		if v == unset || v == db.Default {
			return
		}
		name, typ := src.Cols[col].Name, src.Cols[col].Type
		text := a.Settings().ViewFormat.Format(v)
		if t, ok := v.(db.Typed); ok {
			text = string(t)
		} else if s, ok := v.(string); ok {
			text = s
		}
		shown := ""
		if v != nil {
			sv := v
			if typed, ok := sv.(db.Typed); ok {
				sv = string(typed)
			}
			shown = cellText(a.Settings().ViewFormat.Format(sv), cellTextRunes)
		}
		width := box.Bounds().W
		fontSize := widgets.ScaleDIP(ui.Untrack(c.Theme), a.Settings().GridFontSize())
		r := &g.cardRead
		if r.cell != cell || r.value != text || r.width != width || r.font != fontSize {
			tw := c.ShapeText(shown, style.FontSize(fontSize), 0).Width
			*r = cellCardRead{cell: cell, value: text, width: width, font: fontSize, kind: cellCardOf(v, name, typ, width > 0 && tw > width-4)}
			if r.kind != cardJSON && g.hasRefPreview != nil && g.hasRefPreview(col) {
				r.kind = cardRef
			}
			if r.kind == cardNone {
				r.kind = cardValue // every cell has a card, asked for
			}
		}
		if r.kind == cardNone {
			g.cardAsked = false
			return
		}
		kind := r.kind
		key := fmt.Sprintf("cell:%p:%d:%d", g, data, col)
		o := widgets.CardOptions{Place: widgets.PlaceBelow, Wide: kind == cardJSON || kind == cardText, OnRequest: true}
		widgets.HoverCard(box, widgets.CardGrid, key, o, func(card *widgets.Card) {
			ui.Dynamic(func() {
				g.editVer.Get()
				g.rowsVer.Get()
				a.TrackSettings()
				if col < 0 || col >= len(src.Cols) || data < 0 || data >= len(src.Rows) {
					return
				}
				curV, _ := g.value(src, data, col)
				if curV == unset || curV == db.Default {
					return
				}
				curName, curTyp := src.Cols[col].Name, src.Cols[col].Type
				curText := a.Settings().ViewFormat.Format(curV)
				if t, ok := curV.(db.Typed); ok {
					curText = string(t)
				} else if s, ok := curV.(string); ok {
					curText = s
				}
				curKind := cellCardOf(curV, curName, curTyp, kind == cardText)
				if curKind != cardJSON && g.hasRefPreview != nil && g.hasRefPreview(col) {
					curKind = cardRef
				}
				if curKind == cardNone {
					curKind = cardValue
				}
				switch curKind {
				case cardJSON:
					g.jsonCard(card, a, src, data, col, curText)
				case cardRef:
					g.fillRefPreview(card, src, data, col, curV)
				case cardTime:
					timeCard(card, a, curName, curTyp, curV)
				case cardText:
					g.textCard(card, a, src, data, col, curText)
				case cardValue:
					g.valueCard(card, a, src, data, col, curV, curText)
				}
			})
		})
		ui.Watch(g.cardAskVer.Get, func(_, _ uint64) {
			if g.cardAsked {
				g.cardAsked = false
				c.Post(func() { widgets.ShowCard(key) })
			}
		})
		if g.cardAsked {
			g.cardAsked = false
			c.Post(func() { widgets.ShowCard(key) })
		}
	})
}

// valueCard shows a plain value, whole, and its column.
func (g *Grid) valueCard(card *widgets.Card, a Host, src *Source, data, col int, v any, text string) {
	c := ui.Current()
	card.Header(widgets.IconColumns, widgets.ToneColumn, src.Cols[col].Name, db.ShortType(src.Cols[col].Type))
	card.Section(func() {
		if v == nil {
			ui.Text("NULL").Style(style.TextColor(func() style.Color { return widgets.PaletteFor(c).Null }), style.Italic(true))
			return
		}
		ui.Text(text).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody)).Selectable()
	})
	card.Actions(func(ac *widgets.CardActions) {
		if v != nil {
			ac.Copy("Copy", text)
		}
		ac.AnchoredButton("Open in Value Editor", func() {
			openValueEditor(a, g, src, data, col)
		})
	})
}

// textCard shows a long or cut text whole.
func (g *Grid) textCard(card *widgets.Card, a Host, src *Source, data, col int, text string) {
	card.Header(widgets.IconFile, widgets.ToneValue, src.Cols[col].Name,
		widgets.Count(utf8.RuneCountInString(text), "character")+lineCount(text))
	shown := text[:min(len(text), jsonCardMax)]
	card.Section(func() { ui.Text(shown).Selectable().Style(widgets.FontSize(widgets.TextBody)) })
	if len(shown) < len(text) {
		card.Note("The value goes on: the value editor shows it whole.")
	}
	card.Actions(func(ac *widgets.CardActions) {
		ac.Copy("Copy", text)
		ac.AnchoredButton("Open in Value Editor", func() {
			openValueEditor(a, g, src, data, col)
		})
	})
}

func lineCount(s string) string {
	if n := strings.Count(s, "\n") + 1; n > 1 {
		return " · " + strconv.Itoa(n) + " lines"
	}
	return ""
}

// jsonCard shows a JSON document as a tree, folding objects and arrays;
// a click on a key copies the expression reading it.
func (g *Grid) jsonCard(card *widgets.Card, a Host, src *Source, data, col int, text string) {
	name := src.Cols[col].Name
	// The document is read again, and its folds forgotten, when the cell
	// holds another, as rows read again.
	tree := widgets.Keep(card, "doc", func() jsonTree { return jsonTree{} })
	if len(text) <= jsonCardMax {
		tree.read(text, 0)
	} else {
		*tree = jsonTree{}
	}
	what := widgets.HumanBytes(int64(len(text)))
	if n := tree.node; n != nil {
		switch n.kind {
		case '{':
			what = "object · " + n.size() + " · " + what
		case '[':
			what = "array · " + n.size() + " · " + what
		}
	}
	card.Header(widgets.IconCode, widgets.ToneValue, name, what)
	const cardHeaderIndent = 30 // aligns hint text under the header title past its icon
	ui.Text(tree.hint).Style(style.TextColor(widgets.MutedColor()), style.Padding(widgets.Pad(0, widgets.SpaceMD, widgets.SpaceSM, 0)), style.PaddingStart(cardHeaderIndent))
	if tree.node == nil {
		card.Section(func() {
			ui.Text(text[:min(len(text), 4096)]).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall)).Selectable()
		})
		card.Note("Too long to show here: the value editor shows it whole.")
	} else {
		// The tree scrolls in its own box, the header and the buttons
		// staying in view.
		card.Section(func() {
			ui.ScrollView().Style(style.MaxHeight(jsonTreeHeight)).Children(func() {
				tree.view(g.SQLOpts.Engine, name, jsonCardLines)
			})
		})
		ui.Show(func() bool { return tree.truncated(jsonCardLines) }, func() {
			card.Note("The document goes on: the value editor shows it whole.")
		})
	}
	card.Actions(func(ac *widgets.CardActions) {
		ac.Copy("Copy", text)
		ac.CopyFunc("Copy Pretty", func() string { return PrettyValue(text) })
		ac.AnchoredButton("Open in Value Editor", func() {
			openValueEditor(a, g, src, data, col)
		})
	})
}

// timeCard shows a time in the computer's zone and in UTC, how long ago
// it was, and as Unix time.
func timeCard(card *widgets.Card, a Host, name, typ string, v any) {
	var when time.Time
	switch x := v.(type) {
	case time.Time:
		when = x
	case int64:
		when = time.Unix(x, 0)
		if x >= 1e12 {
			when = time.UnixMilli(x)
		}
	default:
		s := fmt.Sprint(v)
		if t, ok := v.(db.Typed); ok {
			s = string(t)
		}
		_, t, ok := parseDateText(s, dateType(strings.ToLower(typ)) == "datetime")
		if !ok {
			card.Header(widgets.IconClock, widgets.ToneValue, name, "")
			card.Note("Not a time this card can read.")
			return
		}
		when = t
	}
	card.Header(widgets.IconClock, widgets.ToneValue, name, typ)
	local := when.In(time.Local)
	card.Rows([][2]string{
		{"Local", local.Format("2006-01-02 15:04:05 MST")},
		{"UTC", when.UTC().Format("2006-01-02 15:04:05")},
		{"Relative", widgets.RelativeTime(time.Since(when))},
		{"Unix", strconv.FormatInt(when.Unix(), 10)},
	})
	card.Actions(func(ac *widgets.CardActions) {
		ac.Copy("Copy ISO 8601", when.UTC().Format(time.RFC3339))
		ac.Copy("Copy Unix", strconv.FormatInt(when.Unix(), 10))
	})
}

// headerCard gives a column's header its card: the table's column, as
// the viewer knows it, else the name and type the rows came with.
func (g *Grid) headerCard(src *Source, cell ui.Element, col int) {
	c := ui.Current()
	cell.OnPressInside(func() {
		g.headerPressed = true
		if c.Modifiers()&ui.Alt != 0 {
			g.suppressNextSort = true
			g.showHeaderCard(col)
		} else {
			g.suppressNextSort = false
		}
	})
	ui.Show(func() bool { return g.cardHeader.Get() == col }, func() {
		key := fmt.Sprintf("header:%p:%d", g, col)
		widgets.HoverCard(cell, widgets.CardGrid, key, widgets.CardOptions{Place: widgets.PlaceBelow, OnRequest: true}, func(card *widgets.Card) {
			if g.fillHeaderCard != nil && g.fillHeaderCard(card, col) {
				return
			}
			card.Header(widgets.IconColumns, widgets.ToneColumn, src.Cols[col].Name, "")
			if typ := src.Cols[col].Type; typ != "" {
				card.Pills(widgets.CardPill{Text: db.ShortType(typ), Mono: true})
			}
			card.Note("A result's column, not a column of one table: its name and type only.")
		})
		ui.Watch(g.headerAskVer.Get, func(_, _ uint64) {
			if g.headerAsked {
				g.headerAsked = false
				c.Post(func() { widgets.ShowCard(key) })
			}
		})
		if g.headerAsked {
			g.headerAsked = false
			c.Post(func() { widgets.ShowCard(key) })
		}
	})
}

// hasCard reports whether a cell has a card: every cell does but a masked
// one, whose card would show what the grid hides, and one being added
// without a value yet.
func (g *Grid) hasCard(src *Source, data, col int) bool {
	if g.isMasked(col) || data >= len(src.Rows) {
		return false
	}
	v, _ := g.value(src, data, col)
	return v != unset && v != db.Default
}
