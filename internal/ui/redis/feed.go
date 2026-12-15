package redis

import (
	"sync"
	"time"

	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"
)

// feedFlush is how often a feed's items reach the view.
const feedFlush = 150 * time.Millisecond

// feed carries items that come faster than frames, as commands monitored
// or messages published, to the UI thread in batches, keeping the latest
// keep of them.
type feed[T any] struct {
	mu    sync.Mutex
	buf   []T
	head  int
	count int
	keep  int
}

func (f *feed[T]) add(x T) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.keep <= 0 {
		return
	}
	if len(f.buf) < f.keep {
		f.buf = append(f.buf, x)
		f.count = len(f.buf)
		return
	}
	if f.count < f.keep {
		f.buf[(f.head+f.count)%f.keep] = x
		f.count++
		return
	}
	f.buf[f.head] = x
	f.head = (f.head + 1) % f.keep
}

func (f *feed[T]) drain() []T {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.count == 0 {
		return nil
	}
	batch := make([]T, f.count)
	first := min(len(f.buf)-f.head, f.count)
	copy(batch, f.buf[f.head:f.head+first])
	clear(f.buf[f.head : f.head+first])
	if first < f.count {
		rest := f.count - first
		copy(batch[first:], f.buf[:rest])
		clear(f.buf[:rest])
	}
	if len(f.buf) < f.keep {
		f.buf = f.buf[:0]
	}
	f.head, f.count = 0, 0
	return batch
}

// run hands deliver what came, every feedFlush, until done closes; then
// what came last.
func (f *feed[T]) run(done <-chan struct{}, post func(func()), show func(widgets.ErrorReport), deliver func([]T)) {
	defer host.RecoverBackground(post, show, nil)
	flush := func() {
		if batch := f.drain(); len(batch) > 0 {
			deliver(batch)
		}
	}
	tick := time.NewTicker(feedFlush)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			flush()
		case <-done:
			flush()
			return
		}
	}
}

// keepLatest adds batch to items, keeping the latest keep, in a new array
// once some go: the view may still hold the old one.
func keepLatest[T any](items, batch []T, keep int) []T {
	items = append(items, batch...)
	if over := len(items) - keep; over > 0 {
		items = append(items[:0:0], items[over:]...)
	}
	return items
}
