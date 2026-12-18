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
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// keyDetail holds the selected key's metadata, value, decoded view and edit inputs.
type keyDetail struct {
	selected  *ui.Signal[string]
	info      *ui.Signal[db.KeyInfo]
	value     *ui.Signal[string]
	whole     *ui.Signal[bool] // value is the whole string, not its start
	truncated *ui.Signal[bool] // value exceeds stringStart, so editValue holds only its start
	strView   decodeView
	itemView  decodeView // the chosen item's
	itemName  string     // the item itemView and itemRaw were made for
	itemValue string
	itemRaw   *ui.Signal[string] // the chosen item's value as stored, as shown
	binaryHex *ui.Signal[string] // a string that is not UTF-8, as hex; "" for text
	// serverVersion is Redis's version, read once a string is saved.
	serverVersion string
	fields        *ui.Signal[[]db.Field]
	itemsPos      db.ItemsPos
	itemsDone     *ui.Signal[bool]
	loadingKey    *ui.Signal[bool]
	keyErr        *ui.Signal[string]
	valueGen      int

	editValue *ui.Signal[string]
	editDirty *ui.Signal[bool]
	// valueArea edits a string's editValue, jsonArea a JSON document's.
	valueArea editor.CodeArea
	jsonArea  editor.CodeArea
	itemArea  editor.CodeArea // an item's value, read only
	fieldRow  *ui.Signal[int]
	newName   *ui.Signal[string]
	newValue  *ui.Signal[string]
	newScore  *ui.Signal[string]
	ttlIn     *ui.Signal[string]
	ttlErr    *ui.Signal[string] // why the TTL typed was not set
	fieldTTL  *ui.Signal[string] // seconds, for the chosen hash field
	renameIn  *ui.Signal[string]
	renaming  *ui.Signal[bool]
}

func (k *keyDetail) ensure() {
	if k.selected != nil {
		return
	}
	k.selected = ui.NewSignal("")
	k.info = ui.NewSignal(db.KeyInfo{})
	k.value = ui.NewSignal("")
	k.whole = ui.NewSignal(false)
	k.truncated = ui.NewSignal(false)
	k.strView.ensure()
	k.itemView.ensure()
	k.itemRaw = ui.NewSignal("")
	k.binaryHex = ui.NewSignal("")
	k.fields = ui.NewSignalFunc[[]db.Field](nil, nil)
	k.itemsDone = ui.NewSignal(false)
	k.loadingKey = ui.NewSignal(false)
	k.keyErr = ui.NewSignal("")
	k.editValue = ui.NewSignal("")
	k.editDirty = ui.NewSignal(false)
	k.fieldRow = ui.NewSignal(-1)
	k.newName = ui.NewSignal("")
	k.newValue = ui.NewSignal("")
	k.newScore = ui.NewSignal("")
	k.ttlIn = ui.NewSignal("")
	k.ttlErr = ui.NewSignal("")
	k.fieldTTL = ui.NewSignal("")
	k.renameIn = ui.NewSignal("")
	k.renaming = ui.NewSignal(false)
}

