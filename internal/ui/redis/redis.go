// Package redis is the Redis tab: the keys as a tree, a key's value and
// its editing, and a console of commands, all through the safety policy.
package redis

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/decode"
	"dgopher/internal/keymap"
	"dgopher/internal/lists"
	"dgopher/internal/redact"
	"dgopher/internal/safety"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// Tab browses the keys of a Redis database, with a console below.
type Tab struct {
	a    Host
	conn *connection.Conn

	pattern    string // applied
	patternIn  string
	typeFilter string
	keys       []string
	keySet     map[string]bool
	cursor     db.ScanPos
	scanning   bool
	scanDone   bool
	scanErr    string
	dbsize     int64
	dbsizeErr  string // why dbsize is unknown

	tree     ui.OutlineState[string]
	treeRow  int
	children map[string][]string // prefix → its children, folders ending in the separator
	treeKey  int                 // len(keys) the tree was built for
	treeSep  string              // the separator it was built with

	selected  string
	info      db.KeyInfo
	value     string
	whole     bool // value is the whole string, not its start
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
	newKey    *newKeyForm
	bulk      *bulkDialog

	split float32
	// panelH is the height of the panel under the keys, and viewH that
	// of the whole browser as last drawn, which the keys take the rest
	// of.
	panelH, viewH float32
	consoleIn     string
	consoleLog    []consoleLine
	history       []string
	histIdx       int
	consoleList   ui.ListState
	docs          map[string]db.CommandDoc // the commands' help; nil before it is read, or without it
	docsAsked     time.Time                // when the help was asked for; zero before, and after it failed a while
	caretToEnd    bool                     // the console's caret goes to the end of its line next frame
	file          *fileRun

	panel   int // the panel below the keys: console, monitor, slow log or memory
	monitor monitorState
	slow    slowLogState
	memory  memoryState
	pubsub  pubSubState
	stream  streamState
	vector  vectorState
	series  seriesState
	search  searchState
}

type newKeyForm struct {
	open    bool
	typ     string
	key     string
	field   string
	value   string
	dismiss widgets.DismissGuard
}

// newKeyTypes are the types of the keys the new key form makes.
var newKeyTypes = []string{"string", "hash", "list", "set", "zset"}

const (
	// itemsPage is how many items of a key are read at a time.
	itemsPage = 500
	// stringStart is how much of a string is read and shown before it is
	// asked for whole: the editor lays a larger text out slowly.
	stringStart = 64 << 10
)

func New(a Host, cn *connection.Conn) *Tab {
	l := a.Layout()
	r := &Tab{a: a, conn: cn, typeFilter: allTypes, split: l.RedisKeysWidth, panelH: l.RedisPanelHeight, treeRow: -1, fieldRow: -1}
	r.tree.List.Selected = &r.treeRow
	r.consoleList.FollowEnd = true
	r.rescan()
	return r
}

func (r *Tab) Title() string { return r.conn.Config.Name + " · keys" }

func (r *Tab) Connection() *connection.Conn { return r.conn }

func (r *Tab) Icon() *ui.SVG { return widgets.IconKey }

// CloseReason says what closing the tab stops: a file of commands running.
func (r *Tab) CloseReason() string {
	if r.file != nil {
		return fmt.Sprintf("%s is running, %d of its %d commands done: closing stops it.", filepath.Base(r.file.path), r.file.done, r.file.total)
	}
	return ""
}

// Mark is empty: a file of commands running is work passing, which the
// status bar shows.
func (r *Tab) Mark() string { return "" }

// Busy reports a file of commands running, which runs on its own.
func (r *Tab) Busy() bool { return r.file != nil }

func (r *Tab) Close() {
	if r.file != nil {
		r.file.cancel()
	}
	for _, cancel := range []context.CancelFunc{r.monitor.cancel, r.memory.cancel, r.pubsub.cancel} {
		if cancel != nil {
			cancel()
		}
	}
}

func (r *Tab) rescan() {
	r.keys, r.keySet, r.cursor, r.scanDone, r.scanErr = nil, map[string]bool{}, db.ScanPos{}, false, ""
	r.children, r.treeKey = nil, -1
	r.scan()
}

