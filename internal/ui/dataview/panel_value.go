package dataview

import (
	"bytes"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// gridValuePanel holds the side panel selection and Value panel state.
type gridValuePanel struct {
	// panel is the panel shown when showValue is set (panelNames), and
	// panelMax has it take the grid's place.
	panel    *ui.Signal[int]
	panelMax *ui.Signal[bool]
	// The Value panel's viewer override, its decoded image, the cell they
	// are for, and the area showing its text.
	viewer     *ui.Signal[string]
	viewerKey  string
	bitmap     *ui.Bitmap
	valueKey   string
	valueArea  editor.CodeArea
	valueShown valueShown
}

type valueCell struct {
	row, col int
	v        any
	raw      []byte
	key      string
	viewer   string
}

// valuePanel shows the whole value of the chosen cell, in the viewer its
// content asks for.
func (g *Grid) valuePanel(a Host, src *Source) {
	readCell := func() valueCell {
		g.schemaVer.Get()
		g.editVer.Get()
		row := g.currentDataRow(src)
		col := g.selCol()
		if row < 0 || col < 0 || col >= len(src.Cols) || g.isMasked(col) {
			return valueCell{row: -1, col: -1}
		}
		v, _ := g.value(src, row, col)
		if typed, ok := v.(db.Typed); ok {
			v = string(typed)
		}
		var raw []byte
		switch x := v.(type) {
		case []byte:
			raw = x
		case string:
			raw = []byte(x)
		}
		key, viewer := g.effectiveViewer(row, col, v, raw)
		return valueCell{row: row, col: col, v: v, raw: raw, key: key, viewer: viewer}
	}
	panelMode := func() uint8 {
		g.schemaVer.Get()
		g.editVer.Get()
		row := g.currentDataRow(src)
		col := g.selCol()
		if row < 0 || col < 0 || col >= len(src.Cols) {
			return 0
		}
		if g.isMasked(col) {
			return 1
		}
		return 2
	}
	ui.DynamicOn(panelMode, func(mode uint8) {
		switch mode {
		case 0:
			widgets.EmptyState(widgets.IconTable, "No cell chosen", "Choose a cell.", nil)
			return
		case 1:
			widgets.EmptyState(widgets.IconLock, "Values hidden", func() string {
				g.schemaVer.Get()
				col := g.selCol()
				if col >= 0 && col < len(src.Cols) {
					return "The values of " + src.Cols[col].Name + " are hidden: Show Values, in its header's menu, shows them."
				}
				return ""
			}, nil)
			return
		}
		selViewer := ui.NewSignal(ui.Untrack(func() string { return readCell().viewer }))
		ui.Watch(func() string { return readCell().viewer }, func(vw, _ string) {
			if vw != "" && selViewer.Peek() != vw {
				selViewer.Set(vw)
			}
		})
		ui.Column().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
			ui.Row().Style(style.Padding(widgets.PadBarY, widgets.PadBarX), style.Gap(widgets.Space(widgets.SpaceSM)), style.NoShrink(true), style.Align(style.Center), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 1, 0)).Children(func() {
				ui.Text(func() string {
					g.schemaVer.Get()
					col := g.selCol()
					if col >= 0 && col < len(src.Cols) {
						return src.Cols[col].Name
					}
					return ""
				}).Style(style.FontWeight(style.Bold), style.SingleLine(true), style.Grow(1), style.Shrink(1))
				ui.Select(selViewer, func() []string {
					_ = readCell()
					viewers := []string{"Text", "JSON", "XML", "Hex"}
					if g.bitmap != nil {
						viewers = append(viewers, "Image")
					}
					return viewers
				}).Label("Viewer").OnChange(func() {
					cell := ui.Untrack(readCell)
					g.viewerKey = cell.key
					g.viewer.Set(selViewer.Peek())
				})
			})
			ui.Dynamic(func() {
				cell := readCell()
				if cell.row < 0 {
					return
				}
				text := g.formatValueText(a, src, cell.col, cell.viewer, cell.v, cell.raw)
				g.valueBody(cell.viewer, text)
			})
			g.valueActions(a, src, readCell)
		})
	})
}

// effectiveViewer returns the cell key and viewer name for (row, col), decoding
// any bitmap once per value without mutating signals during view construction.
func (g *Grid) effectiveViewer(row, col int, v any, raw []byte) (string, string) {
	key := fmt.Sprint(row, "/", col, "/", len(raw))
	if g.valueKey != key {
		g.valueKey = key
		g.bitmap = nil
		if b, err := ui.DecodeBitmap(raw); err == nil && len(raw) > 0 {
			g.bitmap = b
		}
	}
	if chosen := g.viewer.Get(); chosen != "" && g.viewerKey == key {
		return key, chosen
	}
	if g.bitmap != nil {
		return key, "Image"
	}
	return key, viewerFor(v, raw)
}

// formatValueText is the value as the viewer chosen shows it.
func (g *Grid) formatValueText(a Host, src *Source, col int, viewer string, v any, raw []byte) string {
	text := "NULL"
	if v != nil && v != unset && v != db.Default {
		switch viewer {
		case "JSON", "XML", "Hex":
			// Formatted once for each value and viewer, not in each frame.
			shown := db.Display(v)
			if vs := &g.valueShown; vs.viewer != viewer || vs.value != shown {
				*vs = valueShown{viewer: viewer, value: shown}
				switch viewer {
				case "JSON":
					vs.text = PrettyValue(shown)
				case "XML":
					vs.text = prettyXML(shown)
				default:
					vs.text = hex.Dump(raw)
				}
			}
			text = g.valueShown.text
		default:
			a.TrackSettings()
			text = g.formatCell(a, src, col, v)
		}
	}
	return text
}