func (r *Tab) keyView(a Host) {
	ui.Show(func() bool { return r.selected.Get() == "" }, func() {
		widgets.EmptyState(widgets.IconKey, "Choose a key", "", nil)
	}, func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Padding(widgets.PadSectionY, widgets.PadSectionX), s.Gap(widgets.Space(widgets.SpaceSM)), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
				ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Center)).Children(func() {
					ui.Show(func() bool { return r.info.Get().Type != "" }, func() {
						ui.Badge(func() string { return strings.ToUpper(typeLabel(r.info.Get().Type)) })
					})
					ui.Show(r.renaming, func() {
						ui.TextInputBase(r.renameIn).OnSubmit(func() {
							from, to := r.selected.Peek(), r.renameIn.Peek()
							if to != "" && to != from {
								// RENAMENX: never over a key that exists.
								r.write([]string{"RENAMENX", from, to}, func() {
									r.renaming.Set(false)
									r.rescan()
									r.open(to)
								})
							}
						}).AutoFocus().Style(widgets.InlineEditStyle, s.Grow(1), s.Shrink(1), s.Font(widgets.MonoFont), s.FontWeight(s.Bold)).Label("New key name").OnShortcut(0, ui.KeyEscape, func() {
							r.renaming.Set(false)
						})
					}, func() {
						ui.Row().Style(widgets.InlineDisplayStyle, s.Grow(1), s.Shrink(1), s.Align(s.Center)).Children(func() {
							ui.Text(r.selected).Style(s.Font(widgets.MonoFont), s.FontWeight(s.Bold), s.SingleLine(true), s.Grow(1), s.Shrink(1)).Selectable()
						})
					})
					widgets.IconButton(widgets.IconCopy, "Copy key name").OnClick(func() {
						a.WriteClipboard(r.selected.Peek())
					})
					widgets.IconButton(widgets.IconRefresh, "Refresh the value").OnClick(r.loadKey)
					ui.Show(func() bool { return !r.isReadOnly() }, func() {
						widgets.IconButton(widgets.IconPencil, "Rename").OnClick(func() {
							r.renameIn.Set(r.selected.Peek())
							r.renaming.Set(true)
						})
						widgets.IconButton(widgets.IconTrash, "Delete key").Tooltip(keymap.HintFn("Delete key", keymap.DeleteRows)).OnClick(func() {
							r.askDelete(r.selected.Peek())
						})
					})
				})
				ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceLG))).Children(func() {
					meta := func(label string, value func() string) {
						ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceXS))).Children(func() {
							ui.Text(label).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
							ui.Text(value).Style(widgets.FontSize(widgets.TextSmall))
						})
					}
					meta("Size", func() string {
						info := r.info.Get()
						unit := "items"
						if info.Type == "string" {
							unit = "bytes"
						}
						return fmt.Sprintf("%d %s", info.Length, unit)
					})
					ui.Show(func() bool { return r.info.Get().Memory >= 0 }, func() {
						meta("Memory", func() string { return widgets.HumanBytes(r.info.Get().Memory) })
					})
					meta("TTL", func() string {
						if ttl := r.info.Get().TTL; ttl > 0 {
							return ttl.Round(time.Second).String()
						}
						return "none"
					})
					ui.Show(func() bool { return r.info.Get().Type == "none" }, func() {
						ui.Text("This key no longer exists.").Style(widgets.FontSize(widgets.TextSmall), s.TextColor(s.Palette.Warning))
					})
					ui.Spacer()
					ui.Show(func() bool { return r.ttlErr.Get() != "" }, func() {
						widgets.FormError(r.ttlErr)
					})
					ui.Show(func() bool { return !r.isReadOnly() }, func() {
						ui.TextInput(r.ttlIn).Placeholder("TTL seconds").Style(s.Width(110), widgets.FontSize(widgets.TextSmall)).Label("TTL in seconds")
						ui.Button("Set TTL").OnClick(func() {
							r.ttlErr.Set("")
							trimmed := strings.TrimSpace(r.ttlIn.Peek())
							if secs, err := strconv.Atoi(trimmed); err == nil && secs > 0 {
								r.write([]string{"EXPIRE", r.selected.Peek(), strconv.Itoa(secs)}, r.loadKey)
							} else if trimmed == "" {
								r.write([]string{"PERSIST", r.selected.Peek()}, r.loadKey)
							} else {
								r.ttlErr.Set(ttlInvalid)
							}
						})
					})
				})
			})
			ui.Show(func() bool { return r.keyErr.Get() != "" }, func() {
				widgets.FormError(r.keyErr).Style(s.Padding(widgets.Pad(widgets.SpaceMD)))
			}, func() {
				ui.DynamicOn(func() string {
					info := r.info.Get()
					if r.loadingKey.Get() && info.Type == "" {
						return ""
					}
					return info.Type
				}, func(typ string) {
					r.valueView(a, typ)
				})
			})
		})
	})
}