// scanTimeout bounds a scan's batch of keys.
var scanTimeout = 30 * time.Second

// scan reads the next keys, a thousand at a time, without blocking the
// server as KEYS would.
func (r *Tab) scan() {
	if r.scanning || r.scanDone {
		return
	}
	r.scanning = true
	kv := r.conn.KV()
	cursor, pattern := r.cursor, r.pattern
	typ := typeOf(r.typeFilter, r.conn.Config.Engine)
	dataview.BackgroundResetOnPanic(r.a, func() { r.scanning = false }, func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), scanTimeout)
		defer cancel()
		var found []string
		var done bool
		var err error
		for {
			var batch []string
			batch, cursor, done, err = kv.Scan(ctx, cursor, pattern, typ, 500)
			found = append(found, batch...)
			if err != nil || done || len(found) >= 1000 {
				break
			}
		}
		// Counted apart: the scan may have used up its time.
		sizeCtx, cancelSize := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelSize()
		size, sizeErr := kv.DBSize(sizeCtx)
		return func() {
			r.scanning = false
			r.dbsize, r.dbsizeErr = size, ""
			if sizeErr != nil {
				r.dbsizeErr = sizeErr.Error()
			}
			r.scanErr = ""
			if err != nil {
				r.scanErr = err.Error()
			}
			// The keys found before an error are kept, and Scan More goes
			// on from the last batch read.
			for _, k := range found {
				if !r.keySet[k] {
					r.keySet[k] = true
					r.keys = append(r.keys, k)
				}
			}
			r.cursor = cursor
			r.scanDone = done && err == nil
		}
	})
}

// buildTree groups the keys by their separator.
func (r *Tab) buildTree() {
	sep := r.conn.Config.Separator()
	if r.treeKey == len(r.keys) && r.treeSep == sep && r.children != nil {
		return
	}
	r.treeKey, r.treeSep = len(r.keys), sep
	r.children = map[string][]string{}
	seen := map[string]bool{}
	for _, k := range slices.Sorted(slices.Values(r.keys)) {
		parent := ""
		rest := k
		for {
			i := strings.Index(rest, sep)
			if i < 0 || i == len(rest)-len(sep) {
				break
			}
			folder := parent + rest[:i+len(sep)]
			if !seen[folder] {
				seen[folder] = true
				r.children[parent] = append(r.children[parent], folder)
			}
			parent, rest = folder, rest[i+len(sep):]
		}
		r.children[parent] = append(r.children[parent], k)
	}
}

func isFolder(node string, r *Tab) bool {
	return strings.HasSuffix(node, r.treeSep) && !r.keySet[node]
}

func (r *Tab) countUnder(prefix string) int {
	n := 0
	for _, k := range r.keys {
		if strings.HasPrefix(k, prefix) {
			n++
		}
	}
	return n
}

// open shows a key.
func (r *Tab) open(key string) {
	r.selected = key
	r.stream, r.vector, r.series = streamState{}, vectorState{}, seriesState{}
	r.loadKey()
}

