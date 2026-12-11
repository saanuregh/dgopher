// Package redis is the Redis tab: the keys as a tree, a key's value and
// its editing, and a console of commands, all through the safety policy.
package redis

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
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

	tree         ui.OutlineState[string]
	treeRow      int
	children     map[string][]string // prefix → its children, folders ending in the separator
	folderCounts map[string]int      // folder prefix → keys with that prefix
	treeKey      int                 // len(keys) the tree was built for
	treeSep      string              // the separator it was built with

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
