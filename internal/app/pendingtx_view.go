package app

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/settings"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// The list's size: a fixed eight rows, so that nothing below moves as
// transactions open and end.
const (
	pendingRowHeight = 26
	pendingListRows  = 8
)

// The list's columns, but the connection's, which takes the room left.
const (
	pendingEnvWidth     = 76
	pendingTabWidth     = 160
	pendingStateWidth   = 190
	pendingChangedWidth = 70
	pendingStmtsWidth   = 48
	pendingOpenWidth    = 60
)

func (t *pendingTxTab) View(c *ui.Context) {
	t.follow()
	pal := widgets.PaletteOf(c)
	if len(t.rows) > 0 {
		c.After(time.Second) // the ages move on; a gap in drawing says the tab was hidden
	}
	root := ui.Column(c).Grow(1).Focusable().FocusRing(false).AutoFocus().Label("Pending transactions")
	root.Children(func() {
		t.toolbar(c)
		if len(t.rows) == 0 {
			ui.Column(c).Grow(1).Justify(ui.Center).AlignItems(ui.Center).Gap(4).Children(func() {
				ui.Text(c, "No open transactions").FontWeight(600)
				ui.Text(c, "A transaction you open in any tab shows here.").TextColor(pal.Muted)
			})
			t.statusLine(c)
			return
		}
		t.header(c)
		ui.Scroll(c.Key("rows")).Height(pendingRowHeight * pendingListRows).Shrink(0).Children(func() {
			ui.Column(c).Children(func() {
				for _, r := range t.rows {
					t.row(c.Key(r), r)
				}
			})
		})
		t.statementsPane(c)
		t.statusLine(c)
	})
	if t.ask != nil {
		t.askView(c)
	}
	if t.refocus && t.ask == nil {
		root.Focus() // back from the question, the keys go on in the list
		t.refocus = false
	}
	if t.a.KeysTo(t) && t.ask == nil {
		t.keys(c, root)
	}
}

// keys are the list's own: the keymap holds no key without ⌘, Ctrl or Alt
// that types, so these cannot be rebound; the editor's Commit and Roll
// Back keys work here too.
func (t *pendingTxTab) keys(c *ui.Context, root ui.Element) {
	switch {
	case root.Shortcut(0, ui.KeyDown):
		t.move(1, false)
	case root.Shortcut(0, ui.KeyUp):
		t.move(-1, false)
	case root.Shortcut(ui.Shift, ui.KeyDown):
		t.move(1, true)
	case root.Shortcut(ui.Shift, ui.KeyUp):
		t.move(-1, true)
	case root.Shortcut(0, ui.KeySpace):
		if t.cursor != nil {
			t.chosen[t.cursor] = !t.chosen[t.cursor]
		}
	case root.Shortcut(ui.Cmd, ui.KeyA):
		t.chooseAll()
	case root.Shortcut(0, ui.KeyC), keymap.Pressed(c, keymap.Commit):
		t.end(true)
	case root.Shortcut(0, ui.KeyR), keymap.Pressed(c, keymap.Rollback):
		t.end(false)
	case root.Shortcut(0, ui.KeyG), root.Shortcut(0, ui.KeyEnter):
		t.goTo()
	case root.Shortcut(ui.Cmd, ui.KeyC):
		t.copyStatements()
	}
}

func (t *pendingTxTab) toolbar(c *ui.Context) {
	n := len(t.targets())
	widgets.Bar(c, "Pending transactions", func() {
		if widgets.Clicked(t.keyButton(c, "commit", "Commit", n, "c").Tooltip(keymap.Hint("Commit the chosen transactions", keymap.Commit)), t.endWhy(true)) {
			t.end(true)
		}
		if widgets.Clicked(t.keyButton(c, "roll-back", "Roll Back", n, "r").Tooltip(keymap.Hint("Roll back the chosen transactions", keymap.Rollback)), t.endWhy(false)) {
			t.end(false)
		}
		none := widgets.When(t.cursor == nil, "No transaction is chosen")
		if widgets.Clicked(t.keyButton(c, "go-to", "Go to Tab", -1, "g").Tooltip("Show the tab that holds the transaction"), none) {
			t.goTo()
		}
	})
}

// keyButton is a toolbar button with the count it acts on, its width
// kept for two digits so that the buttons beside keep their place, and
// its key; no count for n < 0.
func (t *pendingTxTab) keyButton(c *ui.Context, key, label string, n int, keys string) ui.Element {
	pal := widgets.PaletteOf(c)
	full := label
	if n >= 0 {
		full = fmt.Sprintf("%s %d", label, n)
	}
	b := ui.Button(c.Key(key), "").Label(full)
	b.Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, label)
			if n >= 0 {
				ui.Text(c, strconv.Itoa(n)).Width(14).FontFeatures("tnum")
			}
			ui.Text(c, keys).Font(widgets.MonoFont).FontSize(widgets.TextMeta).TextColor(pal.Muted)
		})
	})
	return b
}

