package redis

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/lists"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// keyTypes are the types of keys the browser knows, as TYPE names them,
// with what it calls them. A module's type names a read-only command of
// the module, which a server with it has. A Bloom filter's name is the
// engine's (KeyValueRules.BloomFilterType): both are listed.
var keyTypes = []struct {
	typ, label, command string
}{
	{"string", "string", ""}, {"hash", "hash", ""}, {"list", "list", ""}, {"set", "set", ""},
	{"zset", "sorted set", ""}, {"stream", "stream", ""},
	{"ReJSON-RL", "JSON", "JSON.GET"}, {"vectorset", "vector set", "VCARD"}, {"array", "array", "ARLEN"},
	{"TSDB-TYPE", "time series", "TS.INFO"},
	{"MBbloom--", "Bloom filter", "BF.EXISTS"}, {"bloomfltr", "Bloom filter", "BF.EXISTS"},
}

// allTypes is the type filter's choice of every type.
const allTypes = "All types"

// typeChoices are the type filter's choices on a server that has the
// read-only commands has reports.
func typeChoices(has func(command string) bool) []string {
	out := []string{allTypes}
	for _, t := range keyTypes {
		if (t.command == "" || has(t.command)) && !slices.Contains(out, t.label) {
			out = append(out, t.label)
		}
	}
	return out
}

// typeLabel is what the browser calls a type.
func typeLabel(typ string) string {
	for _, t := range keyTypes {
		if t.typ == typ {
			return t.label
		}
	}
	return typ
}

// typeOf is the type a label names on an engine's server, "" for every
// type.
func typeOf(label string, engine db.Engine) string {
	if rules, ok := db.KeyValue(engine); ok && label == typeLabel(rules.BloomFilterType()) {
		return rules.BloomFilterType()
	}
	for _, t := range keyTypes {
		if t.label == label {
			return t.typ
		}
	}
	return ""
}

// itemTypes are the types whose values the browser reads item by item.
var itemTypes = []string{"hash", "list", "set", "zset", "stream", "array", "vectorset"}

// readJSON reads a JSON document, indented for editing.
func readJSON(ctx context.Context, kv *db.KV, key string) (string, error) {
	doc, err := kv.JSONDocument(ctx, key)
	if err != nil {
		return "", err
	}
	return dataview.PrettyValue(doc), nil
}

// jsonView edits a RedisJSON document: whole and within stringStart,
// saved with JSON.SET once it is JSON.
func (r *Tab) jsonView(c *ui.Context, ro bool) {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	key := r.selected
	editable := !ro && r.whole && !r.truncated
	ui.Column(c).Grow(1).Padding(10, 14).Gap(8).Children(func() {
		area := &r.jsonArea
		area.Label, area.Language, area.ReadOnly = "Document", editor.LanguageJSON, !editable
		el, changed := area.View(c, &r.editValue)
		el.Grow(1)
		if changed {
			r.editDirty = r.editValue != r.value
		}
		valid := editable && json.Valid([]byte(r.editValue))
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if r.truncated {
				// A document longer than the editor shows is not saved from it.
				note := fmt.Sprintf("Loaded %s (first %s shown): too large to edit here; copy it or edit it with JSON.SET in the console.", widgets.HumanBytes(int64(len(r.value))), widgets.HumanBytes(stringStart))
				ui.Text(c, note).FontSize(widgets.TextSmall).TextColor(pal.Muted).Shrink(1)
				if ui.Button(c, "Copy All").Clicked() {
					r.a.WriteClipboard(r.value)
				}
			} else if editable {
				if !valid {
					widgets.Appear(ui.Text(c.Key("json-invalid"), "Not JSON.").FontSize(widgets.TextSmall).TextColor(th.Danger))
				} else if pretty := dataview.PrettyValue(r.editValue); pretty != r.editValue && widgets.Appear(ui.Button(c.Key("json-format"), "Format")).Clicked() {
					r.editValue = pretty
					r.editDirty = r.editValue != r.value
				}
			}
			ui.Spacer(c)
			if r.editDirty && editable {
				if widgets.Appear(ui.Button(c.Key("json-revert"), "Revert")).Clicked() {
					r.editValue, r.editDirty = r.value, false
				}
				if widgets.Clicked(widgets.Appear(ui.PrimaryButton(c.Key("json-save"), "Save")), widgets.When(!valid, "The text is not valid JSON")) || valid && r.a.KeysTo(r) && keymap.Pressed(c, keymap.Save) {
					var compact bytes.Buffer
					json.Compact(&compact, []byte(r.editValue))
					r.write([]string{"JSON.SET", key, "$", compact.String()}, r.loadKey)
				}
			}
		})
	})
}

// vectorState is the chosen element of a vector set: its vector and the
// elements most like it.
type vectorState struct {
	element string // the element read
	loading bool
	vector  []float64
	similar []db.Field
	err     string
	attrs   string // the attributes as edited
	area    editor.CodeArea
	list    ui.ListState
}

// similarShown is how many of the elements most like one are listed.
const similarShown = 10

