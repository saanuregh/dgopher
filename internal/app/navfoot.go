package app

import (
	"cmp"
	"fmt"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/procmem"
	"dgopher/internal/settings"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// memoryEvery is how often the memory used is read again: often enough to
// follow a large result coming in, seldom enough to cost nothing.
const memoryEvery = 5 * time.Second

// memoryUse is the memory the app uses, as last read.
type memoryUse struct {
	// used is what the system counts for the process, and most the most
	// it has: the system's own figure where it keeps one, else the most
	// read here. inGo is what Go holds of it, its heap with the rest.
	used, most, inGo uint64
	ok               bool
	at               time.Time
	// shown is whether the details show, under the figure clicked.
	shown *ui.Signal[bool]
	// ver increments whenever read refreshes the memory figures.
	ver *ui.Signal[uint64]
}

func (m *memoryUse) init() {
	m.shown = ui.NewSignal(false)
	m.ver = ui.NewSignal[uint64](0)
}

// readData reads the memory without bumping signals, for initial mount.
func (m *memoryUse) readData(now time.Time) {
	m.at = now
	m.used, m.ok = procmem.Used()
	most, _ := procmem.Peak()
	m.most = max(m.most, m.used, most)
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	// What Go has of the system and has not given back.
	m.inGo = stats.Sys - stats.HeapReleased
}

// read reads the memory again and notifies reactive readers.
func (m *memoryUse) read(now time.Time) {
	m.readData(now)
	if m.ver != nil {
		m.ver.Set(m.ver.Peek() + 1)
	}
}

// sidebarFoot is the sidebar's foot: the memory the app uses, as the
// system counts it, with Go's part of it on hover and the rest of what is
// known a click away. It is the app's, as the sidebar is; the status bar
// under the work is the tab's in front. Nothing shows on a system that
// cannot be asked.
func (a *App) sidebarFoot() {
	c := ui.Current()
	m := &a.nav.memory
	if m.shown == nil {
		m.init()
	}
	if m.at.IsZero() {
		m.readData(c.Now())
	}
	if !m.ok {
		return
	}
	var cancel func()
	var tick func()
	tick = func() {
		m.read(c.Now())
		cancel = c.After(memoryEvery, tick)
	}
	cancel = c.After(memoryEvery, tick)
	ui.OnCleanup(func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	})

	// Shared status bar style so the hairline aligns with the workspace status bar.
	ui.Row().Key("nav-foot").Label("Sidebar footer").Style(widgets.StatusBarStyle).Children(func() {
		// Its figure is a button of its own: a status line's chip without
		// a border, an icon before its text, which no shared one is.
		figure := ui.ButtonBase().Key("memory").Style(
			s.Padding(widgets.Pad(widgets.SpaceXXS, widgets.SpaceXS)),
			s.Radius(widgets.RadiusSmall),
			s.Dynamic(func() s.Attr {
				if m.shown.Get() {
					return s.Background(widgets.PaletteFor(c).Hover)
				}
				return s.Hover(s.Background(widgets.PaletteFor(c).Hover))
			}),
		).Label("Memory used").Tooltip(func() string {
			m.ver.Get()
			return "Memory DGopher uses: " + memoryText(m.used) + "\nOf that, Go's: " + memoryText(m.inGo) + "\nClick for more"
		})
		figure.Children(func() {
			ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Center)).Children(func() {
				ui.Icon(widgets.IconChip).Style(s.FontSize(widgets.IconSmall), s.TextColor(widgets.MutedColor()))
				ui.Text(func() string {
					m.ver.Get()
					return memoryText(m.used)
				}).Style(widgets.FontSize(widgets.TextSmall), s.FontFeatures("tnum"), s.TextColor(widgets.MutedColor()), s.SingleLine(true))
			})
		})
		figure.OnClick(func() {
			m.shown.Set(!m.shown.Peek())
			m.read(c.Now()) // as it is now, not five seconds ago
		})
		ui.Popover(figure, m.shown, func(ui.Element) { a.memoryDetails() })
	})
}