func (r *Tab) loadKey() {
	key := r.selected
	if key == "" {
		return
	}
	r.loadingKey, r.keyErr = true, ""
	r.valueGen++
	gen := r.valueGen
	kv, cfg := r.conn.KV(), r.conn.Config
	r.loadLatest(func() bool { return gen == r.valueGen }, &r.loadingKey, &r.keyErr, 30*time.Second, func(ctx context.Context) (func(), error) {
		start := time.Now()
		info, err := kv.Info(ctx, key)
		var value string
		var fields []db.Field
		var pos db.ItemsPos
		done := true
		switch {
		case err != nil || info.Type == "none":
		case info.Type == "string":
			value, err = kv.ReadString(ctx, key, stringStart)
		case info.Type == "ReJSON-RL":
			value, err = readJSON(ctx, kv, key)
		case slices.Contains(itemTypes, info.Type):
			fields, pos, done, err = readPage(ctx, kv, key, info.Type, db.ItemsPos{})
		}
		rows := int64(-1)
		if slices.Contains(itemTypes, info.Type) {
			rows = int64(len(fields))
		}
		// Several commands read a value, as its type asks: the entry
		// says what was read rather than one of them.
		r.a.Record(&cfg, audit.Event{Kind: audit.KindCommand, Database: cfg.Database, Detail: "read the value of " + cmp.Or(info.Type, "the") + " key " + key,
			Rows: rows, DurationMS: time.Since(start).Milliseconds(), Err: err})
		return func() {
			// Whole when shorter than asked: the length read before may
			// be of another moment.
			r.info = info
			r.setStringValue(value, len(value) < stringStart)
			r.strView = newDecodeView(value)
			// An element's vector and attributes, and a series' samples,
			// are read again too.
			r.vector, r.series.readFor = vectorState{}, ""
			r.fields, r.itemsPos, r.itemsDone = nil, pos, done
			r.addItems(fields)
			r.ttlIn, r.ttlErr = "", ""
			if info.TTL > 0 {
				r.ttlIn = strconv.Itoa(int((info.TTL + time.Second - 1) / time.Second))
			}
		}, err
	})
}

// readPage reads a page of a key's items, a hash's fields with their
// times to live where the server keeps them.
func readPage(ctx context.Context, kv *db.KV, key, typ string, pos db.ItemsPos) ([]db.Field, db.ItemsPos, bool, error) {
	fields, next, done, err := kv.ReadItems(ctx, key, typ, pos, itemsPage)
	if err != nil || typ != "hash" || !kv.FieldExpiry() {
		return fields, next, done, err
	}
	names := lists.Map(fields, func(f db.Field) string { return f.Name })
	// Without the times to live, as a user denied HPTTL reads it, the
	// fields still show.
	ttls, _ := kv.FieldTTLs(ctx, key, names)
	for i := range ttls {
		fields[i].TTL = ttls[i]
	}
	return fields, next, done, nil
}

// addItems adds read items to those shown, but for those a scan gave
// again; a hash's in the order of their names, a set's of their values.
func (r *Tab) addItems(fields []db.Field) {
	seen := make(map[string]bool, len(r.fields))
	for _, f := range r.fields {
		seen[f.Name+"\x00"+f.Value] = true
	}
	for _, f := range fields {
		if id := f.Name + "\x00" + f.Value; !seen[id] {
			seen[id] = true
			r.fields = append(r.fields, f)
		}
	}
	// The chosen item stays chosen where the sort moves it: actions on
	// it go by its row.
	var chosen *db.Field
	if r.fieldRow >= 0 && r.fieldRow < len(r.fields) {
		f := r.fields[r.fieldRow]
		chosen = &f
	}
	switch r.info.Type {
	case "hash":
		sort.SliceStable(r.fields, func(i, j int) bool { return r.fields[i].Name < r.fields[j].Name })
	case "set":
		sort.SliceStable(r.fields, func(i, j int) bool { return r.fields[i].Value < r.fields[j].Value })
	}
	if chosen != nil {
		r.fieldRow = slices.IndexFunc(r.fields, func(f db.Field) bool { return f.Name == chosen.Name && f.Value == chosen.Value })
	}
}

// loadMore reads the next page of the key's items.
func (r *Tab) loadMore() {
	if r.loadingKey || r.itemsDone {
		return
	}
	r.loadingKey = true
	gen := r.valueGen
	kv, key, typ, pos := r.conn.KV(), r.selected, r.info.Type, r.itemsPos
	r.loadLatest(func() bool { return gen == r.valueGen }, &r.loadingKey, &r.keyErr, 30*time.Second, func(ctx context.Context) (func(), error) {
		fields, next, done, err := readPage(ctx, kv, key, typ, pos)
		return func() {
			r.itemsPos, r.itemsDone = next, done
			r.addItems(fields)
		}, err
	})
}

