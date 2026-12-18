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

	"github.com/egoist/mygo/style"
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
func (r *Tab) jsonView() {
	editable := func() bool { return !r.isReadOnly() && r.whole.Get() && !r.truncated.Get() }
	valid := func() bool { return editable() && json.Valid([]byte(r.editValue.Get())) }
	saveJSON := func() {
		var compact bytes.Buffer
		json.Compact(&compact, []byte(r.editValue.Peek()))
		r.write([]string{"JSON.SET", r.selected.Peek(), "$", compact.String()}, r.loadKey)
	}
	ui.Column().Style(style.Grow(1), style.Padding(widgets.Pad(widgets.SpaceMD, widgets.SpaceLG)), style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
		area := &r.jsonArea
		area.Label, area.Language, area.ReadOnly = "Document", editor.LanguageJSON, !ui.Untrack(editable)
		area.View(r.editValue, func(v string) {
			r.editDirty.Set(v != r.value.Peek())
		}).Style(style.Grow(1))
		ui.Watch(editable, func(ed, _ bool) {
			area.ReadOnly = !ed
			area.Refresh()
		})
		keymap.OnWhen(keymap.Save, func() bool {
			return r.a.KeysTo(r) && r.editDirty.Peek() && !r.conn.Config.ReadOnly && r.whole.Peek() && !r.truncated.Peek() && json.Valid([]byte(r.editValue.Peek()))
		}, saveJSON)
		prettyCache := watchPrettyJSON(r.editValue, editable)
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
			ui.Show(r.truncated, func() {
				// A document longer than the editor shows is not saved from it.
				ui.Text(func() string {
					return fmt.Sprintf("Loaded %s (first %s shown): too large to edit here; copy it or edit it with JSON.SET in the console.", widgets.HumanBytes(int64(len(r.value.Get()))), widgets.HumanBytes(stringStart))
				}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.Shrink(1))
				ui.Button("Copy All").OnClick(func() {
					r.a.WriteClipboard(r.value.Peek())
				})
			}, func() {
				ui.Show(editable, func() {
					ui.Show(func() bool { return !valid() }, func() {
						widgets.Appear(widgets.FormError("Not JSON.").Key("json-invalid"))
					}, func() {
						ui.Show(prettyCache.canFormat, func() {
							widgets.Appear(ui.Button("Format").Key("json-format")).OnClick(func() {
								pretty := prettyCache.format()
								r.editValue.Set(pretty)
								r.editDirty.Set(pretty != r.value.Peek())
							})
						})
					})
				})
			})
			ui.Spacer()
			ui.Show(func() bool { return r.editDirty.Get() && editable() }, func() {
				widgets.Appear(ui.Button("Revert").Key("json-revert")).OnClick(func() {
					r.editValue.Set(r.value.Peek())
					r.editDirty.Set(false)
				})
				widgets.OnClick(widgets.Appear(ui.PrimaryButton("Save").Key("json-save")), func() string {
					return widgets.When(!valid(), "The text is not valid JSON")
				}, saveJSON)
			})
		})
	})
}

// vectorState is the chosen element of a vector set: its vector and the
// elements most like it.
type vectorState struct {
	element *ui.Signal[string] // the element read
	loading *ui.Signal[bool]
	vector  *ui.Signal[[]float64]
	similar *ui.Signal[[]db.Field]
	err     *ui.Signal[string]
	attrs   *ui.Signal[string] // the attributes as edited
	area    editor.CodeArea
}

func (v *vectorState) ensure() {
	if v.element == nil {
		v.element = ui.NewSignal("")
	}
	if v.loading == nil {
		v.loading = ui.NewSignal(false)
	}
	if v.vector == nil {
		v.vector = ui.NewSignalFunc[[]float64](nil, nil)
	}
	if v.similar == nil {
		v.similar = ui.NewSignalFunc[[]db.Field](nil, nil)
	}
	if v.err == nil {
		v.err = ui.NewSignal("")
	}
	if v.attrs == nil {
		v.attrs = ui.NewSignal("")
	}
}

func (v *vectorState) reset() {
	v.ensure()
	v.element.Set("")
	v.loading.Set(false)
	v.vector.Set(nil)
	v.similar.Set(nil)
	v.err.Set("")
	v.attrs.Set("")
}

// similarShown is how many of the elements most like one are listed.
const similarShown = 10

// loadVector reads a vector set's element's vector, and the elements most
// like it.
func (r *Tab) loadVector(element string) {
	v := &r.vector
	v.ensure()
	v.element.Set(element)
	v.loading.Set(true)
	v.err.Set("")
	v.vector.Set(nil)
	v.similar.Set(nil)
	cfg, key, gen := r.conn.Config, r.selected.Peek(), r.valueGen
	kv := r.requireKV(v.loading, v.err)
	if kv == nil {
		return
	}
	r.loadLatest(func() bool { return gen == r.valueGen && v.element.Peek() == element }, v.loading, v.err, 30*time.Second, func(ctx context.Context) (func(), error) {
		start := time.Now()
		vector, err := kv.VectorOf(ctx, key, element)
		var similar []db.Field
		if err == nil {
			similar, err = kv.Similar(ctx, key, element, similarShown+1)
		}
		r.recordRead(cfg, "read the vector of "+element+" in vector set key "+key, int64(len(similar)), start, err)
		return func() {
			// Not the element itself, which is the most like it.
			v.vector.Set(vector)
			v.similar.Set(slices.DeleteFunc(similar, func(f db.Field) bool { return f.Name == element }))
		}, err
	})
}

