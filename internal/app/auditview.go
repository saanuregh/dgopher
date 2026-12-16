package app

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// auditState is the audit log's tab of the history dialog.
type auditState struct {
	log         *audit.Log
	file        string // the state file the log is in
	events      []audit.Event
	eventsVer   *ui.Signal[uint64]
	read        bool
	err         *ui.Signal[string]
	filter      *ui.Signal[string]
	kind        *ui.Signal[string]
	origin      *ui.Signal[int] // one of auditOrigins
	row         *ui.Signal[int]
	scrollRow   *ui.Signal[int]
	scrollSeq   *ui.Signal[uint64]
	verified    *audit.Verification
	verifiedVer *ui.Signal[uint64]
	checking    *ui.Signal[bool]
	// want is the entry to choose once the log is read; 0 for none.
	want int64
	// missing says the entry asked for is not among those read.
	missing *ui.Signal[string]
	// traffic shows every statement and command as sent, read with them.
	traffic *ui.Signal[bool]
}

type auditRow struct {
	idx   int
	event audit.Event
}

var auditKinds = []string{"All kinds", audit.KindStatement, audit.KindEdit, audit.KindCommand, audit.KindMongo, audit.KindScript, audit.KindImport, audit.KindExport,
	audit.KindBackup, audit.KindRestore,
	audit.KindKill, audit.KindConfirm, audit.KindBlocked, audit.KindConnect, audit.KindDisconnect, audit.KindShell, audit.KindTrust, audit.KindConfig,
	audit.KindRotated, audit.KindPruned}

// auditOrigins are the choices of who wrote a statement, and
// auditOriginValues the Origin each stands for.
var (
	auditOrigins      = []string{"Anyone", "Typed", "App"}
	auditOriginValues = []string{"", audit.OriginTyped, audit.OriginApp}
)

const auditShown = 5000

// readAudit reads the newest entries of a project's audit log.
func (a *App) readAudit(p *project.Project) *auditState {
	v := &auditState{
		log:         p.Audit,
		eventsVer:   ui.NewSignal[uint64](0),
		err:         ui.NewSignal(""),
		filter:      ui.NewSignal(""),
		kind:        ui.NewSignal(auditKinds[0]),
		origin:      ui.NewSignal(0),
		row:         ui.NewSignal(-1),
		scrollRow:   ui.NewSignal(-1),
		scrollSeq:   ui.NewSignal[uint64](0),
		verifiedVer: ui.NewSignal[uint64](0),
		checking:    ui.NewSignal(false),
		missing:     ui.NewSignal(""),
		traffic:     ui.NewSignal(false),
	}
	if p.Audit == nil {
		msg := "The audit log could not be opened: " + p.AuditErr
		if p.Err != "" {
			msg = "The project could not be read: " + p.Err
		}
		v.err.Set(msg)
		return v
	}
	v.file = p.Local.Path()
	v.reload(a)
	return v
}

// reload reads the newest entries again, with the traffic or without.
func (v *auditState) reload(a *App) {
	l, traffic := v.log, v.traffic.Peek()
	a.Background(func() func() {
		events, err := l.Read(auditShown, traffic)
		return func() {
			if traffic != v.traffic.Peek() {
				return // asked again since
			}
			v.events, v.read = events, true
			if err != nil {
				v.err.Set(err.Error())
			} else {
				v.err.Set("")
			}
			v.eventsVer.Set(v.eventsVer.Peek() + 1)
			if v.want != 0 {
				v.choose(v.want)
				v.want = 0
			}
		}
	})
}

// choose shows every entry and chooses the one numbered seq, once read.
func (v *auditState) choose(seq int64) {
	v.filter.Set("")
	v.kind.Set(auditKinds[0])
	v.origin.Set(0)
	v.missing.Set("")
	if !v.read {
		v.want = seq
		return
	}
	for i, e := range v.events {
		if e.Seq == seq {
			v.row.Set(i)
			v.scrollRow.Set(i)
			v.scrollSeq.Set(v.scrollSeq.Peek() + 1)
			return
		}
	}
	if len(v.events) > 0 && seq < v.events[len(v.events)-1].Seq {
		v.missing.Set(fmt.Sprintf("Entry %d is older than the newest %d shown (it may be archived in .dgopher/audit/ or pruned by retention).", seq, len(v.events)))
		return
	}
	v.missing.Set(fmt.Sprintf("Entry %d is not among the newest %d.", seq, len(v.events)))
}

