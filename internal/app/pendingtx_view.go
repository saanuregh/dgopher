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

	"github.com/egoist/mygo/style"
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

func (t *pendingTxTab) View() {
	c := ui.Current()
	t.ensure()

	var stopTimer func()
	var tick func()
	tick = func() {
		t.follow()
		stopTimer = c.After(time.Second, tick)
	}
	stopTimer = c.After(time.Second, tick)
	ui.OnCleanup(func() {
		if stopTimer != nil {
			stopTimer()
			stopTimer = nil
		}
	})
	ui.WatchFunc(func() uint64 {
		h := t.a.txKick.Get()
		if t.a.idleWarn.Get() != nil {
			h = h*31 + 1
		}
		for w, o := range t.a.everyTab() {
			h = h*31 + uint64(w.panes.Version()) + 3
			if th, ok := o.(txHolder); ok {
				h = h*31 + 7
				if th.OpenTx() {
					h += 1
				}
				if th.TxFailed() {
					h += 2
				}
				if th.Busy() {
					h += 4
				}
			}
		}
		return h
	}, func(_, _ uint64) {
		t.follow()
	}, nil)

	root := ui.Column().Style(widgets.FlexFill).Focusable().FocusRing(false).AutoFocus().Label("Pending transactions")
	t.keys(root)
	root.Children(func() {
		t.toolbar()
		ui.Show(func() bool {
			t.rowsVer.Get()
			return len(t.rows) == 0
		}, func() {
			widgets.EmptyState(nil, "No open transactions", "A transaction you open in any tab shows here.", nil)
			t.statusLine()
		}, func() {
			t.header()
			ui.ScrollView().Key("rows").Style(style.Height(pendingRowHeight*pendingListRows), style.NoShrink(true)).Children(func() {
				ui.Column().Children(func() {
					ui.For(func() []*pendingRow {
						t.rowsVer.Get()
						return t.rows
					}, func(r *pendingRow) *pendingRow { return r }, func(r *pendingRow) {
						t.row(r)
					})
				})
			})
			t.statementsPane()
			t.statusLine()
		})
	})
	ui.DynamicOn(t.ask.Get, func(ask *pendingCommitAsk) {
		if ask != nil {
			t.askView(ask, root)
		}
	})
}

// keys are the list's own: the keymap holds no key without ⌘, Ctrl or Alt
// that types, so these cannot be rebound; the editor's Commit and Roll
// Back keys work here too.
func (t *pendingTxTab) keys(root ui.Element) {
	active := func() bool { return t.a.KeysTo(t) && t.ask.Peek() == nil }
	on := func(mods ui.Modifiers, key ui.Key, fn func()) {
		root.OnShortcut(mods, key, func() {
			if active() {
				fn()
			}
		})
	}
	on(0, ui.KeyDown, func() { t.move(1, false) })
	on(0, ui.KeyUp, func() { t.move(-1, false) })
	on(ui.Shift, ui.KeyDown, func() { t.move(1, true) })
	on(ui.Shift, ui.KeyUp, func() { t.move(-1, true) })
	on(0, ui.KeySpace, func() {
		if cur := t.cursor.Peek(); cur != nil {
			t.chosen[cur] = !t.chosen[cur]
			t.bumpChosen()
		}
	})
	on(ui.Cmd, ui.KeyA, t.chooseAll)
	on(0, ui.KeyC, func() { t.end(true) })
	on(0, ui.KeyR, func() { t.end(false) })
	on(0, ui.KeyG, t.goTo)
	on(0, ui.KeyEnter, t.goTo)
	on(ui.Cmd, ui.KeyC, t.copyStatements)
	keymap.OnWhen(keymap.Commit, active, func() { t.end(true) })
	keymap.OnWhen(keymap.Rollback, active, func() { t.end(false) })
}

