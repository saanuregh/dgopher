package redis

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/decode"
	"dgopher/internal/keymap"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo/ui"
)

// keyDetail holds the selected key's metadata, value, decoded view and edit inputs.
type keyDetail struct {
	selected  string
	info      db.KeyInfo
	value     string
	whole     bool // value is the whole string, not its start
	truncated bool // value exceeds stringStart, so editValue holds only its start
	strView   decodeView
	itemView  decodeView // the chosen item's
	itemName  string     // the item itemView and itemRaw were made for
	itemValue string
	itemRaw   string // the chosen item's value as stored, as shown
	binaryHex string // a string that is not UTF-8, as hex; "" for text
	// serverVersion is Redis's version, read once a string is saved.
	serverVersion string
	fields        []db.Field
	itemsPos      db.ItemsPos
	itemsDone     bool
	loadingKey    bool
	keyErr        string
	valueGen      int

	editValue string
	editDirty bool
	// valueArea edits a string's editValue, jsonArea a JSON document's.
	valueArea editor.CodeArea
	jsonArea  editor.CodeArea
	itemArea  editor.CodeArea // an item's value, read only
	fieldList ui.ListState
	fieldRow  int
	newName   string
	newValue  string
	newScore  string
	ttlIn     string
	ttlErr    string // why the TTL typed was not set
	fieldTTL  string // seconds, for the chosen hash field
	renameIn  string
	renaming  bool
}

func (r *Tab) keyView(c *ui.Context, a Host) {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	if r.selected == "" {
		ui.Column(c).Fill().Center().Gap(6).Children(func() {
			ui.Icon(c, widgets.IconKey).FontSize(widgets.IconDisplay).TextColor(pal.Muted)
			ui.Text(c, "Choose a key").TextColor(pal.Muted)
		})
		return
	}
	ui.Column(c).Fill().Children(func() {
		ui.Column(c).Padding(widgets.PadSectionY, widgets.PadSectionX).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(th.Border).Children(func() {
			ui.Row(c).Gap(8).Children(func() {
				if r.info.Type != "" {
					ui.Badge(c, strings.ToUpper(typeLabel(r.info.Type)))
				}
				if r.renaming {
					in := ui.TextInput(c, &r.renameIn).AutoFocus().Grow(1).Font(widgets.MonoFont).Label("New key name")
					if in.Submitted() && r.renameIn != "" && r.renameIn != r.selected {
						from, to := r.selected, r.renameIn
						// RENAMENX: never over a key that exists.
						r.write([]string{"RENAMENX", from, to}, func() {
							r.renaming = false
							r.rescan()
							r.open(to)
						})
					}
					if in.Shortcut(0, ui.KeyEscape) {
						r.renaming = false
					}
				} else {
					ui.Text(c, r.selected).Font(widgets.MonoFont).Bold().SingleLine().Grow(1).Shrink(1).Selectable()
				}
				if widgets.IconButton(c, widgets.IconCopy, "Copy key name").Clicked() {
					a.WriteClipboard(r.selected)
				}
				if widgets.IconButton(c, widgets.IconRefresh, "Refresh the value").Clicked() {
					r.loadKey()
				}
				if !r.conn.Config.ReadOnly {
					if widgets.IconButton(c, widgets.IconPencil, "Rename").Clicked() {
						r.renaming, r.renameIn = true, r.selected
					}
					if widgets.IconButton(c, widgets.IconTrash, keymap.Hint("Delete key", keymap.DeleteRows)).Clicked() {
						r.askDelete(r.selected)
					}
				}
			})
			ui.Row(c).Gap(14).Children(func() {
				meta := func(label, value string) {
					ui.Row(c).Gap(4).Children(func() {
						ui.Text(c, label).FontSize(widgets.TextSmall).TextColor(pal.Muted)
						ui.Text(c, value).FontSize(widgets.TextSmall)
					})
				}
				unit := "items"
				if r.info.Type == "string" {
					unit = "bytes"
				}
				meta("Size", fmt.Sprintf("%d %s", r.info.Length, unit))
				if r.info.Memory >= 0 {
					meta("Memory", widgets.HumanBytes(r.info.Memory))
				}
				ttl := "none"
				if r.info.TTL > 0 {
					ttl = r.info.TTL.Round(time.Second).String()
				}
				meta("TTL", ttl)
				if r.info.Type == "none" {
					ui.Text(c, "This key no longer exists.").FontSize(widgets.TextSmall).TextColor(th.Warning)
				}
				ui.Spacer(c)
				if r.ttlErr != "" {
					ui.Text(c, r.ttlErr).FontSize(widgets.TextSmall).TextColor(th.Danger)
				}
				if !r.conn.Config.ReadOnly {
					ui.TextInput(c, &r.ttlIn).Placeholder("TTL seconds").Width(110).FontSize(widgets.TextSmall).Label("TTL in seconds")
					if ui.Button(c, "Set TTL").Clicked() {
						r.ttlErr = ""
						if secs, err := strconv.Atoi(strings.TrimSpace(r.ttlIn)); err == nil && secs > 0 {
							r.write([]string{"EXPIRE", r.selected, strconv.Itoa(secs)}, r.loadKey)
						} else if strings.TrimSpace(r.ttlIn) == "" {
							r.write([]string{"PERSIST", r.selected}, r.loadKey)
						} else {
							r.ttlErr = ttlInvalid
						}
					}
				}
			})
		})
		if r.keyErr != "" {
			ui.Text(c, r.keyErr).TextColor(th.Danger).Padding(12)
			return
		}
		if r.loadingKey && r.info.Type == "" {
			return
		}
		r.valueView(c, a)
	})
}