func (v *auditState) shown() []audit.Event {
	v.eventsVer.Get()
	f := strings.ToLower(strings.TrimSpace(v.filter.Get()))
	kind := v.kind.Get()
	origin := auditOriginValues[v.origin.Get()]
	var out []audit.Event
	for _, e := range v.events {
		if kind != auditKinds[0] && e.Kind != kind {
			continue
		}
		if origin != "" && e.Origin != origin {
			continue
		}
		if f != "" && !strings.Contains(strings.ToLower(e.Connection+" "+e.Statement+" "+e.Typed+" "+e.Purpose+" "+e.Detail+" "+e.Error+" "+e.User), f) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// auditCount says how many of the entries read show: the newest
// auditShown are read, of what may be more.
func auditCount(shown, read int) string {
	switch {
	case shown < read:
		return fmt.Sprintf("%d of the newest %d entries", shown, read)
	case read == auditShown:
		return fmt.Sprintf("The newest %d entries", read)
	case read == 1:
		return "1 entry"
	}
	return fmt.Sprintf("%d entries", read)
}

// kindColor is the color an entry's kind stands out in, of th, the
// window's theme; none for the kinds that make most of the log.
func kindColor(th *ui.Theme, kind string) (style.Color, bool) {
	switch kind {
	case audit.KindBlocked:
		return th.Danger, true
	case audit.KindConfirm, audit.KindKill, audit.KindTrust, audit.KindPruned:
		return th.Warning, true
	case audit.KindEdit, audit.KindImport:
		return th.Accent, true
	}
	var none style.Color
	return none, false
}

// auditTime is when an entry was written, as the log shows it: always
// with its date, which a screenshot or a long session needs, and its year
// when it is not now's.
func auditTime(at, now time.Time) string {
	if at.Year() != now.Year() {
		return at.Format("Jan 02 2006 15:04:05")
	}
	return at.Format("Jan 02 15:04:05")
}

// auditAbout is how the log keeps its entries from changing unseen.
const auditAbout = "Each entry carries the hash of the one before it: an entry changed, removed or inserted breaks the chain. Older entries rotate to compressed archives in .dgopher/audit/ and verify with the live log. To catch a cut-off end or a rewrite, keep a copy of the head elsewhere (More › Copy Head)."

func (a *App) auditTab(h *historyState) {
	if h.audit == nil {
		h.audit = a.readAudit(h.project)
	}
	v := h.audit
	shown := ui.NewMemoFunc(v.shown, nil)
	a.auditFilterBar(v)
	ui.DynamicOn(func() string { return cmp.Or(v.err.Get(), v.missing.Get()) }, func(msg string) {
		if msg != "" {
			ui.Text(msg).Style(style.TextColor(style.Palette.Danger), style.Padding(10, 16)).Selectable()
		}
	})
	a.auditList(h, shown)
	ui.DynamicOn(func() int64 {
		list := shown.Get()
		row := v.row.Get()
		if row >= 0 && row < len(list) {
			return list[row].Seq
		}
		return -1
	}, func(seq int64) {
		if seq < 0 {
			return
		}
		list := shown.Peek()
		row := v.row.Peek()
		if row >= 0 && row < len(list) {
			auditDetail(list[row])
		}
	})
	// The count, the check of the chain and the rest, at the foot, so the
	// entries start under the filters.
	ui.Row().Style(style.Padding(widgets.PadSectionY, widgets.PadSectionX), style.Gap(8), style.Align(style.Center), style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0)).Children(func() {
		ui.Text(func() string {
			list := shown.Get()
			return auditCount(len(list), len(v.events)) + " · Secrets are redacted. ↵ opens a statement in a new editor."
		}).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.Grow(1), style.Shrink(1))
		a.auditActions(v)
		ui.Button("Close").OnClick(func() {
			h.open.Set(false)
		})
	})
}