func (t *pendingTxTab) header(c *ui.Context) {
	pal := widgets.PaletteOf(c)
	cell := func(s string, w float32, end bool) {
		txt := ui.Text(c, s).FontSize(widgets.TextMeta).TextColor(pal.Muted).SingleLine()
		if w > 0 {
			txt.Width(w).Shrink(0)
		} else {
			txt.Grow(1).Shrink(1).MinWidth(0)
		}
		if end {
			txt.TextAlign(ui.End)
		}
	}
	ui.Row(c).Gap(8).Padding(3, 8, 3, 11).Background(pal.GridHeader).Children(func() {
		cell("Env", pendingEnvWidth, false)
		cell("Connection", 0, false)
		cell("Tab", pendingTabWidth, false)
		cell("State", pendingStateWidth, false)
		cell("Changed", pendingChangedWidth, true)
		cell("Stmts", pendingStmtsWidth, true)
		cell("Open", pendingOpenWidth, true)
	})
}

func (t *pendingTxTab) row(c *ui.Context, r *pendingRow) {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	cfg := &r.h.Connection().Config
	ink := th.Text
	if r.ended != "" {
		ink = pal.Muted
	}
	row := ui.Row(c).Height(pendingRowHeight).Gap(8).Padding(0, 8, 0, 0).AlignItems(ui.Center).Border(1, ui.Color{})
	switch {
	case t.chosen[r]:
		row.Background(widgets.ChosenRow(c))
	case row.Hovered():
		row.Background(pal.Hover)
	}
	if r == t.cursor {
		row.Border(1, th.Accent)
		if t.reveal {
			row.ScrollIntoView()
			t.reveal = false
		}
	}
	stmts, changed := r.counts()
	state, stateInk, stateTip := t.stateOf(c, r)
	row.Label(r.h.Title() + " on " + cfg.Name).Children(func() {
		ui.Box(c).Width(3).Height(pendingRowHeight - 2).Shrink(0).Background(widgets.SafetyColor(cfg))
		ui.Row(c).Width(pendingEnvWidth).Shrink(0).Children(func() { envShort(c, cfg, r.ended != "") })
		ui.Text(c, cfg.Name).TextColor(ink).SingleLine().Grow(1).Shrink(1).MinWidth(0)
		title := r.h.Title()
		if n := len(t.insiders(r)); n > 0 && r.ended == "" {
			title += fmt.Sprintf(" +%d", n)
		}
		ui.Text(c, title).TextColor(ink).SingleLine().Width(pendingTabWidth).Shrink(0).Tooltip(r.h.Title())
		st := ui.Text(c, state).TextColor(stateInk).SingleLine().Width(pendingStateWidth).Shrink(0)
		if stateTip != "" {
			st.Tooltip(stateTip)
		}
		changedText := "—"
		if changed > 0 {
			changedText = settings.GroupDigits(strconv.FormatInt(changed, 10))
		}
		numeric(c, changedText, pendingChangedWidth, ink)
		numeric(c, settings.GroupDigits(strconv.Itoa(stmts)), pendingStmtsWidth, ink)
		age := "—"
		if r.ended == "" {
			age = shortAge(t.a.now.Sub(r.opened))
		}
		numeric(c, age, pendingOpenWidth, pal.Muted)
	})
	if row.Clicked() {
		t.click(r, row.ClickModifiers())
	}
}

// numeric is a right-aligned number of a column w wide.
func numeric(c *ui.Context, s string, w float32, ink ui.Color) {
	ui.Text(c, s).TextColor(ink).Width(w).Shrink(0).TextAlign(ui.End).SingleLine().FontFeatures("tnum")
}

// envShort is the short name of a connection's environment, in its
// colors: production and staging solid.
func envShort(c *ui.Context, cfg *db.Config, dim bool) {
	fill, ink := widgets.EnvironmentLabel(cfg.Env, widgets.SafetyColor(cfg), c.Theme().Background)
	label := map[db.Environment]string{db.Production: "PROD", db.Staging: "STAGING"}[cfg.Env]
	if label == "" {
		label = "DEV"
	}
	b := ui.Text(c, label).FontSize(widgets.TextMeta).Bold().TextColor(ink).Background(fill).Padding(0, 5).Radius(widgets.RadiusSmall).
		SingleLine().Tooltip(cfg.Env.Label())
	if dim {
		b.Opacity(0.5)
	}
}

