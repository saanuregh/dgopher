package widgets

import (
	"encoding/json"

	"github.com/egoist/mygo/ui"
)

// LayoutData is the windows' layout as the user left it, the sizes dragged and
// the sidebar shown or not, which the app keeps in its UI state, each value
// under its JSON name. No value is left out when empty: the app reads back
// the names a layout has, and one left out was never read, nor written
// once set back to empty.
type LayoutData struct {
	SidebarWidth  float32 `json:"sidebarWidth"`
	SidebarHidden bool    `json:"sidebarHidden"`
	// EditorPercent is an editor's percentage of the height it shares with
	// its results, which a new editor takes.
	EditorPercent float32 `json:"editorPercent"`
	// Results is how the editors' results show, which every editor
	// shares, as VS Code's panel.
	Results ResultsState `json:"results"`
	// RedisKeysWidth and RedisPanelHeight are the width of the Redis
	// browser's keys and the height of the panel under them, as its
	// console: the keys and the value take the rest of a tall window.
	RedisKeysWidth   float32 `json:"redisKeysWidth"`
	RedisPanelHeight float32 `json:"redisPanelHeight"`
	// ChatWidth is the width of the editors' AI chat, 0 for its default.
	ChatWidth float32 `json:"chatWidth"`
	// GridPanelWidth is the width of the panel at a grid's right, as
	// dragged, 0 for its default.
	GridPanelWidth float32 `json:"gridPanelWidth"`
	// NavFilesHeight is the height of the navigator's pane of the
	// project's files, under the database tree, as dragged, 0 for its
	// default.
	NavFilesHeight float32 `json:"navFilesHeight"`
	// NavClosed are the navigator's headings left closed, as Connections
	// or Queries of a project, a line each: the others open as they first
	// show. Text, for the layout to compare as a value.
	NavClosed string `json:"navClosed"`
	// NavByModified are the sections of the projects' files sorted by
	// when each file last changed, as "queries", a line each: the others
	// are sorted by name.
	NavByModified string `json:"navByModified"`
	// Zoom is the windows' zoom, as a browser's of a page, 0 for none.
	Zoom float32 `json:"zoom"`
}

// Layout holds the reactive signals of a window's layout so splitters,
// sidebar visibility, results dock mode, and zoom drive views and watches
// without rebuilding.
type Layout struct {
	SidebarWidth     *ui.Signal[float32]
	SidebarHidden    *ui.Signal[bool]
	EditorPercent    *ui.Signal[float32]
	Results          *ui.Signal[ResultsState]
	RedisKeysWidth   *ui.Signal[float32]
	RedisPanelHeight *ui.Signal[float32]
	ChatWidth        *ui.Signal[float32]
	GridPanelWidth   *ui.Signal[float32]
	NavFilesHeight   *ui.Signal[float32]
	NavClosed        *ui.Signal[string]
	NavByModified    *ui.Signal[string]
	Zoom             *ui.Signal[float32]
}

// NewLayout returns a reactive Layout initialized from d.
func NewLayout(d LayoutData) *Layout {
	return &Layout{
		SidebarWidth:     ui.NewSignal(d.SidebarWidth),
		SidebarHidden:    ui.NewSignal(d.SidebarHidden),
		EditorPercent:    ui.NewSignal(d.EditorPercent),
		Results:          ui.NewSignal(d.Results),
		RedisKeysWidth:   ui.NewSignal(d.RedisKeysWidth),
		RedisPanelHeight: ui.NewSignal(d.RedisPanelHeight),
		ChatWidth:        ui.NewSignal(d.ChatWidth),
		GridPanelWidth:   ui.NewSignal(d.GridPanelWidth),
		NavFilesHeight:   ui.NewSignal(d.NavFilesHeight),
		NavClosed:        ui.NewSignal(d.NavClosed),
		NavByModified:    ui.NewSignal(d.NavByModified),
		Zoom:             ui.NewSignal(d.Zoom),
	}
}

// Snapshot reads every layout signal reactively and returns the combined
// value, for ui.Watch to track any layout change.
func (l *Layout) Snapshot() LayoutData {
	return LayoutData{
		SidebarWidth:     l.SidebarWidth.Get(),
		SidebarHidden:    l.SidebarHidden.Get(),
		EditorPercent:    l.EditorPercent.Get(),
		Results:          l.Results.Get(),
		RedisKeysWidth:   l.RedisKeysWidth.Get(),
		RedisPanelHeight: l.RedisPanelHeight.Get(),
		ChatWidth:        l.ChatWidth.Get(),
		GridPanelWidth:   l.GridPanelWidth.Get(),
		NavFilesHeight:   l.NavFilesHeight.Get(),
		NavClosed:        l.NavClosed.Get(),
		NavByModified:    l.NavByModified.Get(),
		Zoom:             l.Zoom.Get(),
	}
}

// Peek reads every layout signal without subscribing, for persistence and
// shutdown flushes.
func (l *Layout) Peek() LayoutData {
	return LayoutData{
		SidebarWidth:     l.SidebarWidth.Peek(),
		SidebarHidden:    l.SidebarHidden.Peek(),
		EditorPercent:    l.EditorPercent.Peek(),
		Results:          l.Results.Peek(),
		RedisKeysWidth:   l.RedisKeysWidth.Peek(),
		RedisPanelHeight: l.RedisPanelHeight.Peek(),
		ChatWidth:        l.ChatWidth.Peek(),
		GridPanelWidth:   l.GridPanelWidth.Peek(),
		NavFilesHeight:   l.NavFilesHeight.Peek(),
		NavClosed:        l.NavClosed.Peek(),
		NavByModified:    l.NavByModified.Peek(),
		Zoom:             l.Zoom.Peek(),
	}
}

// Load writes every field of d into l's signals.
func (l *Layout) Load(d LayoutData) {
	l.SidebarWidth.Set(d.SidebarWidth)
	l.SidebarHidden.Set(d.SidebarHidden)
	l.EditorPercent.Set(d.EditorPercent)
	l.Results.Set(d.Results)
	l.RedisKeysWidth.Set(d.RedisKeysWidth)
	l.RedisPanelHeight.Set(d.RedisPanelHeight)
	l.ChatWidth.Set(d.ChatWidth)
	l.GridPanelWidth.Set(d.GridPanelWidth)
	l.NavFilesHeight.Set(d.NavFilesHeight)
	l.NavClosed.Set(d.NavClosed)
	l.NavByModified.Set(d.NavByModified)
	l.Zoom.Set(d.Zoom)
}

func (l *Layout) MarshalJSON() ([]byte, error) { return json.Marshal(l.Peek()) }

func (l *Layout) UnmarshalJSON(data []byte) error {
	d := l.Peek()
	if err := json.Unmarshal(data, &d); err != nil {
		return err
	}
	l.Load(d)
	return nil
}

// ResultsState is how the editors' results show: under the editor,
// hidden down to their bar of results, or filling the tab instead of the
// editor.
type ResultsState string

const (
	ResultsShown     ResultsState = ""
	ResultsHidden    ResultsState = "hidden"
	ResultsMaximized ResultsState = "maximized"
)

// DefaultLayout is the layout of a first run.
func DefaultLayout() LayoutData {
	return LayoutData{SidebarWidth: 260, EditorPercent: 40, RedisKeysWidth: 340, RedisPanelHeight: 200}
}
