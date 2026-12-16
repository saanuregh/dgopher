package query

import (
	"strings"
	"time"

	"dgopher/internal/cloudstorage"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	code "github.com/egoist/mygo/ui/editor"
)

// BucketPath is a folder or a file directly in a cloud folder: its name
// there, a folder's ending in "/", and its size, -1 when not known.
type BucketPath struct {
	Name string
	Size int64
}

// ListingState is how far the host's listing of a cloud folder is.
type ListingState int

const (
	// ListingNone: nothing lists the folder for the connection, as none
	// of its project's credentials signs it, it reads no cloud files, or
	// its listing failed.
	ListingNone ListingState = iota
	// ListingNotStarted: the folder may be listed, and is not.
	ListingNotStarted
	// ListingRunning: its listing runs.
	ListingRunning
	// ListingDone: the paths are the folder's.
	ListingDone
)

// pathListDelay is how long typing pauses in a cloud folder not listed
// yet before it is listed, so no listing goes out at each key.
const pathListDelay = 300 * time.Millisecond

// pathCompletion is the cloud folder whose listing a tab's completion
// waits for: due once typing pauses, then running.
type pathCompletion struct {
	// folder is the folder waited for, "" for none.
	folder string
	// armedAt is when the pause wait began on the frame clock; zero when
	// no pause is being waited for.
	armedAt time.Time
	// due is set once typing paused: the folder is to be listed.
	due bool
	// started is set once the tab's request started the folder's listing,
	// which it stops if the caret leaves before it ends.
	started bool
	// buffer and version are the editor's text as last looked at for a
	// "/" typed: a notebook's cells each have their own.
	buffer  *code.Buffer
	version uint64

	tick        *ui.Signal[uint64]
	cancelTimer func()
}

func (ac *completion) pathTickSig() *ui.Signal[uint64] {
	if ac.path.tick == nil {
		ac.path.tick = ui.NewSignal[uint64](0)
	}
	return ac.path.tick
}

func (ac *completion) stopPathTimer() {
	if ac.path.cancelTimer != nil {
		ac.path.cancelTimer()
		ac.path.cancelTimer = nil
	}
}

func (ac *completion) schedulePathTick(c *ui.Context, wait time.Duration) {
	ac.stopPathTimer()
	ac.path.cancelTimer = c.After(wait, func() {
		ac.path.cancelTimer = nil
		sig := ac.pathTickSig()
		sig.Set(sig.Peek() + 1)
	})
}

// bucketPathAt finds, for a caret inside a string literal whose text
// before it is a URL of a scheme a storage credential signs (not HTTP),
// the folder of the path typed, up to its last "/", and where the
// segment after it starts.
func bucketPathAt(text string, caret int, d sqltext.Dialect) (folder string, at int, ok bool) {
	if caret <= 0 || caret > len(text) {
		return "", 0, false
	}
	// Cheap first: a URL's "://" on the caret's line.
	line := text[strings.LastIndexByte(text[:caret], '\n')+1 : caret]
	if !strings.Contains(line, "://") {
		return "", 0, false
	}
	toks := sqltext.Tokenize(text[:caret], d)
	if len(toks) == 0 {
		return "", 0, false
	}
	// Cut at the caret, a literal it is inside is not closed.
	t := toks[len(toks)-1]
	if t.Kind != sqltext.String || t.End != caret || !strings.HasPrefix(t.Text, "'") {
		return "", 0, false
	}
	typed := t.Text[1:]
	if strings.ContainsAny(typed, "'\\\n") {
		return "", 0, false
	}
	switch cloudstorage.Scheme(typed) {
	case "", "http", "https":
		return "", 0, false
	}
	slash := strings.LastIndexByte(typed, '/')
	if slash <= strings.Index(typed, "://")+2 {
		return "", 0, false // no bucket yet
	}
	return typed[:slash+1], t.Start + 1 + slash + 1, true
}

// suggestPath gives the editor the paths that complete the one typed in
// a cloud URL's literal at the caret, from the folder's listing; one not
// listed yet is listed once typing pauses. It reports false, doing
// nothing, when the caret is not in such a literal.
func (ac *completion) suggestPath(text string, caret int) bool {
	q := ac.q
	folder, at, ok := bucketPathAt(text, caret, q.Editor.Dialect)
	if !ok {
		ac.stopPathListing()
		return false
	}
	paths, state := q.a.BucketPaths(q.Conn, folder, false)
	switch state {
	case ListingDone:
		ac.stopPathListing()
		ac.showPaths(at, folder, paths)
	case ListingNotStarted, ListingRunning:
		ac.show(-1, nil)
		ac.listAfterPause(folder, state == ListingRunning)
	default:
		ac.stopPathListing()
		ac.show(-1, nil)
	}
	return true
}

// showPaths shows a folder's paths, folders first, as completions of the
// segment typed from at.
func (ac *completion) showPaths(at int, folder string, paths []BucketPath) {
	items := make([]suggestion, len(paths))
	for i, p := range paths {
		it := suggestion{text: p.Name, label: p.Name, kind: "file"}
		if strings.HasSuffix(p.Name, "/") {
			it.kind = "folder"
		} else if p.Size >= 0 {
			it.detail = widgets.HumanBytes(p.Size)
		}
		items[i] = it
	}
	ac.pathsOf = folder
	ac.show(at, items)
}

