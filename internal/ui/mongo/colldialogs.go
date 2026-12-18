package mongo

import (
	"bytes"
	"strconv"
	"strings"

	"dgopher/internal/mongosh"
	"dgopher/internal/redact"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"go.mongodb.org/mongo-driver/v2/bson"
)

// The document beside the rows, and the dialogs of the collection tab:
// a field's value, a new document, and the statements Save runs.

func (t *CollectionTab) detailState(place int) string {
	switch {
	case place < 0:
		return ""
	case place >= len(t.read):
		return "new"
	case t.edits.deleted[place]:
		return "deleted"
	case t.edits.changed[place] != nil:
		return "edited"
	}
	return ""
}

// detailView shows the chosen document as a tree, with what its edited
// fields were, or as text to edit.
func (t *CollectionTab) detailView() {
	state := func() string {
		t.ver.Get()
		return t.detailState(t.detail.Get())
	}
	why := func() string {
		t.ver.Get()
		if ro := t.readOnly(); ro != "" {
			return ro
		}
		if t.detailState(t.detail.Get()) == "deleted" {
			return "The document is marked for deletion"
		}
		return ""
	}

	type syncKey struct {
		place int
		json  bool
		ver   uint64
	}
	ui.Watch(func() syncKey {
		return syncKey{t.detail.Get(), t.detailJSON.Get(), t.ver.Get()}
	}, func(k, _ syncKey) {
		shown := t.shownDocs()
		if !k.json || k.place < 0 || k.place >= len(shown) {
			return
		}
		want := [2]int{t.readVer, t.edits.gen}
		if t.detailOf == want {
			return
		}
		// Keep unkept JSON edits intact when an unrelated edit (Insert, field
		// edit, or delete of another row) bumped edits.gen without changing
		// the open document.
		if t.detailDoc != nil && bytes.Equal(t.detailDoc, shown[k.place]) {
			t.detailOf = want
			return
		}
		t.detailOf = want
		t.detailDoc = shown[k.place]
		t.detailText.Set(mongosh.FormatDocument(shown[k.place]))
		t.detailErr.Set("")
	})
	ui.Watch(why, func(w, _ string) {
		ro := w != ""
		if t.detailArea.ReadOnly != ro {
			t.detailArea.ReadOnly = ro
			t.detailArea.Refresh()
		}
	})

	ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 0, 1)).Children(func() {
		widgets.Bar("Document", func() {
			widgets.BarTitle(func() {
				ui.Text(func() string {
					return "Document " + strconv.Itoa(t.detail.Get()+1)
				}).Style(style.FontWeight(600), style.SingleLine(true))
				ui.Show(func() bool { return state() != "" }, func() {
					ui.Text(func() string { return "· " + state() }).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true))
				})
			})
			ui.Spacer()
			ui.Row().Key("detail-mode").Style(style.Gap(widgets.Space(widgets.SpaceXXS)), style.Padding(widgets.Pad(widgets.SpaceXXS)), style.Radius(widgets.RadiusMedium), style.Background(style.Palette.Surface)).Label("Show the document as").Children(func() {
				widgets.ToggleIconButtonTip(widgets.IconSchema, "Tree", "Tree: its fields, and what edited ones were", func() bool {
					return !t.detailJSON.Get()
				}).OnClick(func() {
					if !t.detailJSON.Peek() {
						return
					}
					t.confirmDiscardDetail(func() {
						t.resetDetailSync()
						t.detailJSON.Set(false)
					})
				})
				widgets.ToggleIconButtonTip(widgets.IconCode, "JSON", "JSON: the document as text, to edit", t.detailJSON).OnClick(func() {
					if t.detailJSON.Peek() {
						return
					}
					t.resetDetailSync()
					t.detailJSON.Set(true)
				})
			})
			widgets.IconButton(widgets.IconX, "Close").Tooltip("Close the document").OnClick(func() {
				t.confirmDiscardDetail(func() {
					t.resetDetailSync()
					t.detail.Set(-1)
				})
			})
		})
		ui.Show(func() bool { return !t.detailJSON.Get() }, func() {
			ui.ScrollView().Style(style.Grow(1), style.Width(style.Fill), style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD))).Children(func() {
				ui.Dynamic(func() {
					t.ver.Get()
					place := t.detail.Get()
					shown := t.shownDocs()
					if place < 0 || place >= len(shown) {
						return
					}
					root := treeRoot{doc: shown[place]}
					if t.detailState(place) == "edited" {
						root.was = t.read[place]
					}
					t.view.tree.view([]treeRoot{root}, treeLines)
				})
			})
		}, func() {
			ui.Column().Style(style.Grow(1), style.Width(style.Fill), style.Padding(widgets.Pad(widgets.SpaceSM))).Children(func() {
				t.detailArea.View(t.detailText).Style(style.Grow(1), style.Width(style.Fill))
			})
			ui.DynamicOn(t.detailErr.Get, func(msg string) {
				if msg != "" {
					widgets.FormError(msg).Style(style.Padding(widgets.Pad(0, widgets.SpaceMD))).Selectable()
				}
			})
			ui.Row().Style(style.Padding(widgets.PadStatusY, widgets.PadStatusX), style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center), style.NoShrink(true), style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0)).Children(func() {
				ui.Show(func() bool { return why() != "" }, func() {
					ui.Icon(widgets.IconLock).Style(style.TextColor(widgets.MutedColor()), style.FontSize(widgets.IconSmall))
					ui.Text(func() string { return widgets.FirstLine(why()) }).
						Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Shrink(1)).
						Tooltip(why)
				}, func() {
					ui.Spacer()
					ui.Show(func() bool { return state() == "edited" }, func() {
						widgets.StatusButton("Revert").Tooltip("Drop this document's changes").OnClick(func() {
							t.confirmDiscardDetail(func() {
								t.resetDetailSync()
								delete(t.edits.changed, t.detail.Peek())
								t.edits.gen++
								t.bump()
							})
						})
					})
					widgets.StatusPrimaryButton("Keep Changes").Tooltip("Keep the text as the document's pending change").OnClick(func() {
						t.keepDetail(t.detail.Peek())
					})
				})
			})
		})
	})
}