// loadWhole reads all of a string shown in part.
func (r *Tab) loadWhole() {
	r.loadingKey = true
	gen := r.valueGen
	kv, key := r.conn.KV(), r.selected
	r.loadLatest(func() bool { return gen == r.valueGen }, &r.loadingKey, &r.keyErr, 60*time.Second, func(ctx context.Context) (func(), error) {
		value, err := kv.ReadString(ctx, key, 0)
		return func() { r.setStringValue(value, true) }, err
	})
}

// loadLatest runs read in the background within timeout; while current, its
// result clears loading, then sets errText or applies.
func (r *Tab) loadLatest(current func() bool, loading *bool, errText *string, timeout time.Duration, read func(context.Context) (apply func(), err error)) {
	dataview.BackgroundResetOnPanic(r.a, func() {
		if current() {
			*loading = false
		}
	}, func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		apply, err := read(ctx)
		return func() {
			if !current() {
				return
			}
			*loading = false
			if err != nil {
				*errText = err.Error()
				return
			}
			apply()
		}
	})
}

// write runs a command through the safety policy, then reloads the key.
func (r *Tab) write(args []string, then func()) { r.review(args, nil, "", then) }

// writeAsking is write, asking first on every environment, for reason.
func (r *Tab) writeAsking(args []string, reason string, then func()) {
	r.review(args, nil, reason, then)
}

// review runs a command through the safety policy, asking first for ask
// when it is set, then reloads the key; fallback runs instead when the
// server does not know the command.
func (r *Tab) review(args, fallback []string, ask string, then func()) {
	v := safety.ReviewRedis(&r.conn.Config, r.conn.KV(), args)
	// The fallback is reviewed too: it runs under the same answer.
	if fallback != nil {
		switch fv := safety.ReviewRedis(&r.conn.Config, r.conn.KV(), fallback); {
		case fv.Blocked != "":
			fallback = nil
		case fv.Confirm:
			v.Confirm = true
			for _, reason := range fv.Reasons {
				if !slices.Contains(v.Reasons, reason) {
					v.Reasons = append(v.Reasons, reason)
				}
			}
		}
	}
	if ask != "" && v.Blocked == "" {
		v.Confirm = true
		v.Reasons = append([]string{ask}, v.Reasons...)
	}
	if v.Blocked != "" {
		r.a.RecordBlocked(r.conn, v.Blocked, redact.Redis(args))
		r.a.ShowError("Not allowed", v.Blocked)
		return
	}
	run := func() {
		kv, cfg := r.conn.KV(), r.conn.Config
		r.a.Background(func() func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			start := time.Now()
			out, err := kv.Do(ctx, args)
			r.a.RecordRun(cfg, audit.KindCommand, cfg.Database, redact.Redis(args), -1, time.Since(start), err)
			if err != nil && fallback != nil && strings.Contains(strings.ToLower(err.Error()), "unknown command") {
				args = fallback
				start = time.Now()
				out, err = kv.Do(ctx, args)
				r.a.RecordRun(cfg, audit.KindCommand, cfg.Database, redact.Redis(args), -1, time.Since(start), err)
			}
			if err == nil && strings.EqualFold(args[0], "RENAMENX") && out == int64(0) {
				err = fmt.Errorf("a key named %s already exists: nothing was renamed", args[2])
			}
			return func() {
				if err != nil {
					r.a.ShowReport(widgets.ErrorReportOf(strings.ToUpper(args[0])+" failed", err))
					return
				}
				if then != nil {
					then()
				}
			}
		})
	}
	if v.Confirm {
		r.a.AskConfirm(r.conn, v, "Run "+strings.ToUpper(args[0])+" on "+r.conn.Config.Name+"?", "Run", redact.Redis(args), run)
		return
	}
	run()
}

// minPanelHeight is the least the panel under the keys takes: its bar and
// a line of the console.
const minPanelHeight = 80

