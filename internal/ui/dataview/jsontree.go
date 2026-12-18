package dataview

import (
	"strings"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// jsonLine is the height of a line of a JSON tree.
const jsonLine = 19

// jsonTree shows a JSON document as a tree, colored as the editor colors
// JSON, its objects and arrays folding; a click on a key copies the
// expression reading it. Its owner keeps it across frames.
type jsonTree struct {
	text       string
	node       *jsonNode // nil for a text not read, or not JSON
	err        error
	folded     *ui.Set[string]
	copied     *ui.Signal[string]
	cancelCopy func()
}

func (t *jsonTree) ensure() {
	if t.folded == nil {
		t.folded = ui.NewSet[string]()
	}
	if t.copied == nil {
		t.copied = ui.NewSignal("")
	}
}

// read reads text when the tree holds another, forgetting its folds:
// objects and arrays from depth foldFrom start folded, none for 0.
func (t *jsonTree) read(text string, foldFrom int) {
	if t.folded != nil && t.text == text {
		return
	}
	if t.cancelCopy != nil {
		t.cancelCopy()
		t.cancelCopy = nil
	}
	t.text = text
	t.node, t.err = parseJSON(strings.TrimSpace(text))
	var folded []string
	if t.node != nil && foldFrom > 0 {
		var fold func(n *jsonNode, depth int)
		fold = func(n *jsonNode, depth int) {
			if len(n.children) == 0 {
				return
			}
			if depth >= foldFrom {
				folded = append(folded, n.id)
			}
			for _, ch := range n.children {
				fold(ch, depth+1)
			}
		}
		fold(t.node, 0)
	}
	t.folded = ui.NewSet(folded...)
	t.copied = ui.NewSignal("")
}

// hint says what a click on a key does, or what it last copied (reactive).
func (t *jsonTree) hint() string {
	t.ensure()
	if expr := t.copied.Get(); expr != "" {
		return "Copied " + expr
	}
	return "Click a key to copy the expression reading it"
}

// truncated reports reactively whether the visible lines of the tree reach maxLines.
func (t *jsonTree) truncated(maxLines int) bool {
	if t.node == nil {
		return false
	}
	t.ensure()
	lines := 0
	var count func(n *jsonNode)
	count = func(n *jsonNode) {
		if lines >= maxLines {
			return
		}
		lines++
		if n.kind == 0 || len(n.children) == 0 || t.folded.Has(n.id) {
			return
		}
		for _, ch := range n.children {
			count(ch)
		}
		lines++
	}
	count(t.node)
	return lines >= maxLines
}

// view shows the tree read, at most maxLines lines of it; the keys copy
// expressions reading column in engine's SQL.
func (t *jsonTree) view(engine db.Engine, column string, maxLines int) {
	c := ui.Current()
	t.ensure()
	ui.OnCleanup(func() {
		if t.cancelCopy != nil {
			t.cancelCopy()
			t.cancelCopy = nil
		}
	})
	punct := func() style.Color { return widgets.PaletteFor(c).Syntax[sqltext.Operator] }
	mono := func(s string, color func() style.Color) ui.Element {
		return ui.Text(s).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.TextColor(color))
	}
	hoverBg := style.Dynamic(func() style.Attr { return style.Hover(style.Background(widgets.PaletteFor(c).Hover)) })
	ui.Dynamic(func() {
		if t.node == nil {
			return
		}
		lines := 0
		var walk func(n *jsonNode, depth int, last bool)
		walk = func(n *jsonNode, depth int, last bool) {
			if lines >= maxLines {
				return
			}
			lines++
			id := n.id
			folded := t.folded.Has(id)
			comma := ","
			if last {
				comma = ""
			}
			ui.Row().Key(id).Style(style.Height(jsonLine), style.Align(style.Center), style.Padding(0, 0, 0, float32(depth*14))).Children(func() {
				if n.kind != 0 && len(n.children) > 0 {
					icon := widgets.IconChevronRight
					if !folded {
						icon = widgets.IconDropdown
					}
					ui.ButtonBase().Key("fold").Label("Fold").Style(style.Width(14), style.Height(jsonLine), style.Padding(0)).Children(func() {
						ui.Icon(icon).Style(style.FontSize(widgets.IconSmall), style.TextColor(widgets.MutedColor()))
					}).OnClick(func() {
						t.folded.Toggle(id)
					})
				} else {
					ui.Box().Style(style.Width(14))
				}
				if n.parent != nil {
					label := n.label
					isIndex := n.index >= 0
					keyColor := func() style.Color {
						if isIndex {
							return widgets.PaletteFor(c).Muted // an array's places are not keys
						}
						return widgets.PaletteFor(c).Syntax[sqltext.QuotedIdent]
					}
					k := ui.ButtonBase().Key("key").Label(label).Style(style.Height(jsonLine), style.Padding(widgets.Pad(0, widgets.SpaceXXS)), style.Radius(widgets.RadiusSmall), style.Cursor(style.CursorPointer), hoverBg).Children(func() {
						mono(label, keyColor)
						mono(":", punct)
					})
					k.OnClick(func() {
						expr := JSONPath(engine, column, n.path(), n.kind == 0)
						c.WriteClipboard(expr)
						t.copied.Set(expr)
						if t.cancelCopy != nil {
							t.cancelCopy()
						}
						t.cancelCopy = c.After(2*time.Second, func() {
							t.cancelCopy = nil
							t.copied.Set("")
						})
					})
					ui.Box().Style(style.Width(6))
				}
				switch {
				case n.kind == 0:
					scalar := n.scalar
					ui.Row().Style(style.Shrink(1)).Children(func() {
						mono(scalar, func() style.Color { return scalarColor(widgets.PaletteFor(c), scalar) }).Style(style.SingleLine(true), style.Shrink(1))
						mono(comma, punct)
					})
				case len(n.children) == 0:
					mono(string(n.kind)+closer(n.kind)+comma, punct)
				case folded:
					mono(string(n.kind)+" … "+closer(n.kind)+comma, punct)
					ui.Text("  "+n.size()).Style(widgets.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()))
				default:
					mono(string(n.kind), punct)
				}
			})
			if n.kind == 0 || len(n.children) == 0 || folded {
				return
			}
			for i, ch := range n.children {
				walk(ch, depth+1, i == len(n.children)-1)
			}
			lines++
			mono(closer(n.kind)+comma, punct).Key(id+"\x00end").Style(style.Height(jsonLine), style.Padding(0, 0, 0, float32(depth*14+14)))
		}
		walk(t.node, 0, true)
	})
}

// size counts an object's keys or an array's items.
func (n *jsonNode) size() string {
	if n.kind == '[' {
		return widgets.Count(len(n.children), "item")
	}
	return widgets.Count(len(n.children), "key")
}

func closer(open byte) string {
	if open == '[' {
		return "]"
	}
	return "}"
}

// scalarColor colors a JSON scalar as the editor colors SQL: strings,
// numbers, and true, false and null as keywords.
func scalarColor(pal *widgets.Palette, s string) style.Color {
	switch {
	case strings.HasPrefix(s, `"`):
		return pal.Syntax[sqltext.String]
	case s == "true" || s == "false" || s == "null":
		return pal.Syntax[sqltext.Keyword]
	}
	return pal.Syntax[sqltext.Number]
}
