// Package redis is the Redis tab: the keys as a tree, a key's value and
// its editing, and a console of commands, all through the safety policy.
package redis

import (
	"context"
	"fmt"
	"path/filepath"

	"dgopher/internal/connection"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo/ui"
)

// Tab browses the keys of a Redis database, with a console below.
type Tab struct {
	a    Host
	conn *connection.Conn

	keyScanner
	keyTree
	keyDetail
	redisConsole

	newKey *newKeyForm
	bulk   *bulkDialog
	closed bool

	split float32
	// panelH is the height of the panel under the keys, and viewH that
	// of the whole browser as last drawn, which the keys take the rest
	// of.
	panelH, viewH float32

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
	r := &Tab{
		a:          a,
		conn:       cn,
		keyScanner: keyScanner{typeFilter: allTypes},
		keyTree:    keyTree{treeRow: -1},
		keyDetail:  keyDetail{fieldRow: -1},
		split:      l.RedisKeysWidth,
		panelH:     l.RedisPanelHeight,
	}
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
	r.closed = true
	r.cancelScan()
	if r.file != nil {
		r.file.cancel()
	}
	if r.bulk != nil && r.bulk.cancel != nil {
		r.bulk.cancel()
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
