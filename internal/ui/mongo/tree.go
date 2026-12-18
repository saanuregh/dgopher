package mongo

import (
	"strconv"
	"strings"

	"dgopher/internal/mongosh"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"go.mongodb.org/mongo-driver/v2/bson"
)

// treeLine is the height of a line of a document tree.
const treeLine = 20

// docTree shows documents as trees of their fields, typed as the console
// writes them, objects and arrays folding. Its owner keeps it across
// frames. It is not dataview's JSON tree, which reads JSON text: it would
// show an ObjectId or a date as an object of $-keys, and its keys copy a
// SQL expression.
type docTree struct {
	// flipped are the nodes folded or unfolded from how they start, by
	// their path.
	flipped map[string]bool
	// previews caches folded root summaries by root index until cleared
	// when the documents change.
	previews map[int]string
	ver      *ui.Signal[uint64]
}

func (t *docTree) ensure() {
	if t.flipped == nil {
		t.flipped = map[string]bool{}
	}
	if t.ver == nil {
		t.ver = ui.NewSignal[uint64](0)
	}
}

func (t *docTree) bump() {
	if t.ver != nil {
		t.ver.Set(t.ver.Peek() + 1)
	}
}

// shiftRoots moves folded state for roots at or after from forward by delta
// when delta > 0, or drops them when delta <= 0.
func (t *docTree) shiftRoots(from, delta int) {
	t.previews = nil
	if len(t.flipped) == 0 {
		return
	}
	moved := make(map[string]bool, len(t.flipped))
	for k, v := range t.flipped {
		head, rest, hasRest := strings.Cut(k, "\x00")
		if idx, err := strconv.Atoi(head); err == nil && idx >= from {
			if delta <= 0 {
				continue
			}
			newKey := strconv.Itoa(idx + delta)
			if hasRest {
				newKey += "\x00" + rest
			}
			moved[newKey] = v
		} else {
			moved[k] = v
		}
	}
	t.flipped = moved
	t.bump()
}

// treeRoot is a document of a tree: its label, and the document it was
// before an edit, whose changed fields show what they were; nil for none.
type treeRoot struct {
	label string
	doc   bson.Raw
	was   bson.Raw
}

// view shows the roots, at most maxLines lines of them. A lone document
// starts unfolded; of several, the first. It reports whether the lines
// ran out.
func (t *docTree) view(roots []treeRoot, maxLines int) bool {
	return t.viewNote(roots, maxLines, "")
}

// viewNote is view, showing note at the end when the lines run out.
func (t *docTree) viewNote(roots []treeRoot, maxLines int, note string) bool {
	t.ensure()
	truncated := false
	ui.Dynamic(func() {
		t.ver.Get()
		truncated = t.render(roots, maxLines)
		if truncated && note != "" {
			ui.Text(note).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
		}
	})
	return truncated
}