func (t *pendingTxTab) toolbar() {
	count := func() int { return len(t.targets()) }
	widgets.Bar("Pending transactions", func() {
		widgets.OnClickTip(
			t.keyButton("commit", "Commit", count, "c"),
			keymap.HintFn("Commit the chosen transactions", keymap.Commit),
			func() string { return t.endWhy(true) },
			func() { t.end(true) },
		)
		widgets.OnClickTip(
			t.keyButton("roll-back", "Roll Back", count, "r"),
			keymap.HintFn("Roll back the chosen transactions", keymap.Rollback),
			func() string { return t.endWhy(false) },
			func() { t.end(false) },
		)
		widgets.OnClickTip(
			t.keyButton("go-to", "Go to Tab", nil, "g"),
			"Show the tab that holds the transaction",
			func() string { return widgets.When(t.cursor.Get() == nil, "No transaction is chosen") },
			t.goTo,
		)
	})
}

// keyButton is a toolbar button with the count it acts on, its width
// kept for two digits so that the buttons beside keep their place, and
// its key; no count for count == nil.
func (t *pendingTxTab) keyButton(key, label string, count func() int, keys string) ui.Element {
	full := func() string {
		if count == nil {
			return label
		}
		return fmt.Sprintf("%s %d", label, count())
	}
	b := ui.Button("").Key(key).Label(full)
	b.Children(func() {
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
			ui.Text(label)
			if count != nil {
				ui.Text(func() string { return strconv.Itoa(count()) }).Style(style.Width(14), style.FontFeatures("tnum"))
			}
			ui.Text(keys).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()))
		})
	})
	return b
}

func (t *pendingTxTab) header() {
	c := ui.Current()
	cell := func(s string, w float32, end bool) {
		attrs := []style.Attr{widgets.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()), style.SingleLine(true)}
		if w > 0 {
			attrs = append(attrs, style.Width(w), style.Shrink(0))
		} else {
			attrs = append(attrs, style.Grow(1), style.Shrink(1), style.MinWidth(0))
		}
		if end {
			attrs = append(attrs, style.TextAlign(style.End))
		}
		ui.Text(s).Style(attrs...)
	}
	ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceSM, widgets.SpaceXS, widgets.SpaceMD)), style.NoShrink(true), style.Background(func() style.Color {
		return widgets.PaletteFor(c).GridHeader
	})).Children(func() {
		cell("Env", pendingEnvWidth, false)
		cell("Connection", 0, false)
		cell("Tab", pendingTabWidth, false)
		cell("State", pendingStateWidth, false)
		cell("Changed", pendingChangedWidth, true)
		cell("Stmts", pendingStmtsWidth, true)
		cell("Open", pendingOpenWidth, true)
	})
}

func (t *pendingTxTab) row(r *pendingRow) {
	c := ui.Current()
	cfg := &r.h.Connection().Config
	ink := func() style.Color {
		t.rowsVer.Get()
		t.tickVer.Get()
		if r.ended != "" {
			return widgets.PaletteFor(c).Muted
		}
		return style.Palette.Text
	}
	row := ui.Row().Style(
		style.Height(pendingRowHeight), style.Gap(widgets.Space(widgets.SpaceSM)), style.PaddingEnd(widgets.Space(widgets.SpaceSM)), style.Align(style.Center),
		style.BorderWidth(1),
		style.Dynamic(func() style.Attr {
			t.chosenVer.Get()
			t.rowsVer.Get()
			isCur := t.cursor.Get() == r
			border := style.BorderColor(style.Transparent)
			if isCur {
				border = style.BorderColor(style.Palette.Accent)
			}
			if t.chosen[r] {
				th := c.Theme()
				tint := th.Accent.Alpha(0.14)
				if th.Dark {
					tint = th.Accent.Alpha(0.24)
				}
				return style.Of(border, style.Background(tint))
			}
			return style.Of(border, style.Hover(style.Background(widgets.PaletteFor(c).Hover)))
		}),
	)
	ui.Watch(t.revealVer.Get, func(v, prev uint64) {
		if v != prev && t.cursor.Peek() == r {
			row.ScrollIntoView(ui.ScrollIntoViewOptions{})
		}
	})
	row.Label(func() string { return r.h.Title() + " on " + cfg.Name }).Children(func() {
		ui.Box().Style(style.Width(3), style.Height(pendingRowHeight-2), style.NoShrink(true), style.Background(widgets.SafetyColor(cfg)))
		ui.Row().Style(style.Width(pendingEnvWidth), style.NoShrink(true)).Children(func() {
			envShort(cfg, func() bool {
				t.rowsVer.Get()
				t.tickVer.Get()
				return r.ended != ""
			})
		})
		ui.Text(cfg.Name).Style(style.TextColor(ink), style.SingleLine(true), style.Grow(1), style.Shrink(1), style.MinWidth(0))
		ui.Text(func() string {
			t.rowsVer.Get()
			t.tickVer.Get()
			title := r.h.Title()
			if n := len(t.insiders(r)); n > 0 && r.ended == "" {
				title += fmt.Sprintf(" +%d", n)
			}
			return title
		}).Style(style.TextColor(ink), style.SingleLine(true), style.Width(pendingTabWidth), style.NoShrink(true)).Tooltip(r.h.Title)
		ui.Text(func() string {
			text, _, _ := t.stateOf(c, r)
			return text
		}).Style(
			style.TextColor(func() style.Color {
				_, col, _ := t.stateOf(c, r)
				return col
			}),
			style.SingleLine(true), style.Width(pendingStateWidth), style.NoShrink(true),
		).Tooltip(func() string {
			_, _, tip := t.stateOf(c, r)
			return tip
		})
		numeric(func() string {
			t.tickVer.Get()
			_, changed := r.counts()
			if changed > 0 {
				return settings.GroupDigits(strconv.FormatInt(changed, 10))
			}
			return "—"
		}, pendingChangedWidth, ink)
		numeric(func() string {
			t.tickVer.Get()
			stmts, _ := r.counts()
			return settings.GroupDigits(strconv.Itoa(stmts))
		}, pendingStmtsWidth, ink)
		numeric(func() string {
			t.tickVer.Get()
			if r.ended == "" {
				return shortAge(c.Now().Sub(r.opened))
			}
			return "—"
		}, pendingOpenWidth, widgets.MutedColor())
	})
	row.OnClick(func() {
		t.click(r, c.Modifiers())
	})
}