func (r *Tab) valueView(a Host, typ string) {
	switch typ {
	case "string":
		r.stringView(a)
		return
	case "ReJSON-RL":
		r.jsonView()
		return
	case "TSDB-TYPE":
		r.seriesView()
		return
	case "":
		ui.Column().Style(widgets.FlexFill, s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			widgets.DelayedSpinner(r.loadingKey, "Loading key")
		})
		return
	case "none":
		return
	}
	if !slices.Contains(itemTypes, typ) {
		ui.Text("The browser has no viewer for a "+typeLabel(typ)+": read and change it with its commands in the console.").
			Style(s.TextColor(widgets.MutedColor()), s.Padding(widgets.Pad(widgets.SpaceMD, widgets.SpaceLG)))
		return
	}
	itemsBody := func() {
		r.itemsTable(typ)
		r.itemDetail(typ)
		ui.Show(func() bool { return !r.isReadOnly() }, func() {
			// Add, change and remove items.
			ui.Row().Style(s.Padding(widgets.PadSectionY, widgets.PadSectionX), s.Gap(widgets.Space(widgets.SpaceSM)), s.BorderColor(s.Palette.Border), s.BorderWidth(1, 0, 0, 0)).Children(func() {
				r.addItemFields(typ)
				ui.Show(func() bool {
					row := r.fieldRow.Get()
					return row >= 0 && row < len(r.fields.Get())
				}, func() {
					ui.Button("Remove Chosen").OnClick(func() {
						row, fields := r.fieldRow.Peek(), r.fields.Peek()
						if row >= 0 && row < len(fields) {
							key := r.selected.Peek()
							r.writeAsking(removeItemArgs(typ, key, fields[row]), "The chosen item is removed from "+key+".", r.loadKey)
						}
					})
				})
			})
		})
	}
	if typ == "stream" {
		ui.Row().Style(s.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceLG))).Children(func() {
			ui.Segmented(r.stream.panel, "Entries", "Consumer Groups").Label("Stream view").OnChange(func() {
				if r.stream.panel.Peek() == streamGroups {
					r.loadGroups()
				}
			})
		})
		ui.Show(func() bool { return r.stream.panel.Get() == streamGroups }, func() {
			r.groupsView()
		}, itemsBody)
		return
	}
	itemsBody()
}

// itemColumns are the columns of the items table of a key of type kind.
func (r *Tab) itemColumns(kind string) []ui.TableColumn {
	var cols []ui.TableColumn
	switch kind {
	case "hash":
		cols = []ui.TableColumn{{Title: "Field", Width: 220}, {Title: "Value"}}
		if kv := r.conn.KV(); kv != nil && kv.FieldExpiry() {
			cols = append(cols, ui.TableColumn{Title: "TTL", Width: 90, Align: s.End})
		}
	case "list":
		cols = []ui.TableColumn{{Title: "Index", Width: 70, Align: s.End}, {Title: "Value"}}
	case "set":
		cols = []ui.TableColumn{{Title: "Member"}}
	case "zset":
		cols = []ui.TableColumn{{Title: "Member"}, {Title: "Score", Width: 120, Align: s.End}}
	case "stream":
		cols = []ui.TableColumn{{Title: "ID", Width: 200}, {Title: "Fields"}}
	case "array":
		cols = []ui.TableColumn{{Title: "Index", Width: 90, Align: s.End}, {Title: "Value"}}
	case "vectorset":
		cols = []ui.TableColumn{{Title: "Element", Width: 260}, {Title: "Attributes"}}
	}
	return cols
}

// itemsTable lists the key's items read so far, and reads more.
func (r *Tab) itemsTable(typ string) {
	cols := r.itemColumns(typ)
	ui.Table(func() []indexedRow[db.Field] { return indexedRows(r.fields.Get()) }, func(it indexedRow[db.Field]) int { return it.index }, cols, func(it indexedRow[db.Field], col int) {
		f := it.item
		var text string
		switch {
		case typ == "zset" && col == 1:
			text = strconv.FormatFloat(f.Score, 'g', -1, 64)
		case typ == "hash" && col == 2:
			if f.TTL > 0 {
				text = f.TTL.Round(time.Second).String()
			}
		case typ == "set" || typ == "zset":
			text = f.Value
		case col == 0:
			text = f.Name
		default:
			text = f.Value
		}
		ui.Text(widgets.OneLine(text, 300)).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), s.SingleLine(true))
	}).Select(r.fieldRow).Style(s.Grow(1)).Label("Items")
	ui.Show(func() bool { return !r.itemsDone.Get() }, func() {
		ui.Row().Style(s.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceLG)), s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Center)).Children(func() {
			ui.Text(func() string {
				return fmt.Sprintf("Showing %d of %d items.", len(r.fields.Get()), r.info.Get().Length)
			}).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
			widgets.OnClick(ui.Button("Load More"), func() string {
				return widgets.When(r.loadingKey.Get(), "The key is being read")
			}, r.loadMore)
		})
	})
}

