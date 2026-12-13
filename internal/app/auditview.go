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
	"github.com/egoist/mygo/ui"
)

// auditState is the audit log's tab of the history dialog.
type auditState struct {
	log      *audit.Log
	file     string // the state file the log is in
	events   []audit.Event
	read     bool
	err      string
	filter   string
	kind     string
	origin   int // one of auditOrigins
	list     ui.ListState
	row      int
	verified *audit.Verification
	checking bool
	// want is the entry to choose once the log is read; 0 for none.
	want int64
	// missing says the entry asked for is not among those read.
	missing string
	// traffic shows every statement and command as sent, read with them.
	traffic bool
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
	v := &auditState{log: p.Audit, kind: auditKinds[0], row: -1}
	v.list.Selected = &v.row
	if p.Audit == nil {
		v.err = "The audit log could not be opened: " + p.AuditErr
		if p.Err != "" {
			v.err = "The project could not be read: " + p.Err
		}
		return v
	}
	v.file = p.Local.Path()
	v.reload(a)
	return v
}

// reload reads the newest entries again, with the traffic or without.
func (v *auditState) reload(a *App) {
	l, traffic := v.log, v.traffic
	a.Background(func() func() {
		events, err := l.Read(auditShown, traffic)
		return func() {
			if traffic != v.traffic {
				return // asked again since
			}
			v.events, v.read, v.err = events, true, ""
			if err != nil {
				v.err = err.Error()
			}
			if v.want != 0 {
				v.choose(v.want)
				v.want = 0
			}
		}
	})
}

// choose shows every entry and chooses the one numbered seq, once read.
func (v *auditState) choose(seq int64) {
	v.filter, v.kind, v.origin, v.missing = "", auditKinds[0], 0, ""
	if !v.read {
		v.want = seq
		return
	}
	for i, e := range v.events {
		if e.Seq == seq {
			v.row = i
			v.list.ScrollIntoView(i)
			return
		}
	}
	if len(v.events) > 0 && seq < v.events[len(v.events)-1].Seq {
		v.missing = fmt.Sprintf("Entry %d is older than the newest %d shown (it may be archived in .dgopher/audit/ or pruned by retention).", seq, len(v.events))
		return
	}
	v.missing = fmt.Sprintf("Entry %d is not among the newest %d.", seq, len(v.events))
}

