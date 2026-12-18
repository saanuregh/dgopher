package mongo

import (
	"slices"
	"strconv"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/mongosh"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"go.mongodb.org/mongo-driver/v2/bson"
)

// The presentations of documents.
const (
	showGrid = iota
	showJSON
	showTree
)

// treeLines bounds the lines a tree of many documents shows.
const treeLines = 4000

// docView shows documents as a grid of their top-level fields, as text
// in the console's syntax, or as trees. Its owner gives it the documents
// with a generation that changes when they do.
type docView struct {
	grid      *dataview.Grid
	src       dataview.Source
	cols      []column
	docs      []bson.Raw
	gen       int // of the documents the grid and text were made for; -1 for none
	docVer    *ui.Signal[int]
	schemaVer *ui.Signal[uint64]
	mode      *ui.Signal[int]

	text     *ui.Signal[string]
	textGen  int
	textArea editor.CodeArea
	tree     docTree
}

func newDocView() *docView {
	v := &docView{
		grid:      dataview.NewGrid(),
		gen:       -1,
		docVer:    ui.NewSignal(-1),
		schemaVer: ui.NewSignal[uint64](0),
		mode:      ui.NewSignal(showGrid),
		text:      ui.NewSignal(""),
		textGen:   -1,
	}
	v.textArea = editor.CodeArea{Label: "Documents", Language: editor.LanguageJSON, ReadOnly: true, NoBorder: true}
	return v
}

// set gives the view the documents of generation gen.
func (v *docView) set(docs []bson.Raw, gen int) {
	if gen == v.gen {
		return
	}
	prevCols := v.cols
	v.gen, v.docs = gen, docs
	v.tree.previews = nil
	v.cols = columnsOf(docs)
	v.src.Cols = make([]db.ColumnInfo, len(v.cols))
	for i, col := range v.cols {
		v.src.Cols[i] = db.ColumnInfo{Name: col.name, Type: col.typ}
	}
	v.src.Rows = make([][]any, len(docs))
	for r, d := range docs {
		row := make([]any, len(v.cols))
		for i, col := range v.cols {
			val, err := d.LookupErr(col.name)
			if err != nil {
				val = bson.RawValue{}
			}
			row[i] = cellValue(val)
		}
		v.src.Rows[r] = row
	}
	v.grid.Refresh(&v.src)
	if !slices.Equal(prevCols, v.cols) {
		v.schemaVer.Set(v.schemaVer.Peek() + 1)
	}
	v.docVer.Set(gen)
}

// reset starts the view over for documents of another statement.
func (v *docView) reset() {
	v.grid.Reset()
	v.tree = docTree{}
	v.schemaVer.Set(v.schemaVer.Peek() + 1)
}

// chosen is the document of the grid's chosen row, -1 for none.
func (v *docView) chosen() int {
	order := v.grid.ViewOrder(&v.src)
	sel := v.grid.SelRow()
	if sel < 0 || sel >= len(order) {
		return -1
	}
	return order[sel]
}

// modeButtons switch the presentation, on a track as a segmented
// control's.
func (v *docView) modeButtons() {
	ui.Row().Key("presentation").Style(s.Gap(widgets.Space(widgets.SpaceXXS)), s.Padding(widgets.Pad(widgets.SpaceXXS)), s.Radius(widgets.RadiusMedium), s.Background(s.Palette.Surface), s.Align(s.Center), s.NoShrink(true)).
		Label("Show the documents as").Children(func() {
		for _, p := range []struct {
			mode       int
			icon       *ui.SVG
			label, tip string
		}{
			{showGrid, widgets.IconTable, "Grid", "Grid: the top-level fields as columns"},
			{showJSON, widgets.IconCode, "JSON", "JSON: the documents as the console writes them"},
			{showTree, widgets.IconSchema, "Tree", "Tree: each document's fields, folding"},
		} {
			p := p
			widgets.ToggleIconButtonTip(p.icon, p.label, p.tip, func() bool {
				return v.mode.Get() == p.mode
			}).OnClick(func() {
				v.mode.Set(p.mode)
			})
		}
	})
}

// body shows the documents as the mode has them, roots giving the
// tree's. onGrid, when non-nil, attaches shortcuts to the grid element
// whenever Grid mode mounts.
func (v *docView) body(a Host, roots func() []treeRoot, onGrid func(gridEl ui.Element)) {
	ui.Watch(func() [2]int {
		return [2]int{v.mode.Get(), v.docVer.Get()}
	}, func(next, _ [2]int) {
		if next[0] == showJSON && v.textGen != v.gen {
			v.textGen = v.gen
			v.text.Set(documentsText(v.docs))
		}
	})
	ui.DynamicOn(v.mode.Get, func(mode int) {
		switch mode {
		case showJSON:
			v.textArea.View(v.text).Style(s.Grow(1), s.Width(s.Fill))
		case showTree:
			ui.ScrollView().Style(s.Grow(1), s.Width(s.Fill), s.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD))).Children(func() {
				ui.Dynamic(func() {
					v.docVer.Get()
					v.tree.viewNote(roots(), treeLines, "The tree stops here: open one document, or show the documents as JSON.")
				})
			})
		default:
			el := v.grid.View(a, &v.src)
			if onGrid != nil {
				onGrid(el)
			}
		}
	})
}

// documentsText is documents as the console writes them, in an array.
func documentsText(docs []bson.Raw) string {
	var b strings.Builder
	b.WriteString("[\n")
	for i, d := range docs {
		for j, line := range strings.Split(mongosh.FormatDocument(d), "\n") {
			if j > 0 {
				b.WriteString("\n")
			}
			b.WriteString("  " + line)
		}
		if i < len(docs)-1 {
			b.WriteString(",")
		}
		b.WriteString("\n")
	}
	b.WriteString("]")
	return b.String()
}

// plainRoots are documents as roots of a tree, numbered from 1.
func plainRoots(docs []bson.Raw) []treeRoot {
	out := make([]treeRoot, len(docs))
	for i, d := range docs {
		out[i] = treeRoot{label: "Document " + strconv.Itoa(i+1), doc: d}
	}
	return out
}