// memoryDetails is what is known of the memory used: the most it has
// been, Go's part and the rest, the rows the tabs hold, which closing a
// tab lets go, and the connections open.
func (a *App) memoryDetails() {
	c := ui.Current()
	m := &a.nav.memory
	line := func(label, value string, indent float32) {
		ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceMD)), s.Padding(0, 0, 0, indent)).Children(func() {
			ui.Text(label).Style(s.TextColor(widgets.MutedColor()), s.SingleLine(true), s.Grow(1), s.Shrink(1))
			ui.Text(value).Style(s.FontFeatures("tnum"), s.SingleLine(true))
		})
	}
	ui.Column().Style(s.Width(290), s.Padding(widgets.Pad(widgets.SpaceMD, widgets.SpaceLG)), s.Gap(widgets.Space(widgets.SpaceXS)), widgets.FontSize(widgets.TextSmall)).Label("Memory").Children(func() {
		ui.Dynamic(func() {
			m.ver.Get()
			a.connsVer.Get()
			for _, cn := range a.conns {
				a.TrackConn(cn)
			}
			ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
				ui.Text("Memory").Style(s.FontWeight(s.Bold), s.Grow(1))
				ui.Text(memoryText(m.used)).Style(s.FontWeight(s.Bold), s.FontFeatures("tnum"))
			})
			line("Highest this run", memoryText(m.most), 0)
			ui.Divider().Style(s.Margin(3, 0))
			line("Go's", memoryText(m.inGo), 0)
			// The system's count is of what is in memory, and Go's of what it
			// was given: the rest is never less than nothing.
			line("Outside Go: databases, drawing", memoryText(m.used-min(m.used, m.inGo)), 0)
			ui.Divider().Style(s.Margin(3, 0))
			held := a.rowsHeld()
			total := 0
			for _, h := range held {
				total += h.rows
			}
			line("Rows held in results", fmt.Sprintf("%s in %s", groupedInt(total), widgets.Count(len(held), "tab")), 0)
			for _, h := range held[:min(len(held), memoryTabsShown)] {
				line(h.title, groupedInt(h.rows), 12)
			}
			open := 0
			for _, cn := range a.conns {
				if cn.Status == connection.StatusConnected {
					open++
				}
			}
			line("Open connections", strconv.Itoa(open), 0)
		})
		ui.Button("Free Memory").Style(s.AlignSelf(s.Start), s.Margin(5, 0, 0, 0)).
			Tooltip("Drop what Go no longer needs and hand it back to the system. Rows a tab still shows stay.").OnClick(func() {
			debug.FreeOSMemory()
			m.read(c.Now())
		})
	})
}

// memoryTabsShown is how many tabs the details name, those holding the
// most rows.
const memoryTabsShown = 5

// tabRows is a tab and the rows it holds.
type tabRows struct {
	title string
	rows  int
}

// rowsHeld are the tabs that hold rows, of every window, the one holding
// the most first.
func (a *App) rowsHeld() []tabRows {
	var held []tabRows
	for _, t := range a.everyTab() {
		if h, ok := t.(widgets.RowHolder); ok {
			if rows := h.RowsHeld(); rows > 0 {
				held = append(held, tabRows{t.Title(), rows})
			}
		}
	}
	slices.SortStableFunc(held, func(x, y tabRows) int { return cmp.Compare(y.rows, x.rows) })
	return held
}

// groupedInt is a count with its thousands apart.
func groupedInt(n int) string { return settings.GroupDigits(strconv.Itoa(n)) }

// memoryText is an amount of memory as the foot shows it: whole megabytes,
// which do not flicker as the amount moves, and a gigabyte's tenths.
func memoryText(bytes uint64) string {
	if bytes >= 1<<30 {
		return fmt.Sprintf("%.1f GB", float64(bytes)/(1<<30))
	}
	return fmt.Sprintf("%d MB", (bytes+1<<19)>>20)
}