// auditFilterBar draws the filters over the entries.
func (a *App) auditFilterBar(v *auditState) {
	ui.Row().Style(style.Padding(widgets.PadSectionY, widgets.PadSectionX), style.Gap(10), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Icon(widgets.IconShield).Style(style.FontSize(widgets.IconLarge), style.TextColor(style.Palette.Accent)).Tooltip(auditAbout)
		widgets.SearchBox(v.filter, "Filter by statement, connection, user or error", 0).AutoFocus()
		ui.Select(v.kind, auditKinds).Label("Kind")
		ui.Checkbox(v.traffic, "Traffic").Disabled(v.log == nil).
			Tooltip("Every statement and command as it went to a server, the app's own reads of schemas and its probes too. Hidden by default: there is a lot of it.").
			OnChange(func() { v.reload(a) })
		ui.Segmented(v.origin, auditOrigins...).Label("Written by").
			Tooltip("Typed: what a person wrote, in an editor, the console, a file or a dashboard. App: what the app sent for what was asked of it.")
	})
}

// auditActions checks the log's chain and offers the rest in a menu.
func (a *App) auditActions(v *auditState) {
	c := ui.Current()
	ui.DynamicOn(func() uint64 {
		if v.checking.Get() {
			return 0
		}
		return v.verifiedVer.Get() + 1
	}, func(st uint64) {
		if st == 0 || v.verified == nil {
			return
		}
		if v.verified.Intact() {
			label, tip := auditVerifiedText(*v.verified)
			ui.Text(label).Style(style.FontSize(widgets.TextSmall), style.TextColor(style.Palette.Success), style.FontWeight(style.Bold)).Tooltip(tip)
			return
		}
		widgets.FormError(fmt.Sprintf("✗ Entry %d: %s", v.verified.Broken, v.verified.Reason)).Style(style.FontWeight(style.Bold))
	})
	if l := v.log; l != nil {
		widgets.OnClick(ui.Button("Verify Integrity"), func() string {
			return widgets.When(v.checking.Get(), "The log is being checked")
		}, func() {
			v.checking.Set(true)
			host.BackgroundResetOnPanic(a, func() { v.checking.Set(false) }, func() func() {
				res, err := l.Verify()
				return func() {
					v.checking.Set(false)
					if err != nil {
						v.err.Set(err.Error())
						return
					}
					v.verified = &res
					v.verifiedVer.Set(v.verifiedVer.Peek() + 1)
				}
			})
		})
		// The rest, less often wanted, in a menu.
		widgets.IconButton(widgets.IconMore, "More").Menu(func(m *ui.Menu) {
			m.Item("Copy Head").OnClick(func() {
				// The last entry's number and hash: kept elsewhere, as
				// in a ticket, they show later that the log was not
				// rewritten or cut short.
				seq, hash, err := l.Head()
				if err != nil {
					a.ShowReport(widgets.ErrorReportOf("Could not copy the audit head", err))
				} else {
					a.WriteClipboard(fmt.Sprintf("dgopher audit head: entry %d, sha256 %s", seq, hash))
					c.Toast("Copied the audit head")
				}
			})
			m.Item("Export…").OnClick(func() {
				a.exportAudit(l)
			})
			m.Item("Show File").OnClick(func() {
				mygo.Shell.ShowItemInFolder(v.file)
			})
		})
	}
}