func (r *Tab) View(c *ui.Context) {
	a := r.a
	ui.Column(c).Grow(1).Draw(func(_ *ui.Painter, rect ui.Rect) { r.viewH = rect.H }).Children(func() {
		// The panel keeps its height, as dragged, and the keys and the
		// value take the rest: a tall window shows more keys, not more of
		// an empty console.
		above := float32(400) // before the first frame says how tall the browser is
		if r.viewH > 0 {
			above = max(minPanelHeight, r.viewH-r.panelH)
		}
		if ui.SplitVertical(c, &above, func() {
			if ui.Split(c, &r.split, func() { r.keysView(c, a) }, func() { r.keyView(c, a) }).Fill().Changed() {
				a.Layout().RedisKeysWidth = r.split
			}
		}, func() {
			r.panelView(c)
		}).Grow(1).Changed() && r.viewH > 0 {
			// Where the next browser's panel starts.
			r.panelH = max(minPanelHeight, r.viewH-above)
			a.Layout().RedisPanelHeight = r.panelH
		}
	})
}

func (r *Tab) keysView(c *ui.Context, a Host) {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	ui.Column(c).Fill().Children(func() {
		ui.Column(c).Padding(widgets.PadBarY, widgets.PadBarX).Gap(6).BorderWidth(0, 0, 1, 0).BorderColor(th.Border).Children(func() {
			ui.Row(c).Gap(6).Children(func() {
				search := widgets.SearchBox(c, &r.patternIn, "Pattern, e.g. user:*", 0)
				if search.Submitted() {
					r.pattern = r.patternIn
					r.rescan()
				}
				if want := a.FocusWant(); *want == "filter" && a.KeysTo(r) && search.Focus().Focused() {
					*want = ""
				}
				r.typeButton(c)
				if widgets.IconButton(c, widgets.IconRefresh, keymap.Hint("Refresh the keys", keymap.Refresh)).Clicked() || keymap.ListPressed(c, &r.tree.List, keymap.Refresh) {
					r.pattern = r.patternIn
					r.rescan()
				}
				if widgets.IconButton(c, widgets.IconPlus, "New key").Clicked() {
					r.newKey = &newKeyForm{open: true, typ: "string"}
				}
				widgets.IconButton(c, widgets.IconMore, "More").Menu(func(m *ui.Menu) {
					ro := r.conn.Config.ReadOnly
					if m.Item("Delete Keys Matching…").Disabled(ro).Chosen() {
						r.openBulk(bulkDelete)
					}
					m.Separator()
					if m.Item("Export Keys…").Chosen() {
						r.openBulk(bulkExport)
					}
					if m.Item("Import Keys…").Disabled(ro).Chosen() {
						r.openBulk(bulkImport)
					}
					m.Separator()
					if m.Item("Run Commands File…").Disabled(r.file != nil).Chosen() {
						r.chooseCommandFile()
					}
				})
			})
		})
		if r.scanErr != "" {
			ui.Text(c, r.scanErr).TextColor(th.Danger).Padding(8)
		}
		r.buildTree()
		var tree ui.Element
		widgets.ChosenRows(c, func() {
			tree = ui.Outline(c, &r.tree, r.children[""], func(n string) []string {
				if isFolder(n, r) {
					return r.children[n]
				}
				return nil
			}, func(n string) {
				ui.Row(c).Gap(6).Grow(1).Children(func() {
					sep := r.treeSep
					if isFolder(n, r) {
						parent := strings.TrimSuffix(n, sep)
						if i := strings.LastIndex(parent, sep); i >= 0 {
							parent = parent[i+len(sep):]
						}
						ui.Icon(c, widgets.IconSchema).TextColor(pal.Muted).FontSize(widgets.IconSmall)
						ui.Text(c, parent).SingleLine().Grow(1).Shrink(1)
						ui.Text(c, strconv.Itoa(r.countUnder(n))).FontSize(widgets.TextMeta).TextColor(pal.Muted)
						return
					}
					name := n
					if i := strings.LastIndex(strings.TrimSuffix(n, sep), sep); i >= 0 {
						name = n[i+len(sep):]
					}
					ui.Icon(c, widgets.IconKey).TextColor(pal.Muted).FontSize(widgets.IconSmall)
					ui.Text(c, name).SingleLine().Grow(1).Shrink(1).Tooltip(n)
				})
			}).Grow(1).Label("Keys")
		})
		if want := a.FocusWant(); *want == "editor" && a.KeysTo(r) && r.tree.List.Focus(c) {
			*want = "" // the tab chosen by its key takes the keys
		}
		if keymap.ListPressed(c, &r.tree.List, keymap.DeleteRows) && !r.conn.Config.ReadOnly && r.selected != "" && r.treeRow >= 0 && r.treeRow < r.tree.Rows() && r.tree.Item(r.treeRow) == r.selected {
			r.askDelete(r.selected)
		}
		if tree.Changed() && r.treeRow >= 0 && r.treeRow < r.tree.Rows() {
			if n := r.tree.Item(r.treeRow); !isFolder(n, r) {
				r.open(n)
			}
		}
		// How many keys show, of how many, with the way to read more.
		ui.Row(c).Padding(widgets.PadBarY, widgets.PadBarX).Gap(6).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(th.Border).Children(func() {
			count := func() {
				ui.Spacer(c)
				text := fmt.Sprintf("%d of %d keys", len(r.keys), r.dbsize)
				if r.dbsizeErr != "" {
					text = fmt.Sprintf("%d keys; total unknown: %s", len(r.keys), widgets.OneLine(r.dbsizeErr, 80))
				}
				ui.Text(c, text).FontSize(widgets.TextSmall).TextColor(pal.Muted)
			}
			if r.scanDone && !r.scanning {
				widgets.Appear(ui.Text(c.Key("scan-complete"), "Scan complete").FontSize(widgets.TextSmall).TextColor(pal.Muted))
				count()
				return
			}
			// One button, so its label eases from Scan More to Scanning….
			label := "Scan More"
			if r.scanning {
				label = "Scanning…"
			}
			if widgets.Clicked(widgets.MorphButton(c.Key("scan-more"), label), widgets.When(r.scanning, "The scan is running")) {
				r.scan()
			}
			count()
		})
	})
	r.newKeyView(c)
	r.bulkView(c)
}