func (r *Tab) valueView(c *ui.Context, a Host) {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	ro := r.conn.Config.ReadOnly
	key := r.selected
	switch r.info.Type {
	case "string":
		r.stringView(c, a)
		return
	case "ReJSON-RL":
		r.jsonView(c, ro)
		return
	case "TSDB-TYPE":
		r.seriesView(c, ro)
		return
	case "none", "":
		return
	}
	if !slices.Contains(itemTypes, r.info.Type) {
		ui.Text(c, "The browser has no viewer for a "+typeLabel(r.info.Type)+": read and change it with its commands in the console.").
			FontSize(widgets.TextBody).TextColor(pal.Muted).Padding(12, 14)
		return
	}
	if r.info.Type == "stream" {
		ui.Row(c).Padding(6, 14).Children(func() {
			if ui.Segmented(c, &r.stream.panel, "Entries", "Consumer Groups").Label("Stream view").Changed() && r.stream.panel == streamGroups {
				r.loadGroups()
			}
		})
		if r.stream.panel == streamGroups {
			r.groupsView(c)
			return
		}
	}
	r.itemsTable(c)
	r.itemDetail(c)
	if ro {
		return
	}
	// Add, change and remove items.
	ui.Row(c).Padding(widgets.PadSectionY, widgets.PadSectionX).Gap(6).BorderWidth(1, 0, 0, 0).BorderColor(th.Border).Children(func() {
		r.addItemFields(c, key)
		if r.fieldRow >= 0 && r.fieldRow < len(r.fields) && ui.Button(c, "Remove Chosen").Clicked() {
			r.writeAsking(removeItemArgs(r.info.Type, key, r.fields[r.fieldRow]), "The chosen item is removed from "+key+".", r.loadKey)
		}
	})
}

// itemColumns are the columns of the items table of a key of type kind.
func (r *Tab) itemColumns(kind string) []ui.TableColumn {
	var cols []ui.TableColumn
	switch kind {
	case "hash":
		cols = []ui.TableColumn{{Title: "Field", Width: 220}, {Title: "Value"}}
		if r.conn.KV().FieldExpiry() {
			cols = append(cols, ui.TableColumn{Title: "TTL", Width: 90, Align: ui.End})
		}
	case "list":
		cols = []ui.TableColumn{{Title: "Index", Width: 70, Align: ui.End}, {Title: "Value"}}
	case "set":
		cols = []ui.TableColumn{{Title: "Member"}}
	case "zset":
		cols = []ui.TableColumn{{Title: "Member"}, {Title: "Score", Width: 120, Align: ui.End}}
	case "stream":
		cols = []ui.TableColumn{{Title: "ID", Width: 200}, {Title: "Fields"}}
	case "array":
		cols = []ui.TableColumn{{Title: "Index", Width: 90, Align: ui.End}, {Title: "Value"}}
	case "vectorset":
		cols = []ui.TableColumn{{Title: "Element", Width: 260}, {Title: "Attributes"}}
	}
	return cols
}