// loadVector reads a vector set's element's vector, and the elements most
// like it.
func (r *Tab) loadVector(element string) {
	v := &r.vector
	v.element, v.loading, v.err, v.vector, v.similar = element, true, "", nil, nil
	kv, cfg, key, gen := r.conn.KV(), r.conn.Config, r.selected, r.valueGen
	r.loadLatest(func() bool { return gen == r.valueGen && v.element == element }, &v.loading, &v.err, 30*time.Second, func(ctx context.Context) (func(), error) {
		start := time.Now()
		vector, err := kv.VectorOf(ctx, key, element)
		var similar []db.Field
		if err == nil {
			similar, err = kv.Similar(ctx, key, element, similarShown+1)
		}
		r.recordRead(cfg, "read the vector of "+element+" in vector set key "+key, int64(len(similar)), start, err)
		return func() {
			// Not the element itself, which is the most like it.
			v.vector, v.similar = vector, slices.DeleteFunc(similar, func(f db.Field) bool { return f.Name == element })
		}, err
	})
}

// vectorDetail shows the chosen element of a vector set: its attributes,
// to edit, its vector, and the elements most like it.
func (r *Tab) vectorDetail(c *ui.Context, f db.Field) {
	v := &r.vector
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	if v.element != f.Name {
		r.loadVector(f.Name)
		v.attrs = f.Value
	}
	ro := r.conn.Config.ReadOnly
	ui.Row(c).Height(220).Padding(widgets.PadSectionY, widgets.PadSectionX).Gap(12).AlignItems(ui.Stretch).BorderWidth(1, 0, 0, 0).BorderColor(th.Border).Children(func() {
		ui.Column(c).Grow(1).Gap(6).Children(func() {
			ui.Text(c, "Attributes of "+f.Name).FontSize(widgets.TextSmall).Bold()
			v.area.Label, v.area.Language, v.area.ReadOnly = "Element attributes", editor.LanguageJSON, ro
			v.area.NoLineNumbers, v.area.NoFolding = true, true
			el, _ := v.area.View(c, &v.attrs)
			el.Grow(1)
			if !ro && v.attrs != f.Value {
				valid := strings.TrimSpace(v.attrs) == "" || json.Valid([]byte(v.attrs))
				ui.Row(c).Gap(8).Children(func() {
					if !valid {
						ui.Text(c, "Not JSON.").FontSize(widgets.TextSmall).TextColor(th.Danger)
					}
					ui.Spacer(c)
					// Empty, they are removed, as VSETATTR does.
					if widgets.Clicked(ui.Button(c, "Save Attributes"), widgets.When(!valid, "The text is not valid JSON")) {
						r.write([]string{"VSETATTR", r.selected, f.Name, strings.TrimSpace(v.attrs)}, r.loadKey)
					}
				})
			}
		})
		ui.Column(c).Width(320).Gap(6).Children(func() {
			switch {
			case v.loading:
				return
			case v.err != "":
				ui.Text(c, v.err).FontSize(widgets.TextSmall).TextColor(th.Danger).Selectable()
				return
			}
			parts := lists.Map(v.vector, func(x float64) string { return strconv.FormatFloat(x, 'g', 4, 64) })
			ui.Text(c, fmt.Sprintf("Vector, %d dimensions", len(v.vector))).FontSize(widgets.TextSmall).Bold()
			ui.Text(c, "["+widgets.OneLine(strings.Join(parts, ", "), 400)+"]").Font(widgets.MonoFont).FontSize(widgets.TextMeta).TextColor(pal.Muted).Selectable()
			ui.Text(c, "Most like it").FontSize(widgets.TextSmall).Bold()
			ui.List(c, &v.list, len(v.similar), func(i int) {
				s := v.similar[i]
				row := widgets.RowButton(c, s.Name, false)
				row.Children(func() {
					ui.Row(c).Gap(8).FillWidth().Children(func() {
						ui.Text(c, s.Name).Font(widgets.MonoFont).FontSize(widgets.TextSmall).SingleLine().Grow(1).Shrink(1)
						ui.Text(c, strconv.FormatFloat(s.Score, 'f', 3, 64)).FontSize(widgets.TextMeta).TextColor(pal.Muted)
					})
				})
				if row.Clicked() {
					if i := slices.IndexFunc(r.fields, func(f db.Field) bool { return f.Name == s.Name }); i >= 0 {
						r.fieldRow = i
					}
				}
			}).Grow(1).Label("Elements most like it")
		})
	})
}

// addVector adds an element to the vector set shown: its vector typed as
// numbers, by spaces or commas, with its attributes when typed.
func (r *Tab) addVector() {
	element := strings.TrimSpace(r.newName)
	values := strings.FieldsFunc(r.newValue, func(c rune) bool { return c == ' ' || c == ',' || c == '[' || c == ']' })
	for _, v := range values {
		if _, err := strconv.ParseFloat(v, 64); err != nil {
			r.a.ShowError("Not added", fmt.Sprintf("%q is not a number of the vector.", v))
			return
		}
	}
	attrs := strings.TrimSpace(r.newScore)
	switch {
	case element == "" || len(values) == 0:
		r.a.ShowError("Not added", "Name the element, and type its vector.")
		return
	case attrs != "" && !json.Valid([]byte(attrs)):
		r.a.ShowError("Not added", "The attributes are not JSON.")
		return
	}
	args := append([]string{"VADD", r.selected, "VALUES", strconv.Itoa(len(values))}, values...)
	args = append(args, element)
	if attrs != "" {
		args = append(args, "SETATTR", attrs)
	}
	r.write(args, func() { r.newName, r.newValue, r.newScore = "", "", ""; r.loadKey() })
}