// listAfterPause waits for typing in folder to pause, then has it
// listed. Typing again in the same folder restarts the wait; a listing
// already running is waited for.
func (ac *completion) listAfterPause(folder string, running bool) {
	p := &ac.path
	if p.folder != folder {
		ac.stopPathListing()
		p.folder = folder
	}
	if running || p.due {
		return
	}
	p.armedAt = ac.q.a.Now()
}

// stopPathListing ends the wait for a folder's listing: its pause, and
// its listing when the tab started it and it runs.
func (ac *completion) stopPathListing() {
	p := &ac.path
	ac.stopPathTimer()
	if p.started {
		ac.q.a.StopBucketListing(ac.q.Conn, p.folder)
	}
	p.folder, p.armedAt, p.due, p.started = "", time.Time{}, false, false
}

// pathSync follows the folder a completion waits for: listed once typing
// paused, and shown once listed, while the caret stays in it; else waited
// for no more. After a "/" typed in a cloud URL's literal, which the editor
// does not complete after, it completes the folder the "/" ends.
func (ac *completion) pathSync(c *ui.Context, e *editor.Editor, focused bool) {
	q := ac.q
	p := &ac.path
	if p.folder != "" {
		folder, at, ok := bucketPathAt(e.Text(), e.Caret(), e.Dialect)
		switch {
		case !ok || folder != p.folder || !focused:
			ac.stopPathListing()
		default:
			if !p.armedAt.IsZero() {
				if wait := pathListDelay - q.a.Now().Sub(p.armedAt); wait > 0 {
					ac.schedulePathTick(c, wait)
					break
				}
				p.armedAt, p.due = time.Time{}, true
			}
			ask := p.due && !p.started
			switch paths, state := q.a.BucketPaths(q.Conn, folder, ask); state {
			case ListingDone:
				p.started = false
				ac.stopPathListing()
				ac.retry = false
				ac.showPaths(at, folder, paths)
			case ListingRunning:
				p.started = p.started || ask
				ac.schedulePathTick(c, 50*time.Millisecond)
			case ListingNotStarted:
				switch {
				case p.started:
					// Stopped by the user, or failed: listed again only
					// after more typing.
					ac.stopPathListing()
				case !p.due:
					// The listing waited for, another's, stopped.
					ac.listAfterPause(folder, false)
				}
			case ListingNone:
				ac.stopPathListing()
			}
		}
	}
	if b, v := e.State.Buffer, e.State.Buffer.Version(); b != p.buffer || v != p.version {
		edited := b == p.buffer
		p.buffer, p.version = b, v
		caret := e.Caret()
		if edited && focused && caret > 0 && e.State.Buffer.Slice(caret-1, caret) == "/" && !e.State.CompletionsOpen() {
			if _, _, ok := bucketPathAt(e.Text(), caret, e.Dialect); ok {
				ac.suggest(caret, true)
			}
		}
	}
	if !p.armedAt.IsZero() {
		if wait := pathListDelay - q.a.Now().Sub(p.armedAt); wait > 0 {
			ac.schedulePathTick(c, wait)
		}
	}
}

// acceptPath inserts a path accepted: a folder completes inside it at
// once, as path completion does.
func (ac *completion) acceptPath(it code.Completion, start, end int) bool {
	if !strings.HasSuffix(it.Label, "/") {
		return false
	}
	typeAtCarets(ac.q.Editor, start, end, func(int) (string, int, int) { return it.Label, len(it.Label), len(it.Label) })
	ac.suggest(ac.q.Editor.Caret(), true)
	return true
}

// render builds the editor's completions as it would, but for a cloud
// folder's paths, which show a folder's or a file's icon.
func (ac *completion) render(panel ui.Element, m *code.CompletionMenu) {
	if ac.pathsOf == "" {
		code.DefaultCompletions(panel, m)
		return
	}
	c := ui.Current()
	t := c.Theme()
	font := m.Font()
	lh := m.LineHeight()
	panel.Style(
		s.Padding(t.Space(1)),
		s.MaxHeight(lh*9+t.Space(2)),
		s.MinWidth(t.Space(60)),
		s.MaxWidth(t.Space(150)),
	)
	items := m.Items()
	rowStyle := s.Of(
		s.Direction(s.Horizontal),
		s.Justify(s.Start),
		s.Gap(t.Space(2)),
		s.Align(s.Center),
		s.Padding(t.Space(0.5), t.Space(1.5)),
		s.Radius(t.Radius-2),
		s.Height(lh+2),
		s.Checked(s.Background(widgets.TintStrong(s.Palette.Accent))),
	)
	ui.ScrollView().Key("rows").Style(s.MaxHeight(lh * 9)).Children(func() {
		for i, it := range items {
			if i >= maxPathRows {
				break
			}
			m.Item(i).Style(rowStyle).Children(func() {
				icon := widgets.IconFile
				if strings.HasSuffix(it.Label, "/") {
					icon = widgets.IconFolder
				}
				ui.Box().Style(s.Width(t.Space(3))).Children(func() {
					ui.Icon(icon).Style(s.TextColor(s.Palette.TextMuted), s.FontSize(font.Size-1))
				})
				ui.Text(it.Label).Style(s.Font(font.Family), s.FontSize(font.Size), s.TextColor(m.Theme().Text), s.SingleLine(true), s.Shrink(1))
				if it.Detail != "" {
					ui.Text(it.Detail).Style(s.FontSize(font.Size-1), s.FontFeatures("tnum"), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Shrink(1), s.Grow(1), s.TextAlign(s.End))
				}
			})
		}
	})
}

// maxPathRows is how many paths the list shows, as the editor's own.
const maxPathRows = 200