// itemsTable lists the key's items read so far, and reads more.
func (r *Tab) itemsTable(c *ui.Context) {
	pal := widgets.PaletteOf(c)
	cols := r.itemColumns(r.info.Type)
	r.fieldList.Selected = &r.fieldRow
	ui.Table(c, &r.fieldList, cols, len(r.fields), func(row, col int) {
		f := r.fields[row]
		var text string
		switch {
		case r.info.Type == "zset" && col == 1:
			text = strconv.FormatFloat(f.Score, 'g', -1, 64)
		case r.info.Type == "hash" && col == 2:
			if f.TTL > 0 {
				text = f.TTL.Round(time.Second).String()
			}
		case r.info.Type == "set" || r.info.Type == "zset":
			text = f.Value
		case col == 0:
			text = f.Name
		default:
			text = f.Value
		}
		ui.Text(c, widgets.OneLine(text, 300)).Font(widgets.MonoFont).FontSize(widgets.TextSmall).SingleLine()
	}).Grow(1).Label("Items")
	if !r.itemsDone {
		ui.Row(c).Padding(4, 14).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf("Showing %d of %d items.", len(r.fields), r.info.Length)).FontSize(widgets.TextSmall).TextColor(pal.Muted)
			if widgets.Clicked(ui.Button(c, "Load More"), widgets.When(r.loadingKey, "The key is being read")) {
				r.loadMore()
			}
		})
	}
}

// addItemFields are the inputs and buttons that add an item to the key,
// or change the chosen one, as its type does.
func (r *Tab) addItemFields(c *ui.Context, key string) {
	switch r.info.Type {
	case "hash":
		ui.TextInput(c, &r.newName).Placeholder("Field").Width(160).Label("Field")
		ui.TextInput(c, &r.newValue).Placeholder("Value").Grow(1).Label("Value")
		if ui.Button(c, "Set").Clicked() && r.newName != "" {
			args, then := []string{"HSET", key, r.newName, r.newValue}, func() { r.newName, r.newValue = "", ""; r.loadKey() }
			if slices.ContainsFunc(r.fields, func(f db.Field) bool { return f.Name == r.newName }) {
				r.writeAsking(args, "The field "+r.newName+" exists: its value is replaced.", then)
			} else {
				r.write(args, then)
			}
		}
		if r.fieldRow >= 0 && r.fieldRow < len(r.fields) && r.conn.KV().FieldExpiry() {
			field := r.fields[r.fieldRow].Name
			ui.TextInput(c, &r.fieldTTL).Placeholder("TTL seconds").Width(100).Label("Field TTL in seconds")
			if ui.Button(c, "Expire Field").Clicked() {
				if secs, err := strconv.Atoi(strings.TrimSpace(r.fieldTTL)); err == nil && secs > 0 {
					r.write([]string{"HEXPIRE", key, strconv.Itoa(secs), "FIELDS", "1", field}, func() { r.fieldTTL = ""; r.loadKey() })
				}
			}
			if r.fields[r.fieldRow].TTL > 0 && ui.Button(c, "Persist Field").Clicked() {
				r.write([]string{"HPERSIST", key, "FIELDS", "1", field}, r.loadKey)
			}
		}
	case "list":
		ui.TextInput(c, &r.newValue).Placeholder("Value").Grow(1).Label("Value")
		if ui.Button(c, "Append").Clicked() {
			r.write([]string{"RPUSH", key, r.newValue}, func() { r.newValue = ""; r.loadKey() })
		}
		if r.fieldRow >= 0 && r.fieldRow < len(r.fields) && ui.Button(c, "Replace Chosen").Clicked() {
			f := r.fields[r.fieldRow]
			r.write([]string{"EVAL", replaceListItem, "1", key, f.Name, f.Value, r.newValue}, func() { r.newValue = ""; r.loadKey() })
		}
	case "set":
		ui.TextInput(c, &r.newValue).Placeholder("Member").Grow(1).Label("Member")
		if ui.Button(c, "Add").Clicked() {
			r.write([]string{"SADD", key, r.newValue}, func() { r.newValue = ""; r.loadKey() })
		}
	case "zset":
		ui.TextInput(c, &r.newValue).Placeholder("Member").Grow(1).Label("Member")
		ui.TextInput(c, &r.newScore).Placeholder("Score").Width(90).Label("Score")
		if ui.Button(c, "Add").Clicked() {
			if _, err := strconv.ParseFloat(r.newScore, 64); err == nil {
				r.write([]string{"ZADD", key, r.newScore, r.newValue}, func() { r.newValue, r.newScore = "", ""; r.loadKey() })
			}
		}
	case "array":
		ui.TextInput(c, &r.newName).Placeholder("Index").Width(100).Font(widgets.MonoFont).Label("Index")
		ui.TextInput(c, &r.newValue).Placeholder("Value").Grow(1).Label("Value")
		if widgets.Clicked(ui.Button(c, "Set"), widgets.When(strings.TrimSpace(r.newName) == "", "Type an index first")) {
			r.write([]string{"ARSET", key, strings.TrimSpace(r.newName), r.newValue}, func() { r.newName, r.newValue = "", ""; r.loadKey() })
		}
		if ui.Button(c, "Insert").Tooltip("At the array's next index").Clicked() {
			r.write([]string{"ARINSERT", key, r.newValue}, func() { r.newValue = ""; r.loadKey() })
		}
	case "vectorset":
		ui.TextInput(c, &r.newName).Placeholder("Element").Width(140).Font(widgets.MonoFont).Label("Element")
		ui.TextInput(c, &r.newValue).Placeholder("Vector, e.g. 0.1 0.5 0.2").Grow(1).Font(widgets.MonoFont).Label("Vector")
		ui.TextInput(c, &r.newScore).Placeholder("Attributes as JSON").Width(180).Font(widgets.MonoFont).Label("Attributes")
		if ui.Button(c, "Add").Clicked() {
			r.addVector()
		}
	case "stream":
		ui.TextInput(c, &r.newName).Placeholder("ID, * for the next").Width(140).Font(widgets.MonoFont).Label("Entry ID")
		ui.TextInput(c, &r.newValue).Placeholder("field value field value").Font(widgets.MonoFont).Grow(1).Label("Entry fields")
		if ui.Button(c, "Add Entry").Clicked() {
			r.addEntry()
		}
	}
}

