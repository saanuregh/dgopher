package app

import (
	"cmp"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/state"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The tabs of the history dialog.
const (
	historyQueries = iota // what was typed and ran, to run again
	historyAudit          // the audit log, every action
)

// historyState is the dialog of a project's past queries and audit log.
type historyState struct {
	open             *ui.Signal[bool]
	project          *project.Project
	tab              *ui.Signal[int]
	entries          []state.HistoryEntry
	entriesVer       *ui.Signal[uint64]
	filter           *ui.Signal[string]
	row              *ui.Signal[int]
	err              *ui.Signal[string]
	queriesRequested bool
	// audit is the audit log's tab, read when it first shows.
	audit *auditState
}

type historyRow struct {
	idx   int
	entry state.HistoryEntry
}

// openHistory opens the query history of the current project.
func (a *App) openHistory() {
	p := a.currentProject()
	if p == nil || p.Err != "" {
		a.ShowError("Which project?", "Every project keeps its own query history: choose one in the sidebar first.")
		return
	}
	a.openHistoryOf(p)
}

// openAudit opens the audit log of the current project.
func (a *App) openAudit() {
	p := a.currentProject()
	if p == nil {
		a.ShowError("Which project?", "Every project keeps its own audit log: choose one in the sidebar first.")
		return
	}
	a.openAuditOf(p)
}

func (a *App) openHistoryOf(p *project.Project) { a.openHistoryTab(p, historyQueries) }

func (a *App) openAuditOf(p *project.Project) { a.openHistoryTab(p, historyAudit) }

func (a *App) openHistoryTab(p *project.Project, tab int) {
	h := &historyState{
		open:       ui.NewSignal(true),
		project:    p,
		tab:        ui.NewSignal(tab),
		entriesVer: ui.NewSignal[uint64](0),
		filter:     ui.NewSignal(""),
		row:        ui.NewSignal(-1),
		err:        ui.NewSignal(""),
	}
	if tab == historyAudit {
		h.showAudit(a)
	} else {
		h.showQueries(a)
	}
	a.dialogSlots.history.Set(h)
}

// showQueries turns to the queries' tab, reading them the first time.
func (h *historyState) showQueries(a *App) {
	h.tab.Set(historyQueries)
	if h.queriesRequested {
		return
	}
	h.queriesRequested = true
	if h.project.Err != "" {
		h.err.Set("The project could not be read: " + h.project.Err)
		return
	}
	st := h.project.Local
	a.Background(func() func() {
		entries, err := st.History(2000)
		return func() {
			h.entries = entries
			h.entriesVer.Set(h.entriesVer.Peek() + 1)
			if err != nil {
				h.err.Set(err.Error())
			}
		}
	})
}

// showAudit turns to the audit log's tab, reading the log the first time.
func (h *historyState) showAudit(a *App) {
	h.tab.Set(historyAudit)
	if h.audit == nil {
		h.audit = a.readAudit(h.project)
	}
}

func (h *historyState) view(a *App) *ui.Signal[bool] {
	c := ui.Current()
	size := c.Size()
	widgets.Dialog(h.open, widgets.DialogWide, func(panel ui.Element) {
		panel.Style(s.Height(func() float32 { return min(760, size.Get().Height-50) })).Label("History")
		widgets.DialogHeader(func() {
			ui.Icon(widgets.IconHistory).Style(s.FontSize(widgets.IconLarge), s.TextColor(s.Palette.Accent))
			widgets.DialogTitle("History · "+h.project.Name).Style(s.SingleLine(true), s.Shrink(1))
			ui.Spacer()
			ui.Segmented(h.tab, "Queries", "Audit Log").Label("Show").OnChange(func() {
				if h.tab.Peek() == historyAudit {
					h.showAudit(a)
				} else {
					h.showQueries(a)
				}
			})
		})
		ui.DynamicOn(h.tab.Get, func(tab int) {
			if tab == historyAudit {
				a.auditTab(h)
			} else {
				a.queriesTab(h)
			}
		})
	})
	return h.open
}

func (*historyState) onClose(*App) {}

func (h *historyState) shown() []state.HistoryEntry {
	h.entriesVer.Get()
	f := strings.ToLower(h.filter.Get())
	if f == "" {
		return h.entries
	}
	var out []state.HistoryEntry
	for _, e := range h.entries {
		if strings.Contains(strings.ToLower(e.SQL), f) || strings.Contains(strings.ToLower(e.Connection), f) {
			out = append(out, e)
		}
	}
	return out
}

func (a *App) queriesTab(h *historyState) {
	rows := func() []historyRow {
		list := h.shown()
		out := make([]historyRow, len(list))
		for i, e := range list {
			out[i] = historyRow{idx: i, entry: e}
		}
		return out
	}
	ui.Row().Style(s.Padding(widgets.PadBarY, widgets.DialogPad), s.Gap(widgets.Space(widgets.SpaceMD)), s.NoShrink(true), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		widgets.SearchBox(h.filter, "Filter by SQL or connection", 0).AutoFocus()
	})
	ui.DynamicOn(h.err.Get, func(msg string) {
		if msg != "" {
			ui.Text(msg).Style(s.TextColor(s.Palette.Danger), s.Padding(widgets.Pad(widgets.SpaceMD)))
		}
	})
	widgets.ChosenRows(func() {
		ui.List(rows, func(r historyRow) int { return r.idx }, func(r historyRow, _ ui.ListRow) {
			e := r.entry
			ui.Column().Style(s.Padding(widgets.Space(widgets.SpaceSM), widgets.DialogPad), s.Gap(widgets.Space(widgets.SpaceXS))).Children(func() {
				ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
					ui.Text(e.Time.Local().Format("Jan 2 15:04:05")).Style(widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()))
					ui.Text(e.Connection).Style(widgets.FontSize(widgets.TextMeta), s.FontWeight(s.Bold))
					ui.Text(widgets.FormatDuration(e.Duration)).Style(widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()))
					if e.Error != "" {
						ui.Text("failed").Style(widgets.FontSize(widgets.TextMeta), s.TextColor(s.Palette.Danger)).Tooltip(e.Error)
					}
				})
				if cn := a.connByID(e.ConnectionID); cn != nil && cn.Config.Engine.IsSQL() {
					widgets.SQLLine(e.SQL, db.LexDialect(cn.Config.Engine), 220).Style(widgets.FontSize(widgets.TextSmall), s.SingleLine(true))
				} else {
					// Redis and MongoDB commands, and those of a connection since removed.
					ui.Text(widgets.OneLine(e.SQL, 220)).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), s.SingleLine(true))
				}
			})
		}).Select(h.row).OnActivate(func(r historyRow) {
			a.openStatement(h, r.entry.ConnectionID, r.entry.Database, r.entry.SQL)
		}).Style(s.Grow(1), s.Padding(widgets.Pad(0, widgets.SpaceXS))).Label("History").Dividers(s.Rule{Width: 1, Color: s.Palette.Border})
	})
	widgets.DialogActions(func() {
		ui.Text("Enter opens the query in a new editor of its connection. Clearing the history leaves the audit log as it is.").Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.Grow(1), s.Shrink(1))
		selectedSeq := func() int64 {
			shown := h.shown()
			row := h.row.Get()
			if row >= 0 && row < len(shown) {
				return shown[row].AuditSeq
			}
			return 0
		}
		show := ui.Button("Show in Audit Log")
		widgets.OnClickTip(show, "The audit log's entry of this run: who ran it, where, and what was sent", func() string {
			return cmp.Or(
				widgets.When(h.project.Audit == nil, "The project keeps no audit log"),
				widgets.When(selectedSeq() == 0, "The audit log has no entry of this run"),
			)
		}, func() {
			seq := ui.Untrack(selectedSeq)
			h.showAudit(a)
			h.audit.choose(seq)
		})
		widgets.OnClick(ui.Button("Clear History…"), widgets.When(h.project.Local == nil, "The project keeps no history"), func() {
			a.closing.Set(&closeRequest{open: ui.NewSignal(true), title: "Clear the query history?", reason: "Every saved query is forgotten. The audit log keeps them.", action: "Clear", onClose: func() {
				h.project.Local.ClearHistory()
				h.entries = nil
				h.entriesVer.Set(h.entriesVer.Peek() + 1)
			}})
		})
		ui.Button("Close").OnClick(func() {
			h.open.Set(false)
		})
	})
}

// openStatement opens a statement in a new editor of its connection, or
// copies it when the connection is gone or runs no SQL.
func (a *App) openStatement(h *historyState, connectionID, database, text string) {
	cn := a.connByID(connectionID)
	if cn == nil || !cn.Config.Engine.IsSQL() {
		a.WriteClipboard(text)
		a.Toast("Copied the statement", "", nil)
		return
	}
	h.open.Set(false)
	a.NewQueryTab(cn, database, text+";\n")
}