// addItemFields are the inputs and buttons that add an item to the key,
// or change the chosen one, as its type does.
func (r *Tab) addItemFields(typ string) {
	switch typ {
	case "hash":
		ui.TextInput(r.newName).Placeholder("Field").Style(s.Width(160)).Label("Field")
		ui.TextInput(r.newValue).Placeholder("Value").Style(s.Grow(1)).Label("Value")
		ui.Button("Set").OnClick(func() {
			name := r.newName.Peek()
			if name == "" {
				return
			}
			key, val := r.selected.Peek(), r.newValue.Peek()
			args, then := []string{"HSET", key, name, val}, func() {
				r.newName.Set("")
				r.newValue.Set("")
				r.loadKey()
			}
			if slices.ContainsFunc(r.fields.Peek(), func(f db.Field) bool { return f.Name == name }) {
				r.writeAsking(args, "The field "+name+" exists: its value is replaced.", then)
			} else {
				r.write(args, then)
			}
		})
		if kv := r.conn.KV(); kv != nil && kv.FieldExpiry() {
			hasRow := func() bool {
				row := r.fieldRow.Get()
				return row >= 0 && row < len(r.fields.Get())
			}
			ui.Show(hasRow, func() {
				ui.TextInput(r.fieldTTL).Placeholder("TTL seconds").Style(s.Width(100)).Label("Field TTL in seconds")
				ui.Button("Expire Field").OnClick(func() {
					row, fields := r.fieldRow.Peek(), r.fields.Peek()
					if row < 0 || row >= len(fields) {
						return
					}
					if secs, err := strconv.Atoi(strings.TrimSpace(r.fieldTTL.Peek())); err == nil && secs > 0 {
						r.write([]string{"HEXPIRE", r.selected.Peek(), strconv.Itoa(secs), "FIELDS", "1", fields[row].Name}, func() {
							r.fieldTTL.Set("")
							r.loadKey()
						})
					}
				})
				ui.Show(func() bool {
					row, fields := r.fieldRow.Get(), r.fields.Get()
					return row >= 0 && row < len(fields) && fields[row].TTL > 0
				}, func() {
					ui.Button("Persist Field").OnClick(func() {
						row, fields := r.fieldRow.Peek(), r.fields.Peek()
						if row >= 0 && row < len(fields) {
							r.write([]string{"HPERSIST", r.selected.Peek(), "FIELDS", "1", fields[row].Name}, r.loadKey)
						}
					})
				})
			})
		}
	case "list":
		ui.TextInput(r.newValue).Placeholder("Value").Style(s.Grow(1)).Label("Value")
		ui.Button("Append").OnClick(func() {
			r.write([]string{"RPUSH", r.selected.Peek(), r.newValue.Peek()}, func() {
				r.newValue.Set("")
				r.loadKey()
			})
		})
		ui.Show(func() bool {
			row := r.fieldRow.Get()
			return row >= 0 && row < len(r.fields.Get())
		}, func() {
			ui.Button("Replace Chosen").OnClick(func() {
				row, fields := r.fieldRow.Peek(), r.fields.Peek()
				if row >= 0 && row < len(fields) {
					f := fields[row]
					r.write([]string{"EVAL", replaceListItem, "1", r.selected.Peek(), f.Name, f.Value, r.newValue.Peek()}, func() {
						r.newValue.Set("")
						r.loadKey()
					})
				}
			})
		})
	case "set":
		ui.TextInput(r.newValue).Placeholder("Member").Style(s.Grow(1)).Label("Member")
		ui.Button("Add").OnClick(func() {
			r.write([]string{"SADD", r.selected.Peek(), r.newValue.Peek()}, func() {
				r.newValue.Set("")
				r.loadKey()
			})
		})
	case "zset":
		ui.TextInput(r.newValue).Placeholder("Member").Style(s.Grow(1)).Label("Member")
		ui.TextInput(r.newScore).Placeholder("Score").Style(s.Width(90)).Label("Score")
		ui.Button("Add").OnClick(func() {
			score := r.newScore.Peek()
			if _, err := strconv.ParseFloat(score, 64); err == nil {
				r.write([]string{"ZADD", r.selected.Peek(), score, r.newValue.Peek()}, func() {
					r.newValue.Set("")
					r.newScore.Set("")
					r.loadKey()
				})
			}
		})
	case "array":
		ui.TextInput(r.newName).Placeholder("Index").Style(s.Width(100), s.Font(widgets.MonoFont)).Label("Index")
		ui.TextInput(r.newValue).Placeholder("Value").Style(s.Grow(1)).Label("Value")
		widgets.OnClick(ui.Button("Set"), func() string {
			return widgets.When(strings.TrimSpace(r.newName.Get()) == "", "Type an index first")
		}, func() {
			r.write([]string{"ARSET", r.selected.Peek(), strings.TrimSpace(r.newName.Peek()), r.newValue.Peek()}, func() {
				r.newName.Set("")
				r.newValue.Set("")
				r.loadKey()
			})
		})
		ui.Button("Insert").Tooltip("At the array's next index").OnClick(func() {
			r.write([]string{"ARINSERT", r.selected.Peek(), r.newValue.Peek()}, func() {
				r.newValue.Set("")
				r.loadKey()
			})
		})
	case "vectorset":
		ui.TextInput(r.newName).Placeholder("Element").Style(s.Width(140), s.Font(widgets.MonoFont)).Label("Element")
		ui.TextInput(r.newValue).Placeholder("Vector, e.g. 0.1 0.5 0.2").Style(s.Grow(1), s.Font(widgets.MonoFont)).Label("Vector")
		ui.TextInput(r.newScore).Placeholder("Attributes as JSON").Style(s.Width(180), s.Font(widgets.MonoFont)).Label("Attributes")
		ui.Button("Add").OnClick(r.addVector)
	case "stream":
		ui.TextInput(r.newName).Placeholder("ID, * for the next").Style(s.Width(140), s.Font(widgets.MonoFont)).Label("Entry ID")
		ui.TextInput(r.newValue).Placeholder("field value field value").Style(s.Font(widgets.MonoFont), s.Grow(1)).Label("Entry fields")
		ui.Button("Add Entry").OnClick(r.addEntry)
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
func (r *Tab) itemDetail(typ string) {
	chosen := func() (db.Field, bool) {
		row, fields := r.fieldRow.Get(), r.fields.Get()
		if row < 0 || row >= len(fields) {
			return db.Field{}, false
		}
		return fields[row], true
	}
	if typ == "vectorset" {
		ui.Watch(func() db.Field {
			f, ok := chosen()
			if !ok {
				return db.Field{}
			}
			return f
		}, func(f, _ db.Field) {
			if f.Name != "" && r.vector.element.Peek() != f.Name {
				r.loadVector(f.Name)
				r.vector.attrs.Set(f.Value)
			}
		})
		ui.DynamicOn(func() db.Field {
			f, ok := chosen()
			if !ok {
				return db.Field{}
			}
			return f
		}, func(f db.Field) {
			if f.Name != "" {
				r.vectorDetail(f)
			}
		})
		return
	}
	ui.Show(func() bool {
		_, ok := chosen()
		return ok
	}, func() {
		ui.Watch(func() db.Field {
			f, _ := chosen()
			return f
		}, func(f, _ db.Field) {
			// Made once for each item: comparing the strings shared is cheap.
			if r.itemName != f.Name || r.itemValue != f.Value {
				r.itemName, r.itemValue = f.Name, f.Value
				r.itemView.reset(f.Value)
				r.itemRaw.Set(widgets.TextStart(decode.Text([]byte(f.Value)), stringStart))
			}
		})
		ui.Column().Style(s.Height(200), s.Padding(widgets.PadSectionY, widgets.PadSectionX), s.Gap(widgets.Space(widgets.SpaceSM)), s.BorderColor(s.Palette.Border), s.BorderWidth(1, 0, 0, 0)).Children(func() {
			r.itemView.view(func() string {
				f, _ := chosen()
				return f.Value
			}, "Item", r.a.Background, func() {
				area := &r.itemArea
				area.Label, area.Language, area.ReadOnly, area.NoLineNumbers, area.NoFolding = "Item value", editor.LanguageDetected, true, true, true
				area.View(r.itemRaw).Style(s.Grow(1))
			})
		})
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
	fields, err := db.SplitCommand(r.newValue.Peek())
	switch {
	case err != nil:
		r.a.ShowReport(widgets.ErrorReportOf("Not added", err))
		return
	case len(fields) == 0 || len(fields)%2 != 0:
		r.a.ShowError("Not added", "An entry's fields go by pairs: a field, then its value.")
		return
	}
	id := cmp.Or(strings.TrimSpace(r.newName.Peek()), "*")
	r.write(append([]string{"XADD", r.selected.Peek(), id}, fields...), func() {
		r.newName.Set("")
		r.newValue.Set("")
		r.loadKey()
	})
}