// removeItemArgs is the command that removes item f of a key of type kind.
func removeItemArgs(kind, key string, f db.Field) []string {
	var args []string
	switch kind {
	case "hash":
		args = []string{"HDEL", key, f.Name}
	case "list":
		// The item at its index, not the first of the same value;
		// none when the list changed meanwhile.
		args = []string{"EVAL", removeListItem, "1", key, f.Name, f.Value}
	case "stream":
		args = []string{"XDEL", key, f.Name}
	case "array":
		args = []string{"ARDEL", key, f.Name}
	case "vectorset":
		args = []string{"VREM", key, f.Name}
	case "set":
		args = []string{"SREM", key, f.Value}
	case "zset":
		args = []string{"ZREM", key, f.Value}
	}
	return args
}

// itemDetail shows the chosen item's value whole, decoded where its
// first bytes name a format.
func (r *Tab) itemDetail(c *ui.Context) {
	if r.fieldRow < 0 || r.fieldRow >= len(r.fields) {
		return
	}
	f := r.fields[r.fieldRow]
	if r.info.Type == "vectorset" {
		r.vectorDetail(c, f)
		return
	}
	// Made once for each item: comparing the strings shared is cheap.
	if r.itemName != f.Name || r.itemValue != f.Value {
		r.itemName, r.itemValue = f.Name, f.Value
		r.itemView, r.itemRaw = newDecodeView(f.Value), widgets.TextStart(decode.Text([]byte(f.Value)), stringStart)
	}
	th := c.Theme()
	ui.Column(c).Height(200).Padding(widgets.PadSectionY, widgets.PadSectionX).Gap(6).BorderWidth(1, 0, 0, 0).BorderColor(th.Border).Children(func() {
		if !r.itemView.view(c, f.Value, "Item", r.a.Background) {
			area := &r.itemArea
			area.Label, area.Language, area.ReadOnly, area.NoLineNumbers, area.NoFolding = "Item value", editor.LanguageDetected, true, true, true
			el, _ := area.View(c, &r.itemRaw)
			el.Grow(1)
		}
	})
}

// removeListItem removes the item of a list at an index, when it still
// holds the value shown: it marks it with a value no list holds, then
// removes the mark, atomically. Without TIME, which Redis before 5 does
// not let a script write after.
const removeListItem = `local v = redis.call('LINDEX', KEYS[1], ARGV[1])
if v ~= ARGV[2] then return redis.error_reply('the list changed: reload it') end
local mark = '\0dgopher-removed\0'
redis.call('LSET', KEYS[1], ARGV[1], mark)
return redis.call('LREM', KEYS[1], 1, mark)`

// replaceListItem sets the item of a list at an index, when it still
// holds the value shown.
const replaceListItem = `if redis.call('LINDEX', KEYS[1], ARGV[1]) ~= ARGV[2] then return redis.error_reply('the list changed: reload it') end
return redis.call('LSET', KEYS[1], ARGV[1], ARGV[3])`

// addEntry adds an entry to the stream shown: its fields typed as the
// console takes arguments, by pairs.
func (r *Tab) addEntry() {
	fields, err := db.SplitCommand(r.newValue)
	switch {
	case err != nil:
		r.a.ShowReport(widgets.ErrorReportOf("Not added", err))
		return
	case len(fields) == 0 || len(fields)%2 != 0:
		r.a.ShowError("Not added", "An entry's fields go by pairs: a field, then its value.")
		return
	}
	id := cmp.Or(strings.TrimSpace(r.newName), "*")
	r.write(append([]string{"XADD", r.selected, id}, fields...), func() { r.newName, r.newValue = "", ""; r.loadKey() })
}