// stateOf says how the row's transaction stands, blank when healthy, in
// its color, with the detail on hover.
func (t *pendingTxTab) stateOf(c *ui.Context, r *pendingRow) (text string, ink ui.Color, tip string) {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	switch {
	case r.ended != "":
		if strings.HasPrefix(r.ended, "not ") {
			return "✕ " + r.ended, th.Danger, r.ended
		}
		return "✓ " + r.ended, pal.Muted, ""
	case r.note != "":
		return "✕ " + r.note, th.Danger, r.note
	case r.h.TxFailed():
		return "✕ aborted · roll back only", th.Danger, "An error aborted the transaction: it can only be rolled back"
	case r.h.Busy():
		return "▸ running " + widgets.Clock(t.a.now.Sub(r.busySince)), pal.Muted, "A statement is running in it"
	}
	if w := t.a.idleWarn; w != nil && w.tab == r.h {
		left := max(0, int(w.deadline.Sub(t.a.now).Round(time.Second).Seconds()))
		return fmt.Sprintf("◷ rolls back in %ds", left), th.Warning, "Idle past the connection's limit"
	}
	return "", th.Text, ""
}

// shortAge writes how long a transaction has been open: 48s, 3m12s, 2h05m.
func shortAge(d time.Duration) string {
	s := int(d / time.Second)
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		return fmt.Sprintf("%dm%02ds", s/60, s%60)
	}
	return fmt.Sprintf("%dh%02dm", s/3600, s/60%60)
}

// statementsPane lists what the cursor row's transaction ran, newest last.
func (t *pendingTxTab) statementsPane(c *ui.Context) {
	pal := widgets.PaletteOf(c)
	r := t.cursor
	if r == nil {
		return
	}
	ran, earlier := r.statements()
	stmts, _ := r.counts()
	cfg := &r.h.Connection().Config
	ui.Row(c).Gap(4).Padding(widgets.PadStatusY, widgets.PadStatusX).Background(pal.GridHeader).BorderWidth(1, 0, 0, 0).BorderColor(c.Theme().Border).Children(func() {
		ui.Text(c, r.h.Title()).FontSize(widgets.TextSmall).FontWeight(600).SingleLine()
		meta := " on " + cfg.Name + " · " + widgets.Count(stmts, "statement")
		// The transaction is seen open once its first statement ends.
		since := r.opened
		if len(ran) > 0 && earlier == 0 && ran[0].At.Before(since) {
			since = ran[0].At
		}
		if !since.IsZero() {
			meta += " · since " + since.Format("15:04:05")
		}
		ui.Text(c, meta).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine().Shrink(1)
	})
	if len(ran) == 0 && earlier == 0 {
		ui.Text(c, "No statements kept: it began before this tab could see them, or in a way it does not log.").
			FontSize(widgets.TextSmall).TextColor(pal.Muted).Padding(6, 8)
		ui.Spacer(c)
		return
	}
	// Numbered as run, the earlier ones counted: BEGIN and the like are not.
	nums := make([]int, len(ran))
	n := earlier
	for i, s := range ran {
		if !s.Control {
			n++
		}
		nums[i] = n
	}
	head := 0
	if earlier > 0 {
		head = 1
	}
	if t.paneRow != r {
		// Another transaction's statements show from their newest.
		t.paneRow = r
		t.statementList = ui.ListState{FollowEnd: true}
	}
	d := db.LexDialect(cfg.Engine)
	// A virtual list: only the lines in view are drawn, of thousands.
	ui.List(c.Key("statements"), &t.statementList, head+len(ran), func(i int) {
		if i < head {
			ui.Text(c, fmt.Sprintf("+%s earlier", settings.GroupDigits(strconv.Itoa(earlier)))).Font(widgets.MonoFont).
				FontSize(widgets.TextSmall).TextColor(pal.Muted).Padding(2, 8, 2, 112)
			return
		}
		statementLine(c, ran[i-head], nums[i-head], d)
	}).Grow(1)
}