// auditVerifiedText formats the terse integrity banner and its tooltip for
// unrotated, archived, and pruned intact chains.
func auditVerifiedText(v audit.Verification) (label, tooltip string) {
	live := v.Entries - v.Archived
	switch {
	case !v.Full():
		label = fmt.Sprintf("✓ Chain intact from #%d: %d entries (%d pruned)", v.FirstSeq, v.Entries, v.PrunedThrough)
		counts := fmt.Sprintf("%d live", live)
		if v.ArchiveFiles > 0 {
			counts = fmt.Sprintf("%d live, %d archived in %d files", live, v.Archived, v.ArchiveFiles)
		}
		tooltip = fmt.Sprintf("Entries 1–%d were removed by the retention policy. Every remaining entry from #%d onward verifies (%s). Compare against a copy of the head kept elsewhere to catch a cut-off end or full rewrite.",
			v.PrunedThrough, v.FirstSeq, counts)
	case v.Archived > 0:
		label = fmt.Sprintf("✓ Chain intact: %d entries (%d archived)", v.Entries, v.Archived)
		tooltip = fmt.Sprintf("No entry was changed, removed, inserted or moved from entry #1 (%d live, %d archived in %d files). A cut-off end, or a log rewritten whole, shows only against a copy of the head kept elsewhere.",
			live, v.Archived, v.ArchiveFiles)
	default:
		label = fmt.Sprintf("✓ Chain intact: %d entries", v.Entries)
		tooltip = "No entry was changed, removed, inserted or moved, and the log starts at its first entry. A cut-off end, or a log rewritten whole, shows only against a copy of the head kept elsewhere."
	}
	return label, tooltip
}

// auditList draws the entries shown; one submitted opens its statement.
func (a *App) auditList(h *historyState, shown *ui.Memo[[]audit.Event]) {
	c := ui.Current()
	v := h.audit
	cols := []ui.TableColumn{
		{Title: "Time", Width: 170}, {Title: "Kind", Width: 90}, {Title: "By", Width: 50}, {Title: "Connection", Width: 170},
		{Title: "What", MinWidth: 200}, {Title: "Rows", Width: 70, Align: style.End}, {Title: "Took", Width: 70, Align: style.End},
	}
	rows := func() []auditRow {
		list := shown.Get()
		out := make([]auditRow, len(list))
		for i, e := range list {
			out[i] = auditRow{idx: i, event: e}
		}
		return out
	}
	now := time.Now()
	winTheme := widgets.WindowTheme()
	ui.Themed(func() *ui.Theme {
		prev := c.Theme()
		pal := widgets.PaletteFor(c)
		dense := widgets.ChosenCells(*prev, prev.Background, pal.CellSelected)
		dense.Spacing = 2.5
		return &dense
	}).Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		table := ui.Table(rows, func(r auditRow) int { return r.idx }, cols, func(r auditRow, col int) {
			e := r.event
			switch col {
			case 0:
				at := e.Time.Local()
				ui.Text(auditTime(at, now)).Style(style.FontSize(widgets.TextSmall), style.Font(widgets.MonoFont), style.SingleLine(true)).Tooltip(at.Format(time.RFC1123))
			case 1:
				// The kinds that change or refuse something as tinted chips;
				// the rest, most of the log, plain.
				ui.Text(e.Kind).Style(
					style.FontSize(widgets.TextSmall), style.SingleLine(true),
					style.Dynamic(func() style.Attr {
						if col, ok := kindColor(winTheme(), e.Kind); ok {
							return style.Of(
								style.TextColor(col), style.FontWeight(500),
								style.Padding(0, 6), style.Radius(widgets.RadiusSmall),
								style.Background(widgets.TintNotice(col)),
							)
						}
						return style.TextColor(widgets.PaletteFor(c).Muted)
					}),
				)
			case 2:
				if e.Origin != "" {
					ui.Text(e.Origin).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true))
				}
			case 3:
				ui.Row().Style(style.Gap(6)).Children(func() {
					if e.Environment != "" {
						ui.Box().Style(style.Width(7), style.Height(7), style.Radius(widgets.RadiusRound), style.Background(widgets.EnvironmentColor(dbEnv(e.Environment))))
					}
					ui.Text(e.Connection).Style(style.FontSize(widgets.TextBody), style.SingleLine(true))
				})
			case 4:
				what := cmp.Or(e.Statement, e.Detail)
				txt := ui.Text(widgets.OneLine(what, 200)).Style(style.FontSize(widgets.TextSmall), style.Font(widgets.MonoFont), style.SingleLine(true))
				switch {
				case e.Error != "":
					txt.Style(style.TextColor(style.Palette.Danger))
				case e.Kind == audit.KindTraffic:
					txt.Style(style.TextColor(widgets.MutedColor()))
				}
			case 5:
				if e.Rows > 0 {
					ui.Text(fmt.Sprint(e.Rows)).Style(style.FontSize(widgets.TextSmall), style.FontFeatures("tnum"))
				}
			case 6:
				if e.DurationMS > 0 {
					ui.Text(widgets.FormatDuration(time.Duration(e.DurationMS)*time.Millisecond)).Style(style.FontSize(widgets.TextSmall), style.FontFeatures("tnum"))
				}
			}
		}).Select(v.row).OnActivate(func(r auditRow) {
			if stmt := cmp.Or(r.event.Typed, r.event.Statement); stmt != "" {
				a.openStatement(h, r.event.ConnectionID, r.event.Database, stmt)
			}
		}).Style(style.Grow(1)).Label("Audit entries")
		ui.Watch(v.scrollSeq.Get, func(_, _ uint64) {
			if i := v.scrollRow.Peek(); i >= 0 && table.Rows != nil {
				table.Rows.ScrollTo(i, style.Center)
			}
		})
	})
}

