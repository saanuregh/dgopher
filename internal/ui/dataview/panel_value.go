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
	"github.com/egoist/mygo/ui"
)

// gridValuePanel holds the side panel selection and Value panel state.
type gridValuePanel struct {
	// panel is the panel shown when showValue is set (panelNames), and
	// panelMax has it take the grid's place.
	panel    int
	panelMax bool
	// The Value panel's viewer, its image, the cell they are for, and
	// the area showing its text.
	viewer     string
	bitmap     *ui.Bitmap
	valueKey   string
	valueArea  editor.CodeArea
	valueShown valueShown
}

// valuePanel shows the whole value of the chosen cell, in the viewer its
// content asks for.
func (g *Grid) valuePanel(c *ui.Context, a Host, src *Source, row int) {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	if row < 0 || g.selCol >= len(src.Cols) {
		ui.Text(c, "Choose a cell.").TextColor(pal.Muted).Padding(12)
		return
	}
	if g.isMasked(g.selCol) {
		ui.Text(c, "The values of "+src.Cols[g.selCol].Name+" are hidden: Show Values, in its header's menu, shows them.").
			TextColor(pal.Muted).Padding(12)
		return
	}
	v, _ := g.value(src, row, g.selCol)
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
	g.chooseViewer(row, v, raw)
	text := g.valueText(a, v, raw)
	ui.Column(c).Grow(1).Children(func() {
		ui.Row(c).Padding(widgets.PadBarY, widgets.PadBarX).Gap(6).BorderWidth(0, 0, 1, 0).BorderColor(th.Border).Children(func() {
			ui.Text(c, src.Cols[g.selCol].Name).Bold().SingleLine().Grow(1).Shrink(1)
			viewers := []string{"Text", "JSON", "XML", "Hex"}
			if g.bitmap != nil {
				viewers = append(viewers, "Image")
			}
			ui.Select(c, &g.viewer, viewers).Label("Viewer")
		})
		g.valueBody(c, &text)
		g.valueActions(c, a, src, row, v, raw, &text)
	})
}

// chooseViewer picks the viewer a value's content asks for once for each
// value the panel shows.
func (g *Grid) chooseViewer(row int, v any, raw []byte) {
	if g.valueKey != fmt.Sprint(row, "/", g.selCol, "/", len(raw)) {
		g.valueKey = fmt.Sprint(row, "/", g.selCol, "/", len(raw))
		g.bitmap, g.viewer = nil, viewerFor(v, raw)
		if b, err := ui.DecodeBitmap(raw); err == nil && len(raw) > 0 {
			g.bitmap, g.viewer = b, "Image"
		}
	}
}

// valueText is the value as the viewer chosen shows it.
func (g *Grid) valueText(a Host, v any, raw []byte) string {
	text := "NULL"
	if v != nil && v != unset && v != db.Default {
		switch g.viewer {
		case "JSON", "XML", "Hex":
			// Formatted once for each value and viewer, not in each frame.
			shown := db.Display(v)
			if vs := &g.valueShown; vs.viewer != g.viewer || vs.value != shown {
				*vs = valueShown{viewer: g.viewer, value: shown}
				switch g.viewer {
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
			text = a.Settings().ViewFormat.Format(v)
		}
	}
	return text
}

// valueBody shows text, or the image, in the viewer chosen.
func (g *Grid) valueBody(c *ui.Context, text *string) {
	if g.viewer == "Image" && g.bitmap != nil {
		ui.Scroll(c).Grow(1).Children(func() { ui.Image(c, g.bitmap).Padding(10) })
	} else {
		area := &g.valueArea
		area.Label, area.FontSize, area.ReadOnly, area.NoBorder, area.NoLineNumbers = "Value", 12, true, true, true
		// A hex dump's lines are columns, which wrapping would break.
		area.SoftWrap = g.viewer != "Hex"
		switch g.viewer {
		case "JSON":
			area.Language = editor.LanguageJSON
		case "XML":
			area.Language = editor.LanguageXML
		default:
			area.Language = editor.LanguagePlain
		}
		el, _ := area.View(c, text)
		el.Grow(1)
	}
}

// valueActions are the panel's buttons that copy, save and load the value.
func (g *Grid) valueActions(c *ui.Context, a Host, src *Source, row int, v any, raw []byte, text *string) {
	th := c.Theme()
	ui.Row(c).Padding(widgets.PadBarY, widgets.PadBarX).Gap(6).BorderWidth(1, 0, 0, 0).BorderColor(th.Border).Children(func() {
		if widgets.IconButton(c, widgets.IconCopy, "Copy the value").Clicked() {
			a.WriteClipboard(*text)
		}
		if widgets.Clicked(widgets.IconButton(c, widgets.IconDownload, "Save the value to a file…"), widgets.When(v == nil, "The value is NULL")) {
			data := raw
			if data == nil {
				data = []byte(db.Display(v))
			}
			name := src.Cols[g.selCol].Name
			host.FileDialog(a).SaveFile(mygo.SaveDialogOptions{Title: "Save the Value", DefaultPath: name}, 0o600, data, func(_ string, err error) {
				if err != nil {
					a.ShowReport(widgets.ErrorReportOf("Could not save the value", err))
				}
			})
		}
		if g.edits != nil && g.columnReadOnly(g.selCol) == "" && ui.Button(c, "Load from File…").Clicked() {
			col, gen := g.selCol, g.gen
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
		}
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
	return bytes.IndexByte(b, 0) < 0 && strings.ToValidUTF8(string(b), "�") == string(b)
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