// numeric is a right-aligned number of a column w wide.
func numeric[V ui.StringValue, C style.ColorValue](s V, w float32, ink C) {
	ui.Text(s).Style(style.TextColor(ink), style.Width(w), style.NoShrink(true), style.TextAlign(style.End), style.SingleLine(true), style.FontFeatures("tnum"))
}

// envShort is the short name of a connection's environment, in its
// colors: production and staging solid.
func envShort(cfg *db.Config, dim func() bool) {
	b := widgets.EnvBadge(func() *db.Config { return cfg }, widgets.EnvBadgeCompact)
	if dim != nil {
		b.Style(ui.LiveOpacity(func() float32 {
			if dim() {
				return 0.5
			}
			return 1
		}))
	}
}

// stateOf says how the row's transaction stands, blank when healthy, in
// its color, with the detail on hover.
func (t *pendingTxTab) stateOf(c *ui.Context, r *pendingRow) (text string, ink style.Color, tip string) {
	t.rowsVer.Get()
	t.tickVer.Get()
	muted := widgets.PaletteFor(c).Muted
	switch {
	case r.ended != "":
		if strings.HasPrefix(r.ended, "not ") {
			return "✕ " + r.ended, style.Palette.Danger, r.ended
		}
		return "✓ " + r.ended, muted, ""
	case r.note != "":
		return "✕ " + r.note, style.Palette.Danger, r.note
	case r.h.TxFailed():
		return "✕ aborted · roll back only", style.Palette.Danger, "An error aborted the transaction: it can only be rolled back"
	case r.h.Busy():
		return "▸ running " + widgets.Clock(c.Now().Sub(r.busySince)), muted, "A statement is running in it"
	}
	if w := t.a.idleWarn.Get(); w != nil && w.tab == r.h {
		left := max(0, int(w.deadline.Sub(c.Now()).Round(time.Second).Seconds()))
		return fmt.Sprintf("◷ rolls back in %ds", left), style.Palette.Warning, "Idle past the connection's limit"
	}
	return "", style.Palette.Text, ""
}

type pendingStmtItem struct {
	key     int
	earlier int
	stmt    connection.TxStatement
	num     int
}

