// Package redis is the Redis tab: the keys as a tree, a key's value and
// its editing, and a console of commands, all through the safety policy.
package redis

import (
	"context"
	"fmt"
	"path/filepath"

	"dgopher/internal/connection"
	"dgopher/internal/ui/widgets"
	s "github.com/egoist/mygo/style"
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

	newKey *ui.Signal[*newKeyForm]
	bulk   *ui.Signal[*bulkDialog]
	closed bool

	split *ui.Signal[float32]
	// panelH is the height of the panel under the keys: the keys and the
	// value take the rest of a tall window.
	panelH *ui.Signal[float32]

	panel   *ui.Signal[int] // the panel below the keys: console, monitor, slow log or memory
	monitor monitorState
	slow    slowLogState
	memory  memoryState
	pubsub  pubSubState
	stream  streamState
	vector  vectorState
	series  seriesState
	search  searchState
}

// indexedRow pairs a slice element with its index for tables and lists whose
// selection is tracked by row index.
type indexedRow[T any] struct {
	index int
	item  T
}

func indexedRows[T any](items []T) []indexedRow[T] {
	out := make([]indexedRow[T], len(items))
	for i, it := range items {
		out[i] = indexedRow[T]{index: i, item: it}
	}
	return out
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
		a:      a,
		conn:   cn,
		split:  ui.NewSignal(l.RedisKeysWidth.Peek()),
		panelH: ui.NewSignal(l.RedisPanelHeight.Peek()),
	}
	r.initSignals()
	r.rescan()
	return r
}

// initSignals initializes the tab's reactive signals if not already set.
func (r *Tab) initSignals() {
	if r.newKey == nil {
		r.newKey = ui.NewSignal[*newKeyForm](nil)
	}
	if r.bulk == nil {
		r.bulk = ui.NewSignal[*bulkDialog](nil)
	}
	if r.split == nil {
		r.split = ui.NewSignal[float32](340)
	}
	if r.panelH == nil {
		r.panelH = ui.NewSignal[float32](200)
	}
	if r.panel == nil {
		r.panel = ui.NewSignal(panelConsole)
	}
	r.keyScanner.ensure()
	r.keyTree.ensure()
	r.keyDetail.ensure()
	r.redisConsole.ensure()
	r.monitor.ensure()
	r.slow.ensure()
	r.memory.ensure()
	r.pubsub.ensure()
	r.stream.ensure()
	r.vector.ensure()
	r.series.ensure()
	r.search.ensure()
}

func (r *Tab) isReadOnly() bool {
	if r.a != nil {
		r.a.TrackConn(r.conn)
	}
	return r.conn.Config.ReadOnly
}

func (r *Tab) Title() string {
	if r.a != nil {
		r.a.TrackConn(r.conn)
	}
	return r.conn.Config.Name + " · keys"
}

func (r *Tab) Connection() *connection.Conn { return r.conn }

func (r *Tab) Icon() *ui.SVG { return widgets.IconKey }

// CloseReason says what closing the tab stops or loses: a file of commands
// running, or unsaved edits to the selected key's value.
func (r *Tab) CloseReason() string {
	if r.file != nil {
		if f := r.file.Get(); f != nil {
			return fmt.Sprintf("%s is running, %d of its %d commands done: closing stops it.", filepath.Base(f.path), f.done.Get(), f.total)
		}
	}
	return r.Mark()
}

// Mark is unsaved edits to the selected key's value; a file of commands
// running is work passing, which the status bar shows.
func (r *Tab) Mark() string {
	if r.editDirty != nil && r.editDirty.Get() {
		key := ""
		if r.selected != nil {
			key = r.selected.Get()
		}
		if key != "" {
			return fmt.Sprintf("%s has unsaved edits: closing drops them.", key)
		}
		return "This key has unsaved edits: closing drops them."
	}
	return ""
}

// Busy reports a file of commands running, which runs on its own.
func (r *Tab) Busy() bool { return r.file != nil && r.file.Get() != nil }

func (r *Tab) Close() {
	r.closed = true
	r.cancelScan()
	if r.file != nil {
		if f := r.file.Peek(); f != nil {
			f.cancel()
		}
	}
	if r.bulk != nil {
		if b := r.bulk.Peek(); b != nil && b.cancel != nil {
			b.cancel()
		}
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

func (r *Tab) View() {
	r.initSignals()
	a := r.a
	ui.Column().Style(s.Grow(1)).Children(func() {
		// The panel keeps its height, as dragged, and the keys and the
		// value take the rest: a tall window shows more keys, not more of
		// an empty console.
		ui.SplitVertical(r.panelH, func() {
			ui.Split(r.split, func() { r.keysView(a) }, func() { r.keyView(a) }).
				Style(s.Width(s.Fill), s.Height(s.Fill)).
				OnChange(func() {
					a.Layout().RedisKeysWidth.Set(r.split.Peek())
				})
		}, func() {
			r.panelView()
		}).Second().Limits(ui.SplitLimits{FirstMin: minPanelHeight, SecondMin: minPanelHeight}).
			Style(s.Grow(1)).
			OnChange(func() {
				// Where the next browser's panel starts.
				a.Layout().RedisPanelHeight.Set(r.panelH.Peek())
			})
	})
}