// valueBody shows text, or the image, in the viewer chosen.
func (g *Grid) valueBody(viewer, text string) {
	if viewer == "Image" && g.bitmap != nil {
		ui.ScrollView().Style(style.Grow(1)).Children(func() { ui.Image(g.bitmap).Style(style.Padding(widgets.Pad(widgets.SpaceMD))) })
		return
	}
	area := &g.valueArea
	area.Label, area.FontSize, area.ReadOnly, area.NoBorder, area.NoLineNumbers = "Value", 12, true, true, true
	// A hex dump's lines are columns, which wrapping would break.
	area.SoftWrap = viewer != "Hex"
	switch viewer {
	case "JSON":
		area.Language = editor.LanguageJSON
	case "XML":
		area.Language = editor.LanguageXML
	default:
		area.Language = editor.LanguagePlain
	}
	area.View(ui.NewSignal(text)).Style(style.Grow(1))
}

// valueActions are the panel's buttons that copy, save and load the value.
func (g *Grid) valueActions(a Host, src *Source, readCell func() valueCell) {
	ui.Row().Style(style.Padding(widgets.PadBarY, widgets.PadBarX), style.Gap(widgets.Space(widgets.SpaceSM)), style.NoShrink(true), style.Align(style.Center), style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0)).Children(func() {
		widgets.IconButton(widgets.IconCopy, "Copy the value").OnClick(func() {
			cell := ui.Untrack(readCell)
			if cell.row < 0 {
				return
			}
			a.WriteClipboard(ui.Untrack(func() string { return g.formatValueText(a, src, cell.col, cell.viewer, cell.v, cell.raw) }))
		})
		widgets.OnClick(widgets.IconButton(widgets.IconDownload, "Save the value to a file…"), func() string {
			cell := readCell()
			return widgets.When(cell.v == nil, "The value is NULL")
		}, func() {
			cell := ui.Untrack(readCell)
			if cell.row < 0 || cell.col < 0 || cell.col >= len(src.Cols) {
				return
			}
			data := cell.raw
			if data == nil {
				data = []byte(db.Display(cell.v))
			}
			name := src.Cols[cell.col].Name
			host.FileDialog(a).SaveFile(mygo.SaveDialogOptions{Title: "Save the Value", DefaultPath: name}, 0o600, data, func(_ string, err error) {
				if err != nil {
					a.ShowReport(widgets.ErrorReportOf("Could not save the value", err))
				}
			})
		})
		ui.Show(func() bool {
			g.schemaVer.Get()
			g.editVer.Get()
			col := g.selCol()
			return g.edits != nil && col >= 0 && col < len(src.Cols) && g.columnReadOnly(col) == ""
		}, func() {
			ui.Button("Load from File…").OnClick(func() {
				cell := ui.Untrack(readCell)
				if cell.row < 0 || cell.col < 0 {
					return
				}
				row, col := cell.row, cell.col
				gen := g.gen
				host.FileDialog(a).Open(mygo.OpenDialogOptions{Title: "Load the Value"}, func(path string) {
					data, err := readCapped(path, 64<<20)
					a.Post(func() {
						if err == nil && g.gen != gen {
							err = errors.New("the rows were read again meanwhile: choose the cell again")
						}
						if err != nil {
							a.ShowReport(widgets.ErrorReportOf("Could not load the value", err))
							return
						}
						g.checkpoint()
						if isTextData(data) {
							g.setValue(src, row, col, db.Typed(string(data)))
						} else {
							g.setValue(src, row, col, data)
						}
					})
				})
			})
		})
	})
}

// valueShown is the Value panel's text formatted by a viewer, of the
// value as db.Display shows it.
type valueShown struct {
	viewer, value, text string
}

// viewerFor is the viewer a value's content asks for.
func viewerFor(v any, raw []byte) string {
	s := strings.TrimSpace(db.Display(v))
	switch {
	case raw != nil && !isTextData(raw):
		return "Hex"
	case len(s) > 1 && (s[0] == '{' || s[0] == '['):
		return "JSON"
	case strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">"):
		return "XML"
	}
	return "Text"
}

func isTextData(b []byte) bool {
	return bytes.IndexByte(b, 0) < 0 && strings.ToValidUTF8(string(b), "") == string(b)
}

func readCapped(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = fmt.Errorf("the file is larger than %d MB", limit>>20)
	}
	return data, err
}

// prettyXML indents XML, and leaves what does not parse as it is.
func prettyXML(s string) string {
	d := xml.NewDecoder(strings.NewReader(s))
	var b bytes.Buffer
	e := xml.NewEncoder(&b)
	e.Indent("", "  ")
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return s
		}
		if cd, ok := tok.(xml.CharData); ok && strings.TrimSpace(string(cd)) == "" {
			continue
		}
		if err := e.EncodeToken(xml.CopyToken(tok)); err != nil {
			return s
		}
	}
	if e.Flush() != nil {
		return s
	}
	return b.String()
}