// statementsPane lists what the cursor row's transaction ran, newest last.
func (t *pendingTxTab) statementsPane() {
	c := ui.Current()
	ui.DynamicOn(t.cursor.Get, func(r *pendingRow) {
		if r == nil {
			return
		}
		cfg := &r.h.Connection().Config
		d := db.LexDialect(cfg.Engine)
		ui.Row().Style(
			style.Gap(widgets.Space(widgets.SpaceXS)), style.Padding(widgets.PadStatusY, widgets.PadStatusX), style.NoShrink(true),
			style.Background(func() style.Color { return widgets.PaletteFor(c).GridHeader }),
			style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0),
		).Children(func() {
			ui.Text(r.h.Title).Style(widgets.FontSize(widgets.TextSmall), style.FontWeight(600), style.SingleLine(true))
			ui.Text(func() string {
				t.tickVer.Get()
				ran, earlier := r.statements()
				stmts, _ := r.counts()
				meta := " on " + cfg.Name + " · " + widgets.Count(stmts, "statement")
				// The transaction is seen open once its first statement ends.
				since := r.opened
				if len(ran) > 0 && earlier == 0 && ran[0].At.Before(since) {
					since = ran[0].At
				}
				if !since.IsZero() {
					meta += " · since " + since.Format("15:04:05")
				}
				return meta
			}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Shrink(1))
		})
		ui.Show(func() bool {
			t.tickVer.Get()
			ran, earlier := r.statements()
			return len(ran) == 0 && earlier == 0
		}, func() {
			ui.Text("No statements kept: it began before this tab could see them, or in a way it does not log.").
				Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.Padding(widgets.Pad(widgets.SpaceSM)))
			ui.Spacer()
		}, func() {
			items := func() []pendingStmtItem {
				t.tickVer.Get()
				ran, earlier := r.statements()
				var out []pendingStmtItem
				if earlier > 0 {
					out = append(out, pendingStmtItem{key: -1, earlier: earlier})
				}
				n := earlier
				for i, st := range ran {
					if !st.Control {
						n++
					}
					out = append(out, pendingStmtItem{key: i, stmt: st, num: n})
				}
				return out
			}
			// A virtual list: only the lines in view are drawn, of thousands.
			ui.List(items, func(it pendingStmtItem) int { return it.key }, func(it pendingStmtItem, _ ui.ListRow) {
				if it.key < 0 {
					// Align under the statement SQL column past the index and time columns.
					earlierIndent := widgets.Space(widgets.SpaceSM)*3 + 30 + 62
					ui.Textf("+%s earlier", settings.GroupDigits(strconv.Itoa(it.earlier))).
						Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.Padding(widgets.Pad(widgets.SpaceXXS, widgets.SpaceSM)), style.PaddingStart(earlierIndent))
					return
				}
				statementLine(it.stmt, it.num, d)
			}).FollowEnd().Key("statements").Style(style.Grow(1))
		})
	})
}

// statementLine is one statement: its number (none for BEGIN and the
// like, shown dim), time, text on one line in d's colors, rows and
// duration.
func statementLine(s connection.TxStatement, n int, d sqltext.Dialect) {
	mono := func(txt string, attrs ...style.Attr) ui.Element {
		base := []style.Attr{style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.SingleLine(true)}
		return ui.Text(txt).Style(append(base, attrs...)...)
	}
	ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Padding(widgets.Pad(widgets.SpaceXXS, widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
		num := ""
		if !s.Control {
			num = strconv.Itoa(n)
		}
		mono(num, style.TextColor(widgets.MutedColor()), style.Width(30), style.Shrink(0), style.TextAlign(style.End))
		mono(s.At.Format("15:04:05"), style.TextColor(widgets.MutedColor()), style.Width(62), style.Shrink(0))
		if s.Control {
			mono(widgets.OneLine(s.SQL, 400), style.TextColor(widgets.MutedColor()), style.Grow(1), style.Shrink(1), style.MinWidth(0))
		} else {
			widgets.SQLLine(s.SQL, d, 400).Style(widgets.FontSize(widgets.TextSmall), style.SingleLine(true), style.Grow(1), style.Shrink(1), style.MinWidth(0)).Tooltip(s.SQL)
		}
		if s.Tab != "" {
			ui.Text(s.Tab).Style(widgets.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()), style.Padding(widgets.Pad(0, widgets.SpaceXS)), style.Radius(widgets.RadiusSmall), style.BorderWidth(1), style.BorderColor(style.Palette.
				Border), style.SingleLine(true), style.NoShrink(true)).Tooltip("Ran in " + s.Tab + ", inside this transaction")
		}
		rowAttrs := []style.Attr{style.Width(110), style.Shrink(0), style.TextAlign(style.End)}
		switch {
		case s.Err != "":
			mono("error", append(rowAttrs, style.TextColor(style.Palette.Danger))...).Tooltip(s.Err)
		case s.Control || s.Rows < 0:
			mono("", rowAttrs...)
		case s.Writes:
			mono(settings.GroupDigits(strconv.FormatInt(s.Rows, 10))+" changed", rowAttrs...)
		default:
			mono(settings.GroupDigits(strconv.FormatInt(s.Rows, 10))+" returned", append(rowAttrs, style.TextColor(widgets.MutedColor()))...)
		}
		took := ""
		if !s.Control {
			took = widgets.FormatDuration(s.Took)
		}
		mono(took, style.TextColor(widgets.MutedColor()), style.Width(60), style.Shrink(0), style.TextAlign(style.End))
	})
}