// statementLine is one statement: its number (none for BEGIN and the
// like, shown dim), time, text on one line in d's colors, rows and
// duration.
func statementLine(c *ui.Context, s connection.TxStatement, n int, d sqltext.Dialect) {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	mono := func(txt string) ui.Element {
		return ui.Text(c, txt).Font(widgets.MonoFont).FontSize(widgets.TextSmall).SingleLine()
	}
	ui.Row(c).Gap(8).Padding(1, 8).AlignItems(ui.Center).Children(func() {
		num := ""
		if !s.Control {
			num = strconv.Itoa(n)
		}
		mono(num).TextColor(pal.Muted).Width(30).Shrink(0).TextAlign(ui.End)
		mono(s.At.Format("15:04:05")).TextColor(pal.Muted).Width(62).Shrink(0)
		if s.Control {
			mono(widgets.OneLine(s.SQL, 400)).TextColor(pal.Muted).Grow(1).Shrink(1).MinWidth(0)
		} else {
			widgets.SQLLine(c, s.SQL, d, 400).FontSize(widgets.TextSmall).SingleLine().Grow(1).Shrink(1).MinWidth(0).Tooltip(s.SQL)
		}
		if s.Tab != "" {
			ui.Text(c, s.Tab).FontSize(widgets.TextMeta).TextColor(pal.Muted).Padding(0, 4).Radius(widgets.RadiusSmall).
				Border(1, th.Border).SingleLine().Shrink(0).Tooltip("Ran in " + s.Tab + ", inside this transaction")
		}
		var rows ui.Element
		switch {
		case s.Err != "":
			rows = mono("error").TextColor(th.Danger).Tooltip(s.Err)
		case s.Control || s.Rows < 0:
			rows = mono("")
		case s.Writes:
			rows = mono(settings.GroupDigits(strconv.FormatInt(s.Rows, 10)) + " changed")
		default:
			rows = mono(settings.GroupDigits(strconv.FormatInt(s.Rows, 10)) + " returned").TextColor(pal.Muted)
		}
		rows.Width(110).Shrink(0).TextAlign(ui.End)
		took := ""
		if !s.Control {
			took = widgets.FormatDuration(s.Took)
		}
		mono(took).TextColor(pal.Muted).Width(60).Shrink(0).TextAlign(ui.End)
	})
}

func (t *pendingTxTab) statusLine(c *ui.Context) {
	pal := widgets.PaletteOf(c)
	open := 0
	for _, r := range t.rows {
		if t.isOpen(r) {
			open++
		}
	}
	left := fmt.Sprintf("%d open", open)
	if n := t.chosenCount(); n > 1 {
		left += fmt.Sprintf(" · %d chosen", n)
	}
	ui.Row(c).Gap(8).Padding(widgets.PadStatusY, widgets.PadStatusX).BorderWidth(1, 0, 0, 0).BorderColor(c.Theme().Border).Children(func() {
		ui.Text(c, left).FontSize(widgets.TextSmall).TextColor(pal.Muted)
		ui.Spacer(c)
		if t.outcome != "" {
			ui.Text(c, widgets.FirstLine(t.outcome)).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine().Shrink(1).
				Tooltip(cmp.Or(t.outcomeDetail, t.outcome))
		}
	})
}

// askView asks before a commit of several transactions, or of one on
// production, naming each.
func (t *pendingTxTab) askView(c *ui.Context) {
	ask := t.ask
	pal := widgets.PaletteOf(c)
	n, prod := len(ask.rows), 0
	for _, r := range ask.rows {
		if onProduction(r) {
			prod++
		}
	}
	transactions := widgets.Count(n, "transaction")
	title := "Commit " + transactions + "?"
	if prod > 0 {
		title = fmt.Sprintf("Commit %s, %d on production?", transactions, prod)
		if n == 1 {
			title = "Commit 1 transaction on production?"
		}
	}
	confirmed := false
	widgets.Modal(c, &ask.open, widgets.DialogSmall, func() {
		ui.Column(c).Gap(12).Children(func() {
			widgets.DialogTitle(c, title)
			ui.Column(c).Gap(4).Children(func() {
				for _, r := range ask.rows {
					cfg := &r.h.Connection().Config
					_, changed := r.counts()
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Row(c).Width(pendingEnvWidth).Shrink(0).Children(func() { envShort(c, cfg, false) })
						ui.Text(c, cfg.Name+" · "+r.h.Title()+" · "+widgets.GroupedCount(changed, "row")+" changed").SingleLine().Shrink(1)
					})
				}
			})
			ui.Text(c, "A commit cannot be undone.").TextColor(pal.Muted)
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, "Cancel").AutoFocus().Clicked() {
					ask.open = false
				}
				commit := ui.Button(c.Key("ask-commit"), "").Label(fmt.Sprintf("Commit %d", n))
				commit.Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, fmt.Sprintf("Commit %d", n))
						ui.Text(c, keymap.First(keymap.ConfirmDialog)).Font(widgets.MonoFont).FontSize(widgets.TextMeta).TextColor(pal.Muted)
					})
				})
				if widgets.Activated(c, commit) {
					confirmed = true
				}
			})
		})
	})
	if confirmed {
		ask.open = false
		t.finish(ask.rows, true)
	}
	if !ask.open {
		t.ask, t.refocus = nil, true
	}
}