// detailDirty reports whether the document detail JSON editor holds edits
// not kept yet. Reads are reactive so CloseReason and Mark update as the text
// changes even when the detail watcher initializes detailOf after Mark runs.
func (t *CollectionTab) detailDirty() bool {
	t.ver.Get()
	if !t.detailJSON.Get() {
		return false
	}
	place := t.detail.Get()
	text := t.detailText.Get()
	if t.readOnly() != "" {
		return false
	}
	shown := t.shownDocs()
	if place < 0 || place >= len(shown) || t.detailState(place) == "deleted" {
		return false
	}
	if t.detailDoc == nil || !bytes.Equal(t.detailDoc, shown[place]) {
		return false
	}
	return text != mongosh.FormatDocument(shown[place])
}

// resetDetailSync forgets which document detailText was loaded from so the
// next watcher run reloads it cleanly.
func (t *CollectionTab) resetDetailSync() {
	t.detailOf = noDetailOf
	t.detailDoc = nil
}

// resetDetailText reverts detailText to the current stored document so
// subsequent actions in the same flow do not prompt a second time.
func (t *CollectionTab) resetDetailText() {
	t.resetDetailSync()
	if !t.detailJSON.Peek() {
		return
	}
	place := t.detail.Peek()
	shown := t.shownDocs()
	if place < 0 || place >= len(shown) {
		return
	}
	t.detailOf = [2]int{t.readVer, t.edits.gen}
	t.detailDoc = shown[place]
	t.detailText.Set(mongosh.FormatDocument(shown[place]))
	t.detailErr.Set("")
}

// confirmDiscardDetail runs then directly when the detail JSON editor has no
// unkept edits, or asks before discarding them.
func (t *CollectionTab) confirmDiscardDetail(then func()) {
	if !t.detailDirty() {
		then()
		return
	}
	t.a.AskDiscard("Discard JSON edits?", "What you edited in the document JSON is lost.", "Discard", then)
}

// keepDetail keeps the text edited as the document at place.
func (t *CollectionTab) keepDetail(place int) {
	d, err := parseDocument(t.detailText.Peek(), "The text")
	if err == nil && d == nil {
		d = bson.D{}
	}
	var raw bson.Raw
	if err == nil {
		raw, err = rawOf(d)
	}
	if err != nil {
		t.detailErr.Set(err.Error())
		return
	}
	t.detailErr.Set("")
	t.setShown(place, raw)
}