func (t *docTree) render(roots []treeRoot, maxLines int) bool {
	c := ui.Current()
	keyColor := func() style.Color { return widgets.PaletteFor(c).Syntax[sqltext.QuotedIdent] }
	mutedColor := widgets.MutedColor()
	mono := func(s string, color func() style.Color) ui.Element {
		return ui.Text(s).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.TextColor(color), style.SingleLine(true))
	}
	lines := 0
	truncated := false
	var walk func(id, key string, v bson.RawValue, was *bson.RawValue, depth int, startsOpen bool)
	walk = func(id, key string, v bson.RawValue, was *bson.RawValue, depth int, startsOpen bool) {
		if lines >= maxLines {
			truncated = true
			return
		}
		lines++
		nested := v.Type == bson.TypeEmbeddedDocument || v.Type == bson.TypeArray
		keys, vals := children(v)
		open := nested && len(vals) > 0 && startsOpen != t.flipped[id]
		rowID := id
		ui.Row().Key(id).Style(style.Height(treeLine), style.Align(style.Center), style.Gap(widgets.Space(widgets.SpaceXS)), style.Padding(0, 0, 0, float32(depth*16))).Children(func() {
			if nested && len(vals) > 0 {
				icon, label := widgets.IconChevronRight, "Unfold "+key
				if open {
					icon, label = widgets.IconDropdown, "Fold "+key
				}
				widgets.SmallIconButton(icon, label).Key("fold").OnClick(func() {
					t.flipped[rowID] = !t.flipped[rowID]
					t.bump()
				})
			} else {
				ui.Box().Style(style.Width(18))
			}
			if key != "" {
				mono(key, keyColor)
				mono(":", mutedColor)
			}
			if nested {
				size := "{" + strconv.Itoa(len(vals)) + "}"
				if v.Type == bson.TypeArray {
					size = "[" + strconv.Itoa(len(vals)) + "]"
				}
				mono(size, mutedColor)
			} else {
				typ := v.Type
				mono(mongosh.FormatValue(v), func() style.Color { return valueColor(widgets.PaletteFor(c), typ) }).Style(style.Shrink(1))
			}
			switch {
			case was != nil && was.Type == 0:
				ui.Text("new").Style(widgets.FontSize(widgets.TextMeta), style.TextColor(mutedColor), style.SingleLine(true))
			case was != nil:
				ui.Text("was "+widgets.OneLine(mongosh.FormatValue(*was), 40)).Style(widgets.FontSize(widgets.TextMeta), style.TextColor(mutedColor), style.Strikethrough(true), style.SingleLine(true), style.Shrink(1))
			}
		})
		if !open {
			return
		}
		for i, ch := range vals {
			if lines >= maxLines {
				truncated = true
				return
			}
			label := strconv.Itoa(i)
			if keys != nil {
				label = keys[i]
			}
			walk(id+"\x00"+label, label, ch, nil, depth+1, true)
		}
	}
	for i, r := range roots {
		if lines >= maxLines {
			return true
		}
		id := strconv.Itoa(i)
		v := bson.RawValue{Type: bson.TypeEmbeddedDocument, Value: r.doc}
		open := (i == 0) != t.flipped[id]
		// A root without a label is its fields alone, as the document
		// beside the rows, whose bar names it.
		depth := 0
		if r.label != "" {
			depth = 1
			lines++
			t.rootRow(i, id, r.label, v, open)
		} else {
			open = true
		}
		if !open {
			continue
		}
		keys, vals := children(v)
		for j, ch := range vals {
			if lines >= maxLines {
				return true
			}
			var was *bson.RawValue
			if r.was != nil {
				old, err := r.was.LookupErr(keys[j])
				if err != nil {
					old = bson.RawValue{} // the field is new
				}
				if !sameValue(old, ch) {
					was = &old
				}
			}
			walk(id+"\x00"+keys[j], keys[j], ch, was, depth, true)
		}
	}
	return truncated
}

// rootRow is the line of a document of the tree: its label, and its text
// while folded.
func (t *docTree) rootRow(index int, id, label string, v bson.RawValue, open bool) {
	ui.Row().Key(id).Style(style.Height(treeLine), style.Align(style.Center), style.Gap(widgets.Space(widgets.SpaceXS))).Children(func() {
		icon, name := widgets.IconChevronRight, "Unfold "+label
		if open {
			icon, name = widgets.IconDropdown, "Fold "+label
		}
		widgets.SmallIconButton(icon, name).Key("fold").OnClick(func() {
			t.flipped[id] = !t.flipped[id]
			t.bump()
		})
		ui.Text(label).Style(widgets.FontSize(widgets.TextSmall), style.FontWeight(600), style.SingleLine(true))
		if !open {
			ui.Text(t.rootPreview(index, v)).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Shrink(1))
		}
	})
}

func (t *docTree) rootPreview(index int, v bson.RawValue) string {
	if s, ok := t.previews[index]; ok {
		return s
	}
	if t.previews == nil {
		t.previews = map[int]string{}
	}
	// Four bytes per rune covers UTF-8, plus headroom for collapsed whitespace.
	s := widgets.OneLine(mongosh.PreviewValue(v, 120*4+64), 120)
	t.previews[index] = s
	return s
}

// children are an object's keys and values, or an array's values with
// nil keys.
func children(v bson.RawValue) ([]string, []bson.RawValue) {
	switch v.Type {
	case bson.TypeEmbeddedDocument:
		els, _ := v.Document().Elements()
		keys := make([]string, len(els))
		vals := make([]bson.RawValue, len(els))
		for i, e := range els {
			keys[i], vals[i] = e.Key(), e.Value()
		}
		return keys, vals
	case bson.TypeArray:
		vals, _ := v.Array().Values()
		return nil, vals
	}
	return nil, nil
}

// valueColor colors a value as the editor colors code: strings, numbers,
// and literals and helpers as keywords.
func valueColor(pal *widgets.Palette, t bson.Type) style.Color {
	switch t {
	case bson.TypeString:
		return pal.Syntax[sqltext.String]
	case bson.TypeDouble, bson.TypeInt32, bson.TypeInt64, bson.TypeDecimal128:
		return pal.Syntax[sqltext.Number]
	case bson.TypeNull, bson.TypeUndefined:
		return pal.Null
	}
	return pal.Syntax[sqltext.Keyword]
}