func (v *auditState) shown() []audit.Event {
	f := strings.ToLower(strings.TrimSpace(v.filter))
	origin := auditOriginValues[v.origin]
	var out []audit.Event
	for _, e := range v.events {
		if v.kind != auditKinds[0] && e.Kind != v.kind {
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
func kindColor(th *ui.Theme, kind string) (ui.Color, bool) {
	switch kind {
	case audit.KindBlocked:
		return th.Danger, true
	case audit.KindConfirm, audit.KindKill, audit.KindTrust, audit.KindPruned:
		return th.Warning, true
	case audit.KindEdit, audit.KindImport:
		return th.Accent, true
	}
	return ui.Color{}, false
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

func (a *App) auditTab(c *ui.Context, h *historyState) {
	v := h.audit
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	shown := v.shown()
	a.auditFilterBar(c, v)
	if msg := cmp.Or(v.err, v.missing); msg != "" {
		ui.Text(c, msg).TextColor(th.Danger).Padding(10, 16).Selectable()
	}
	a.auditList(c, h, shown)
	if v.row >= 0 && v.row < len(shown) {
		auditDetail(c, shown[v.row])
	}
	// The count, the check of the chain and the rest, at the foot, so the
	// entries start under the filters.
	ui.Row(c).Padding(widgets.PadSectionY, widgets.PadSectionX).Gap(8).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(th.Border).Children(func() {
		ui.Text(c, auditCount(len(shown), len(v.events))+" · Secrets are redacted. ↵ opens a statement in a new editor.").FontSize(widgets.TextSmall).TextColor(pal.Muted).Grow(1).Shrink(1)
		a.auditActions(c, v)
		if ui.Button(c, "Close").Clicked() {
			h.open = false
		}
	})
}

// auditFilterBar draws the filters over the entries.
func (a *App) auditFilterBar(c *ui.Context, v *auditState) {
	th := c.Theme()
	ui.Row(c).Padding(widgets.PadSectionY, widgets.PadSectionX).Gap(10).BorderWidth(0, 0, 1, 0).BorderColor(th.Border).Children(func() {
		ui.Icon(c, widgets.IconShield).FontSize(widgets.IconLarge).TextColor(th.Accent).Tooltip(auditAbout)
		widgets.SearchBox(c, &v.filter, "Filter by statement, connection, user or error", 0).AutoFocus()
		ui.Select(c, &v.kind, auditKinds).Label("Kind")
		if ui.Checkbox(c, &v.traffic, "Traffic").Disabled(v.log == nil).
			Tooltip("Every statement and command as it went to a server, the app's own reads of schemas and its probes too. Hidden by default: there is a lot of it.").Changed() {
			v.reload(a)
		}
		ui.Segmented(c, &v.origin, auditOrigins...).Label("Written by").
			Tooltip("Typed: what a person wrote, in an editor, the console, a file or a dashboard. App: what the app sent for what was asked of it.")
	})
}

// auditActions checks the log's chain and offers the rest in a menu.
func (a *App) auditActions(c *ui.Context, v *auditState) {
	th := c.Theme()
	switch {
	case v.checking:
	case v.verified != nil && v.verified.Intact():
		label, tip := auditVerifiedText(*v.verified)
		ui.Text(c, label).FontSize(widgets.TextSmall).TextColor(th.Success).Bold().Tooltip(tip)
	case v.verified != nil:
		widgets.FormError(c, fmt.Sprintf("✗ Entry %d: %s", v.verified.Broken, v.verified.Reason)).Bold()
	}
	if v.log != nil && widgets.Clicked(ui.Button(c, "Verify Integrity"), widgets.When(v.checking, "The log is being checked")) {
		v.checking = true
		l := v.log
		host.BackgroundResetOnPanic(a, func() { v.checking = false }, func() func() {
			res, err := l.Verify()
			return func() {
				v.checking = false
				if err != nil {
					v.err = err.Error()
					return
				}
				v.verified = &res
			}
		})
	}
	// The rest, less often wanted, in a menu.
	if l := v.log; l != nil {
		widgets.IconButton(c, widgets.IconMore, "More").Menu(func(m *ui.Menu) {
			if m.Item("Copy Head").Chosen() {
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
			}
			if m.Item("Export…").Chosen() {
				a.exportAudit(l)
			}
			if m.Item("Show File").Chosen() {
				mygo.Shell.ShowItemInFolder(v.file)
			}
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
func (a *App) auditList(c *ui.Context, h *historyState, shown []audit.Event) {
	v := h.audit
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	cols := []ui.TableColumn{
		{Title: "Time", Width: 170}, {Title: "Kind", Width: 90}, {Title: "By", Width: 50}, {Title: "Connection", Width: 170},
		{Title: "What", MinWidth: 200}, {Title: "Rows", Width: 70, Align: ui.End}, {Title: "Took", Width: 70, Align: ui.End},
	}
	dense := widgets.ChosenCells(*th, th.Background, widgets.ChosenRow(c))
	dense.Spacing = 2.5
	c.SetTheme(&dense)
	now := time.Now()
	table := ui.Table(c, &v.list, cols, len(shown), func(r, col int) {
		e := shown[r]
		switch col {
		case 0:
			at := e.Time.Local()
			ui.Text(c, auditTime(at, now)).FontSize(widgets.TextSmall).Font(widgets.MonoFont).SingleLine().Tooltip(at.Format(time.RFC1123))
		case 1:
			// The kinds that change or refuse something as tinted chips;
			// the rest, most of the log, plain.
			kind := ui.Text(c, e.Kind).FontSize(widgets.TextSmall).SingleLine()
			if col, ok := kindColor(th, e.Kind); ok {
				kind.TextColor(col).FontWeight(500).Padding(0, 6).Radius(widgets.RadiusSmall).Background(widgets.TintNotice(col))
			} else {
				kind.TextColor(pal.Muted)
			}
		case 2:
			if e.Origin != "" {
				ui.Text(c, e.Origin).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine()
			}
		case 3:
			ui.Row(c).Gap(6).Children(func() {
				if e.Environment != "" {
					ui.Box(c).Size(7, 7).Radius(widgets.RadiusRound).Background(widgets.EnvironmentColor(dbEnv(e.Environment)))
				}
				ui.Text(c, e.Connection).FontSize(widgets.TextBody).SingleLine()
			})
		case 4:
			what := cmp.Or(e.Statement, e.Detail)
			txt := ui.Text(c, widgets.OneLine(what, 200)).FontSize(widgets.TextSmall).Font(widgets.MonoFont).SingleLine()
			switch {
			case e.Error != "":
				txt.TextColor(th.Danger)
			case e.Kind == audit.KindTraffic:
				txt.TextColor(pal.Muted)
			}
		case 5:
			if e.Rows > 0 {
				ui.Text(c, fmt.Sprint(e.Rows)).FontSize(widgets.TextSmall).FontFeatures("tnum")
			}
		case 6:
			if e.DurationMS > 0 {
				ui.Text(c, widgets.FormatDuration(time.Duration(e.DurationMS)*time.Millisecond)).FontSize(widgets.TextSmall).FontFeatures("tnum")
			}
		}
	}).Grow(1).Label("Audit entries")
	c.SetTheme(th)
	if table.Submitted() && v.row >= 0 && v.row < len(shown) {
		if e := shown[v.row]; cmp.Or(e.Typed, e.Statement) != "" {
			a.openStatement(h, e.ConnectionID, e.Database, cmp.Or(e.Typed, e.Statement))
		}
	}
}

// auditDetail draws the whole of the entry chosen.
func auditDetail(c *ui.Context, e audit.Event) {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	ui.Column(c).Padding(widgets.PadSectionY, widgets.PadSectionX).Gap(4).MaxHeight(220).BorderWidth(1, 0, 0, 0).BorderColor(th.Border).Children(func() {
		ui.Scroll(c).Children(func() {
			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, fmt.Sprintf("#%d · %s · %s · %s", e.Seq, e.Time.Local().Format(time.RFC3339), e.User, e.Kind)).FontSize(widgets.TextSmall).TextColor(pal.Muted).Selectable()
				if e.Purpose != "" {
					ui.Text(c, "Sent by the app "+e.Purpose).FontSize(widgets.TextBody).Selectable()
				}
				if e.Typed != "" {
					ui.Text(c, "Typed").FontSize(widgets.TextMeta).Bold().TextColor(pal.Muted)
					ui.Text(c, e.Typed).Font(widgets.MonoFont).FontSize(widgets.TextSmall).Selectable()
					ui.Text(c, "Sent").FontSize(widgets.TextMeta).Bold().TextColor(pal.Muted)
				}
				if e.Statement != "" {
					ui.Text(c, e.Statement).Font(widgets.MonoFont).FontSize(widgets.TextSmall).Selectable()
				}
				if e.Params != "" {
					ui.Text(c, "Parameters: "+e.Params).Font(widgets.MonoFont).FontSize(widgets.TextSmall).Selectable()
				}
				if e.Detail != "" {
					ui.Text(c, e.Detail).FontSize(widgets.TextBody).Selectable()
				}
				if e.Error != "" {
					ui.Text(c, e.Error).FontSize(widgets.TextBody).TextColor(th.Danger).Selectable()
				}
				ui.Text(c, "hash "+e.Hash+"  ←  "+e.Prev).Font(widgets.MonoFont).FontSize(widgets.TextMeta).TextColor(pal.Muted).Selectable()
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