// setShown makes doc the document shown at place: a read one's pending
// change, or the new one's content.
func (t *CollectionTab) setShown(place int, doc bson.Raw) {
	if t.refused(t.readOnly()) {
		return
	}
	if place == t.detail.Peek() {
		t.resetDetailSync()
	}
	if place >= len(t.read) {
		t.edits.inserted[place-len(t.read)] = doc
		t.edits.gen++
		t.bump()
		return
	}
	t.edits.edit(t.read, place, doc)
	t.bump()
}

// fieldEdit edits one top-level field of a document.
type fieldEdit struct {
	open    *ui.Signal[bool]
	place   int
	key     string
	text    *ui.Signal[string]
	err     *ui.Signal[string]
	had     bool // the document has the field
	dismiss widgets.DismissGuard
}

func (t *CollectionTab) openFieldEdit(place int, key string) {
	open := func() {
		f := &fieldEdit{
			open:  ui.NewSignal(true),
			place: place,
			key:   key,
			text:  ui.NewSignal(""),
			err:   ui.NewSignal(""),
		}
		if v, err := t.shownDocs()[place].LookupErr(key); err == nil {
			f.text.Set(mongosh.FormatValue(v))
			f.had = true
		}
		t.field.Set(f)
	}
	if place == t.detail.Peek() {
		t.confirmDiscardDetail(func() {
			t.resetDetailText()
			open()
		})
		return
	}
	open()
}

// keepField sets or removes the field edited.
func (t *CollectionTab) keepField(remove bool) {
	f := t.field.Peek()
	if f == nil {
		return
	}
	if f.key == "_id" && f.place < len(t.read) {
		f.err.Set("A document's _id cannot change: duplicate it and delete this one instead.")
		return
	}
	var v any
	if !remove {
		text := f.text.Peek()
		var err error
		if v, err = parseValue(text); err != nil {
			f.err.Set(err.Error())
			return
		}
		if strings.TrimSpace(text) == "" {
			f.err.Set(`Type a value, as "paid", 12 or null, or remove the field.`)
			return
		}
	}
	var doc bson.D
	found := false
	for _, e := range elementsOf(t.shownDocs()[f.place]) {
		if e.Key == f.key {
			found = true
			if remove {
				continue
			}
			e.Value = v
		}
		doc = append(doc, e)
	}
	if !found && !remove {
		doc = append(doc, bson.E{Key: f.key, Value: v})
	}
	raw, err := rawOf(doc)
	if err != nil {
		f.err.Set(err.Error())
		return
	}
	t.setShown(f.place, raw)
	f.dismiss.AllowClose()
	f.open.Set(false)
	t.field.Set(nil)
}

// insertDialog writes a new document.
type insertDialog struct {
	open    *ui.Signal[bool]
	text    *ui.Signal[string]
	area    editor.CodeArea
	err     *ui.Signal[string]
	dismiss widgets.DismissGuard
}

// openInsert opens the dialog on doc, or an empty document for nil.
func (t *CollectionTab) openInsert(doc bson.D) {
	text := "{\n  \n}"
	if doc != nil {
		if raw, err := rawOf(doc); err == nil {
			text = mongosh.FormatDocument(raw)
		}
	}
	t.insert.Set(&insertDialog{
		open: ui.NewSignal(true),
		text: ui.NewSignal(text),
		area: editor.CodeArea{Label: "New document", Language: editor.LanguageJSON, AutoFocus: true},
		err:  ui.NewSignal(""),
	})
}

// keepInsert adds the document written as a new one, with an _id when it
// has none, as mongosh gives it.
func (t *CollectionTab) keepInsert() {
	if t.refused(t.readOnly()) {
		return
	}
	in := t.insert.Peek()
	if in == nil {
		return
	}
	d, err := parseDocument(in.text.Peek(), "The new document")
	if err != nil {
		in.err.Set(err.Error())
		return
	}
	if _, ok := fieldOf(d, "_id"); !ok {
		d = append(bson.D{{Key: "_id", Value: bson.NewObjectID()}}, d...)
	}
	raw, err := rawOf(d)
	if err != nil {
		in.err.Set(err.Error())
		return
	}
	t.edits.inserted = append(t.edits.inserted, raw)
	t.edits.gen++
	in.dismiss.AllowClose()
	in.open.Set(false)
	t.insert.Set(nil)
	t.bump()
	g := t.view.grid
	g.SetSelRow(&t.view.src, len(g.ViewOrder(&t.view.src))-1)
	g.ScrollToEnd()
}