func (t *pendingTxTab) statusLine() {
	ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Padding(widgets.PadStatusY, widgets.PadStatusX), style.NoShrink(true), style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0)).Children(func() {
		ui.Text(func() string {
			t.rowsVer.Get()
			t.tickVer.Get()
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
			return left
		}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
		ui.Spacer()
		ui.DynamicOn(t.outcome.Get, func(out string) {
			if out == "" {
				return
			}
			ui.Text(widgets.FirstLine(out)).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Shrink(1)).
				Tooltip(func() string { return cmp.Or(t.outcomeDetail.Get(), t.outcome.Get()) })
		})
	})
}

// askView asks before a commit of several transactions, or of one on
// production, naming each.
func (t *pendingTxTab) askView(ask *pendingCommitAsk, root ui.Element) {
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
	bandCfg := func() *db.Config {
		var first *connection.Conn
		var maxEnv db.Environment
		seen := map[*connection.Conn]bool{}
		for _, r := range ask.rows {
			cn := r.h.Connection()
			if cn == nil {
				continue
			}
			t.a.TrackConn(cn)
			if first == nil {
				first = cn
				maxEnv = cn.Config.Env
			}
			seen[cn] = true
			if envRisk(cn.Config.Env) > envRisk(maxEnv) {
				maxEnv = cn.Config.Env
			}
		}
		if first == nil {
			return nil
		}
		if len(seen) == 1 {
			return &first.Config
		}
		return &db.Config{
			Name: fmt.Sprintf("%d connections", len(seen)),
			Env:  maxEnv,
		}
	}
	widgets.EnvModal(ask.open, bandCfg, widgets.DialogSmall, func() {
		ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle(title)
			ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceXS))).Children(func() {
				for _, r := range ask.rows {
					r := r
					cfg := &r.h.Connection().Config
					ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
						ui.Row().Style(style.Width(pendingEnvWidth), style.NoShrink(true)).Children(func() { envShort(cfg, nil) })
						ui.Text(func() string {
							_, changed := r.counts()
							return cfg.Name + " · " + r.h.Title() + " · " + widgets.GroupedCount(changed, "row") + " changed"
						}).Style(style.SingleLine(true), style.Shrink(1))
					})
				}
			})
			ui.Text("A commit cannot be undone.").Style(style.TextColor(widgets.MutedColor()))
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Justify(style.End)).Children(func() {
				ui.Button("Cancel").AutoFocus().OnClick(func() {
					ask.open.Set(false)
				})
				commit := ui.Button("").Key("ask-commit").Label(fmt.Sprintf("Commit %d", n))
				commit.Children(func() {
					ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
						ui.Textf("Commit %d", n)
						ui.Text(keymap.FirstFn(keymap.ConfirmDialog)).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()))
					})
				})
				widgets.OnConfirm(commit, func() {
					ask.open.Set(false)
					t.finish(ask.rows, true)
				})
			})
		})
	})
	ui.Watch(ask.open.Get, func(open, _ bool) {
		if !open && t.ask.Peek() == ask {
			t.ask.Set(nil)
			root.Focus() // back from the question, the keys go on in the list
		}
	})
}