// vectorDetail shows the chosen element of a vector set: its attributes,
// to edit, its vector, and the elements most like it.
func (r *Tab) vectorDetail(f db.Field) {
	v := &r.vector
	v.ensure()
	ui.Row().Style(style.Height(220), style.Padding(widgets.PadSectionY, widgets.PadSectionX), style.Gap(widgets.Space(widgets.SpaceMD)), style.Align(style.Stretch), style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0)).Children(func() {
		ui.Column().Style(style.Grow(1), style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
			ui.Text("Attributes of "+f.Name).Style(widgets.FontSize(widgets.TextSmall), style.FontWeight(style.Bold))
			v.area.Label, v.area.Language, v.area.ReadOnly = "Element attributes", editor.LanguageJSON, r.conn.Config.ReadOnly
			v.area.NoLineNumbers, v.area.NoFolding = true, true
			v.area.View(v.attrs).Style(style.Grow(1))
			ui.Watch(r.isReadOnly, func(ro, _ bool) {
				v.area.ReadOnly = ro
				v.area.Refresh()
			})
			ui.Show(func() bool { return !r.isReadOnly() && v.attrs.Get() != f.Value }, func() {
				valid := func() bool {
					a := strings.TrimSpace(v.attrs.Get())
					return a == "" || json.Valid([]byte(a))
				}
				ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
					ui.Show(func() bool { return !valid() }, func() {
						widgets.FormError("Not JSON.")
					})
					ui.Spacer()
					// Empty, they are removed, as VSETATTR does.
					widgets.OnClick(ui.Button("Save Attributes"), func() string {
						return widgets.When(!valid(), "The text is not valid JSON")
					}, func() {
						r.write([]string{"VSETATTR", r.selected.Peek(), f.Name, strings.TrimSpace(v.attrs.Peek())}, r.loadKey)
					})
				})
			})
		})
		ui.Column().Style(style.Width(320), style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
			ui.Show(v.loading, func() {
				ui.Column().Style(widgets.FlexFill, style.Align(style.Center), style.Justify(style.Center)).Children(func() {
					widgets.DelayedSpinner(v.loading, "Loading vector")
				})
			}, func() {
				ui.Show(func() bool { return v.err.Get() != "" }, func() {
					widgets.FormError(v.err).Selectable()
				}, func() {
					ui.Text(func() string {
						return fmt.Sprintf("Vector, %d dimensions", len(v.vector.Get()))
					}).Style(widgets.FontSize(widgets.TextSmall), style.FontWeight(style.Bold))
					ui.Text(func() string {
						parts := lists.Map(v.vector.Get(), func(x float64) string { return strconv.FormatFloat(x, 'g', 4, 64) })
						return "[" + widgets.OneLine(strings.Join(parts, ", "), 400) + "]"
					}).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor())).Selectable()
					ui.Text("Most like it").Style(widgets.FontSize(widgets.TextSmall), style.FontWeight(style.Bold))
					ui.List(v.similar, func(s db.Field) string { return s.Name }, func(s db.Field, _ ui.ListRow) {
						row := widgets.RowButton(s.Name, false)
						row.Children(func() {
							ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Width(style.Fill)).Children(func() {
								ui.Text(s.Name).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.SingleLine(true), style.Grow(1), style.Shrink(1))
								ui.Text(strconv.FormatFloat(s.Score, 'f', 3, 64)).Style(widgets.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()))
							})
						})
						row.OnClick(func() {
							if i := slices.IndexFunc(r.fields.Peek(), func(f db.Field) bool { return f.Name == s.Name }); i >= 0 {
								r.fieldRow.Set(i)
							}
						})
					}).Style(style.Grow(1)).Label("Elements most like it")
				})
			})
		})
	})
}

// addVector adds an element to the vector set shown: its vector typed as
// numbers, by spaces or commas, with its attributes when typed.
func (r *Tab) addVector() {
	element := strings.TrimSpace(r.newName.Peek())
	values := strings.FieldsFunc(r.newValue.Peek(), func(c rune) bool { return c == ' ' || c == ',' || c == '[' || c == ']' })
	for _, v := range values {
		if _, err := strconv.ParseFloat(v, 64); err != nil {
			r.a.ShowError("Not added", fmt.Sprintf("%q is not a number of the vector.", v))
			return
		}
	}
	attrs := strings.TrimSpace(r.newScore.Peek())
	switch {
	case element == "" || len(values) == 0:
		r.a.ShowError("Not added", "Name the element, and type its vector.")
		return
	case attrs != "" && !json.Valid([]byte(attrs)):
		r.a.ShowError("Not added", "The attributes are not JSON.")
		return
	}
	args := append([]string{"VADD", r.selected.Peek(), "VALUES", strconv.Itoa(len(values))}, values...)
	args = append(args, element)
	if attrs != "" {
		args = append(args, "SETATTR", attrs)
	}
	r.write(args, func() {
		r.newName.Set("")
		r.newValue.Set("")
		r.newScore.Set("")
		r.loadKey()
	})
}