// statementsDialog shows the statements Save runs.
type statementsDialog struct {
	open *ui.Signal[bool]
	text *ui.Signal[string]
	area editor.CodeArea
}

func (t *CollectionTab) openStatements() {
	text := ""
	plan, err := t.edits.plan(t.read, t.Collection)
	if err != nil {
		text = "// " + err.Error()
	} else {
		texts := make([]string, len(plan.ops))
		for i, op := range plan.ops {
			texts[i] = redact.Mongo(op.Text)
		}
		text = strings.Join(texts, "\n")
	}
	t.statements.Set(&statementsDialog{
		open: ui.NewSignal(true),
		text: ui.NewSignal(text),
		area: editor.CodeArea{Label: "Statements", Language: editor.LanguageJSON, ReadOnly: true, SoftWrap: true},
	})
}

// dialogs draws the dialogs open.
func (t *CollectionTab) dialogs() {
	ui.DynamicOn(t.field.Get, func(f *fieldEdit) {
		if f == nil {
			return
		}
		widgets.EnvModal(f.open, host.ConnConfig(t.a, t.conn), widgets.DialogSmall, func() {
			ui.DynamicOn(func() int {
				t.ver.Get()
				return f.place
			}, func(place int) {
				widgets.DialogTitle(f.key + " of document " + strconv.Itoa(place+1))
			})
			ui.Text(`As the console writes values: "paid", 259.0, NumberLong(7), ISODate("2026-01-31T12:00:00Z"), null.`).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
			confirm := func() {
				if t.field.Peek() == f {
					t.keepField(false)
				}
			}
			ui.TextInput(f.text).OnSubmit(confirm).Style(style.Font(widgets.MonoFont), style.Width(style.Fill)).AutoFocus().Label("Value")
			ui.DynamicOn(f.err.Get, func(msg string) {
				if msg != "" {
					widgets.FormError(msg).Selectable()
				}
			})
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
				if f.had {
					ui.Button("Remove Field").Tooltip("Remove " + f.key + " from the document").OnClick(func() {
						t.keepField(true)
					})
				}
				ui.Spacer()
				widgets.DialogFooter(f.open, "Keep", confirm)
			})
		})
		f.dismiss.Keep(f.open, func() any { return f.text.Peek() }, nil)
		ui.Watch(f.open.Get, func(open, _ bool) {
			if !open && !f.open.Peek() && t.field.Peek() == f {
				t.field.Set(nil)
			}
		})
	})
	ui.DynamicOn(t.insert.Get, func(in *insertDialog) {
		if in == nil {
			return
		}
		widgets.EnvModal(in.open, host.ConnConfig(t.a, t.conn), widgets.DialogMedium, func() {
			widgets.DialogTitle("Insert into " + t.Title())
			ui.Text("Written as the console writes documents. Without an _id, it gets a new ObjectId. Nothing is written until you save.").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
			in.area.View(in.text).Style(style.Height(260), style.Width(style.Fill))
			ui.DynamicOn(in.err.Get, func(msg string) {
				if msg != "" {
					widgets.FormError(msg).Selectable()
				}
			})
			widgets.DialogFooter(in.open, "Add", t.keepInsert)
		})
		in.dismiss.Keep(in.open, func() any { return in.text.Peek() }, nil)
		ui.Watch(in.open.Get, func(open, _ bool) {
			if !open && !in.open.Peek() && t.insert.Peek() == in {
				t.insert.Set(nil)
			}
		})
	})
	ui.DynamicOn(t.statements.Get, func(s *statementsDialog) {
		if s == nil {
			return
		}
		ui.Watch(s.open.Get, func(open, _ bool) {
			if !open && t.statements.Peek() == s {
				t.statements.Set(nil)
			}
		})
		widgets.EnvModal(s.open, host.ConnConfig(t.a, t.conn), widgets.DialogLarge, func() {
			widgets.DialogTitle("The statements Save runs")
			s.area.View(s.text).Style(style.Height(240), style.Width(style.Fill))
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Justify(style.End)).Children(func() {
				ui.Button("Copy").OnClick(func() {
					t.a.WriteClipboard(s.text.Peek())
				})
				ui.PrimaryButton("Close").OnClick(func() {
					s.open.Set(false)
				})
			})
		})
	})
}