// typeButton lists the keys of one type: beside the pattern, as both say
// which keys to list. It is an icon while every type shows, and names
// the type once one is chosen, so that the pattern keeps its room.
func (r *Tab) typeButton(c *ui.Context) {
	var b ui.Element
	if r.typeFilter == allTypes {
		b = widgets.IconButton(c.Key("type"), widgets.IconListFilter, "Type").Tooltip("List the keys of one type")
	} else {
		b = widgets.IconPill(c.Key("type"), widgets.IconDropdown, r.typeFilter, true).Label("Type").Tooltip("Only " + r.typeFilter + " keys are listed")
	}
	b.Menu(func(m *ui.Menu) {
		for _, t := range typeChoices(r.conn.KV().HasCommand) {
			if m.Item(t).Radio(t == r.typeFilter).Chosen() {
				r.typeFilter = t
				r.rescan()
			}
		}
	})
}

// askDelete deletes a key once the user agrees.
func (r *Tab) askDelete(key string) {
	r.a.AskDiscard("Delete "+key+"?", "The key and its value are removed from "+r.conn.Config.Name+".", "Delete", func() {
		// UNLINK frees the value's memory aside; servers before 4 lack it.
		// A server before Redis 4 knows DEL alone.
		r.review([]string{"UNLINK", key}, []string{"DEL", key}, "", func() {
			delete(r.keySet, key)
			if i := slices.Index(r.keys, key); i >= 0 {
				r.keys = slices.Delete(r.keys, i, i+1)
			}
			r.treeKey = -1
			r.selected = ""
		})
	})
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
		ui.Column(c).Grow(1).Padding(10, 14).Gap(8).Children(func() {
			// Decoded, a value is read only; shown in part, it is not
			// decoded, as its start alone does not decode.
			if r.whole && r.strView.view(c, r.value, "Value", r.a.Background) {
				return
			}
			loadAll := func(c *ui.Context) {
				if !r.whole && widgets.Clicked(ui.Button(c, "Load All"), widgets.When(r.loadingKey, "The key is being read")) {
					r.askLoadWhole()
				}
			}
			if r.binaryHex != "" {
				r.binaryView(c, loadAll)
				return
			}
			// A string shown in part is not saved: its rest would go.
			area := &r.valueArea
			area.Label, area.Language, area.ReadOnly = "Value", editor.LanguageDetected, ro || !r.whole
			el, changed := area.View(c, &r.editValue)
			el.Grow(1)
			if changed {
				r.editDirty = r.editValue != r.value
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if !r.whole {
					note := fmt.Sprintf("Showing the first %s of %s.", widgets.HumanBytes(int64(len(r.value))), widgets.HumanBytes(r.info.Length))
					if f := decode.Detect([]byte(r.value)); f != "" {
						note += " It looks like " + string(f) + ": loaded whole, it shows decoded."
					}
					ui.Text(c, note).FontSize(widgets.TextSmall).TextColor(pal.Muted).Shrink(1)
				}
				loadAll(c)
				if pretty := dataview.PrettyValue(r.editValue); pretty != r.editValue && ui.Button(c, "Format JSON").Clicked() {
					r.editValue = pretty
					r.editDirty = r.editValue != r.value
				}
				ui.Spacer(c)
				if r.editDirty && !ro && r.whole {
					if widgets.Appear(ui.Button(c.Key("value-revert"), "Revert")).Clicked() {
						r.editValue, r.editDirty = r.value, false
					}
					if widgets.Appear(ui.PrimaryButton(c.Key("value-save"), "Save")).Clicked() || a.KeysTo(r) && keymap.Pressed(c, keymap.Save) {
						r.saveString(key, r.editValue)
					}
				}
			})
		})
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
	var cols []ui.TableColumn
	switch r.info.Type {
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
	r.itemDetail(c)
	if ro {
		return
	}
	// Add, change and remove items.
	ui.Row(c).Padding(widgets.PadSectionY, widgets.PadSectionX).Gap(6).BorderWidth(1, 0, 0, 0).BorderColor(th.Border).Children(func() {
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
		if r.fieldRow >= 0 && r.fieldRow < len(r.fields) && ui.Button(c, "Remove Chosen").Clicked() {
			f := r.fields[r.fieldRow]
			var args []string
			switch r.info.Type {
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
			r.writeAsking(args, "The chosen item is removed from "+key+".", r.loadKey)
		}
	})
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

func (r *Tab) newKeyView(c *ui.Context) {
	f := r.newKey
	if f == nil {
		return
	}
	dlg := widgets.Modal(c, &f.open, widgets.DialogSmall, func() {
		ui.Column(c).Gap(10).Children(func() {
			widgets.DialogTitle(c, "New Key")
			ui.Select(c, &f.typ, newKeyTypes).Label("Type")
			ui.TextInput(c, &f.key).Placeholder("Key name, e.g. user:42").AutoFocus().Label("Key")
			if f.typ == "hash" {
				ui.TextInput(c, &f.field).Placeholder("Field").Label("Field")
			}
			if f.typ == "zset" {
				ui.TextInput(c, &f.field).Placeholder("Score").Label("Score")
			}
			ui.TextArea(c, &f.value).Placeholder("Value").Lines(2, 8).Label("Value")
			if widgets.DialogFooter(c, &f.open, "Create", false) && f.key != "" {
				var args []string
				switch f.typ {
				case "string":
					args = []string{"SET", f.key, f.value, "NX"}
				case "hash":
					args = []string{"HSET", f.key, f.field, f.value}
				case "list":
					args = []string{"RPUSH", f.key, f.value}
				case "set":
					args = []string{"SADD", f.key, f.value}
				case "zset":
					args = []string{"ZADD", f.key, f.field, f.value}
				}
				key := f.key
				f.open = false
				r.write(args, func() {
					if !r.keySet[key] {
						r.keySet[key] = true
						r.keys = append(r.keys, key)
						r.treeKey = -1
					}
					r.open(key)
				})
			}
		})
	})
	f.dismiss.Keep(c, dlg, &f.open, [4]string{f.typ, f.key, f.field, f.value}, false)
	if !f.open {
		r.newKey = nil
	}
}