// auditDetail draws the whole of the entry chosen.
func auditDetail(e audit.Event) {
	ui.Column().Style(style.Padding(widgets.PadSectionY, widgets.PadSectionX), style.Gap(4), style.MaxHeight(220), style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0)).Children(func() {
		ui.ScrollView().Children(func() {
			ui.Column().Style(style.Gap(4)).Children(func() {
				ui.Textf("#%d · %s · %s · %s", e.Seq, e.Time.Local().Format(time.RFC3339), e.User, e.Kind).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor())).Selectable()
				if e.Purpose != "" {
					ui.Text("Sent by the app " + e.Purpose).Style(style.FontSize(widgets.TextBody)).Selectable()
				}
				if e.Typed != "" {
					ui.Text("Typed").Style(style.FontSize(widgets.TextMeta), style.FontWeight(style.Bold), style.TextColor(widgets.MutedColor()))
					ui.Text(e.Typed).Style(style.Font(widgets.MonoFont), style.FontSize(widgets.TextSmall)).Selectable()
					ui.Text("Sent").Style(style.FontSize(widgets.TextMeta), style.FontWeight(style.Bold), style.TextColor(widgets.MutedColor()))
				}
				if e.Statement != "" {
					ui.Text(e.Statement).Style(style.Font(widgets.MonoFont), style.FontSize(widgets.TextSmall)).Selectable()
				}
				if e.Params != "" {
					ui.Text("Parameters: "+e.Params).Style(style.Font(widgets.MonoFont), style.FontSize(widgets.TextSmall)).Selectable()
				}
				if e.Detail != "" {
					ui.Text(e.Detail).Style(style.FontSize(widgets.TextBody)).Selectable()
				}
				if e.Error != "" {
					ui.Text(e.Error).Style(style.FontSize(widgets.TextBody), style.TextColor(style.Palette.Danger)).Selectable()
				}
				ui.Text("hash "+e.Hash+"  ←  "+e.Prev).Style(style.Font(widgets.MonoFont), style.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor())).Selectable()
			})
		})
	})
}

// exportAudit writes the audit log, one JSON entry per line, to a file
// the user chooses.
func (a *App) exportAudit(l *audit.Log) {
	host.FileDialog(a).Save(mygo.SaveDialogOptions{Title: "Export the Audit Log",
		DefaultPath: "dgopher-audit-" + time.Now().Format("20060102") + ".jsonl"}, func(path string) {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err == nil {
			err = l.Export(f)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
		}
		a.Post(func() {
			if err != nil {
				a.ShowReport(widgets.ErrorReportOf("Could not export the audit log", err))
				return
			}
			a.Toast("Exported the audit log to "+filepath.Base(path), "", nil)
		})
	})
}

func dbEnv(s string) db.Environment { return db.Environment(s) }
