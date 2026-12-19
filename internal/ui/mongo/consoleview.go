package mongo

import (
	"fmt"
	"slices"
	"strconv"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/keymap"
	"dgopher/internal/mongosh"
	"dgopher/internal/redact"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"go.mongodb.org/mongo-driver/v2/bson"
)

// View builds the console: its bar, the editor, and the results of the
// last run under it.
func (t *ConsoleTab) View() {
	a := t.a
	keys := func() bool { return a.KeysTo(t) }
	keymap.OnWhen(keymap.Run, keys, t.Run)
	keymap.OnWhen(keymap.RunScript, keys, t.RunScript)

	ui.Watch(func() [2]uint64 {
		return [2]uint64{a.TrackConn(t.conn), t.ver.Get()}
	}, func(_, _ [2]uint64) {
		if t.conn.Doc() != nil && t.collsOf != t.Database {
			t.readNames()
		}
	})
	ui.Watch(func() uint64 {
		return a.TrackConn(t.conn)
	}, func(_, _ uint64) {
		if t.conn.Doc() == nil && (t.running || slices.ContainsFunc(t.results, func(r *consoleResult) bool {
			return r.loading || r.cancel != nil || r.cursor != nil
		})) {
			t.Disconnected()
		}
	})
	host.OnSettingsChange(t.a, &t.syncedSettings, t.SyncSettings)

	ui.Column().Style(style.Grow(1)).Children(func() {
		t.toolbar()
		ui.SplitVerticalPercent(t.editorPct, func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
				t.Editor.View(a.Settings().EditorFont)
				ui.Watch(func() [2]uint64 {
					return [2]uint64{t.Editor.State.Version(), keymap.Version()}
				}, func(_, _ [2]uint64) {
					t.syncRunLines()
					t.Editor.Refresh()
				})
			})
		}, func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() { t.resultsView() })
		}).Style(style.Grow(1))
	})
}

// SyncSettings applies updated editor font settings to the console editor.
func (t *ConsoleTab) SyncSettings() {
	t.Editor.SetFontSize(t.a.Settings().EditorFont)
}

// syncRunLines puts a ▶ before each statement of the text, found again
// only when the text changes.
func (t *ConsoleTab) syncRunLines() {
	if text := t.Editor.Text(); text != t.linesText || t.runLines == nil {
		t.linesText, t.stmts, t.runLines = text, statementsOf(text, 0), []int{}
		for _, s := range t.stmts {
			line, _ := t.Editor.LineCol(s.from)
			t.runLines = append(t.runLines, line)
		}
	}
	stmts := t.stmts
	t.Editor.RunLines = t.runLines
	t.Editor.RunTip = keymap.Hint("Run the statement", keymap.Run)
	t.Editor.Run = func(line int) {
		for _, s := range stmts {
			if l, _ := t.Editor.LineCol(s.from); l == line {
				t.run([]statement{s})
				return
			}
		}
	}
}

// toolbar is the console's bar, as the SQL editor's: where statements
// run, what runs them, and the database they run on.
func (t *ConsoleTab) toolbar() {
	a := t.a
	runLasted := widgets.Lasted(func() time.Time {
		t.ver.Get()
		if t.running {
			return t.runStart
		}
		return time.Time{}
	})

	ui.Row().Key("console-bar").Style(style.Align(style.Center), style.NoShrink(true), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Toolbar(func() {
			widgets.RunsOn(host.ConnConfig(a, t.conn), "console")
			widgets.ConnectStatus(t.conn, func() widgets.ConnectState {
				a.TrackConn(t.conn)
				return widgets.ConnectState{
					Connecting: t.conn.Status == connection.StatusConnecting,
					Offline:    !a.Online(),
					Compact:    true,
				}
			}, func(act widgets.ConnectAction) {
				switch act {
				case widgets.ConnectAsked:
					a.Connect(t.conn, nil)
				case widgets.DisconnectAsked:
					a.Disconnect(t.conn)
				case widgets.ConnectDetails:
					a.ShowReport(widgets.ConnectionReport(t.conn, func() { a.Connect(t.conn, nil) }, nil))
				}
			})
		}).Label("Connection").Style(style.Padding(widgets.Pad(widgets.SpaceXS, 0, widgets.SpaceXS, widgets.SpaceSM)), style.NoShrink(true))
		ui.Divider().Style(style.Margin(8, 6))
		widgets.Bar("Console", func() {
			widgets.MorphToolButton("run", func() widgets.MorphToolState {
				keymap.Version()
				if runLasted.Get() {
					t.ver.Get()
					return widgets.MorphToolState{
						Icon:  widgets.IconStop,
						Label: "Stop",
						Tip:   "Stop the running statement",
						Tint:  style.Palette.Danger,
						Busy:  true,
						Since: t.runStart,
					}
				}
				return widgets.MorphToolState{
					Icon:  widgets.IconPlay,
					Label: "Run",
					Tip:   keymap.Hint("Run the statement at the caret, or those selected", keymap.Run),
					Tint:  style.Palette.Success,
				}
			}, func() {
				if runLasted.Peek() {
					t.Stop()
				} else {
					t.Run()
				}
			})
			widgets.ToolButton(widgets.IconLayers, "Run Script", keymap.HintFn("Run all statements", keymap.RunScript)).Key("run-script").OnClick(t.RunScript)
			ui.Spacer()
			ui.Show(func() bool {
				a.TrackConn(t.conn)
				t.ver.Get()
				return t.conn.Doc() != nil && len(t.databases) > 0
			}, func() {
				options := func() []string {
					t.ver.Get()
					opts := t.databases
					if !slices.Contains(opts, t.Database) {
						opts = append([]string{t.Database}, opts...) // a database not made yet, as use makes it
					}
					return opts
				}
				ui.Select(t.dbSig, options).Label("Database").Tooltip(func() string {
					t.ver.Get()
					if t.Database != "" {
						return "Database: " + t.Database + " — statements run on this database"
					}
					return "The database statements run on, as use switches it"
				}).Style(widgets.ToolbarSelectStyle()).
					OnChange(func() {
						t.SwitchDatabase(t.dbSig.Peek())
					})
			})
		}).Style(style.Grow(1), style.Padding(widgets.Pad(widgets.SpaceXS, 0)), style.BorderWidth(0, 0, 0, 0))
	})
}

func (t *ConsoleTab) currentResult() *consoleResult {
	if t.shown >= 0 && t.shown < len(t.results) {
		return t.results[t.shown]
	}
	return nil
}

func (r *consoleResult) syncView() {
	docs := r.docs
	if docs == nil && r.cursor == nil {
		// A reply is one document, shown as a tree first.
		if r.gen == 0 {
			r.view.mode.Set(showTree)
			r.gen = 1
		}
		docs = []bson.Raw{}
		if r.reply != nil {
			docs = []bson.Raw{r.reply}
		}
	}
	r.view.set(docs, r.gen)
}

// summary says what a result holds.
func (r *consoleResult) summary() string {
	switch {
	case r.docs != nil || r.cursor != nil:
		n := widgets.Count(len(r.docs), "document")
		if !r.done {
			n += " loaded"
		}
		return n
	case r.affected >= 0:
		return widgets.Count(r.affected, "document") + " changed"
	case r.reply == nil:
		return "no document"
	}
	return "a reply"
}

// title names a result's pill: what ran, and how many documents.
func (r *consoleResult) title() string {
	what := r.op.Method
	if r.op.Collection != "" {
		what = r.op.Collection + "." + what
	}
	if (r.op.Method == "show" || r.op.Method == "use") && r.op.Collection == "" && len(r.op.Args) > 0 {
		what = r.op.Method + " " + fmt.Sprint(r.op.Args[0])
	}
	switch {
	case r.docs != nil || r.cursor != nil:
		return fmt.Sprintf("%s · %d", what, len(r.docs))
	case r.affected >= 0:
		return fmt.Sprintf("%s · %d", what, r.affected)
	}
	return what
}

// resultsView is a pill per result and the output, and the one chosen.
func (t *ConsoleTab) resultsView() {
	c := ui.Current()
	activeResult := func() *consoleResult {
		t.ver.Get()
		return t.currentResult()
	}
	ui.Watch(activeResult, func(r, _ *consoleResult) {
		if r != nil && r.view.gen != r.gen {
			r.syncView()
		}
	})

	// The pills scroll in what the bar leaves them; the switch and Open
	// in keep their place, and the note shows only where there is room
	// for it besides the pills, else in Open in's tooltip.
	ui.Row().Key("result-bar").Style(style.Padding(widgets.PadToolbarY, widgets.PadToolbarX), style.Gap(widgets.Space(widgets.SpaceXS)), style.Align(style.Center), style.NoShrink(true), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 1, 0)).
		Draw(func(_ *ui.Painter, rect ui.Rect) {
			if rect.W != t.resultBarW.Peek() {
				w := rect.W
				c.Post(func() { t.resultBarW.Set(w) })
			}
		}).Children(func() {
		ui.ScrollView().Style(style.Direction(style.Horizontal), style.Overflow(style.ScrollX), style.Grow(1), style.Shrink(1), style.MinWidth(0)).Key("result-pills").Children(func() {
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceXXS))).Children(func() {
				ui.DynamicOn(t.resultsVer.Get, func(uint64) {
					for i, res := range t.results {
						i, res := i, res
						widgets.Pill(res.title(), func() bool {
							t.ver.Get()
							return i == t.shown
						}).Key("result" + strconv.Itoa(i)).
							Tooltip(widgets.OneLine(redact.Mongo(res.op.Text), 200)).
							OnClick(func() {
								t.shown = i
								t.bump()
							})
					}
					widgets.Pill("Output", func() bool {
						t.ver.Get()
						return t.currentResult() == nil
					}).Key("output").Tooltip("What ran, and errors").OnClick(func() {
						t.shown = len(t.results)
						t.bump()
					})
				})
			})
		})
		ui.DynamicOn(activeResult, func(r *consoleResult) {
			if r == nil || (r.docs == nil && r.cursor == nil && r.reply == nil) {
				return
			}
			hasDocs := r.docs != nil || r.cursor != nil
			coll := findCollection(r.op)
			openIn := ""
			if hasDocs && coll != "" && t.OpenCollection != nil {
				openIn = "Open in " + r.database + "." + coll
			}
			r.view.modeButtons()
			ui.Show(func() bool {
				if !hasDocs {
					return false
				}
				t.resultsVer.Get()
				pillsW := pillWidth("Output")
				for _, res := range t.results {
					pillsW += pillWidth(res.title())
				}
				return t.resultBarW.Get()-pillsW-modeSwitchWidth-pillWidth(openIn)-readOnlyNoteWidth > 0
			}, func() {
				ui.Text(readOnlyNote).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.NoShrink(true))
			})
			if openIn != "" {
				widgets.ToolButton(widgets.IconArrowRight, openIn, "Browse and edit "+coll+"'s documents: these are read-only").
					Key("open-in").Style(style.Shrink(0)).OnClick(func() {
					t.OpenCollection(r.database, coll)
				})
			}
		})
	})

	ui.DynamicOn(activeResult, func(r *consoleResult) {
		if r == nil {
			t.outputView()
			return
		}
		if r.reply == nil && r.docs == nil && r.cursor == nil {
			ui.Text(r.summary()).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.Padding(widgets.Pad(widgets.SpaceMD)))
			ui.Spacer()
		} else {
			roots := func() []treeRoot {
				if r.docs == nil && r.cursor == nil {
					return []treeRoot{{doc: r.reply}}
				}
				return plainRoots(r.docs)
			}
			r.view.body(t.a, roots, func(gridEl ui.Element) {
				keymap.OnElement(gridEl, keymap.FetchNext, func() { t.loadMore(r, false) })
				keymap.OnElement(gridEl, keymap.FetchAll, func() { t.loadMore(r, true) })
			})
		}
		ui.DynamicOn(func() string {
			t.ver.Get()
			return r.err
		}, func(msg string) {
			if msg != "" {
				widgets.ErrorBanner(widgets.ErrorReport{Title: "Could not read more documents", Detail: msg}, t.a.ShowReport)
			}
		})
		if r.docs == nil && r.cursor == nil {
			return
		}
		ui.Row().Key("result-status").Style(style.Padding(widgets.PadStatusY, widgets.PadStatusX), style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center), style.NoShrink(true), style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0)).Children(func() {
			ui.Spacer()
			ui.Text(func() string {
				t.ver.Get()
				status := widgets.Count(len(r.docs), "document")
				if !r.done {
					status += " loaded"
				}
				return status + " in " + widgets.FormatDuration(r.elapsed)
			}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true))
			ui.Show(func() bool {
				t.ver.Get()
				return r.loading || t.canLoadMore(r)
			}, func() {
				ui.Show(func() bool {
					t.ver.Get()
					return r.loading
				}, func() {
					widgets.StatusButton("Stop").Key("stop-load").Tooltip("Stop reading more documents").OnClick(func() { t.stopLoadMore(r) })
				}, func() {
					widgets.StatusButton("Load More").Key("load-more").Tooltip(keymap.HintFn("Read the next documents", keymap.FetchNext)).OnClick(func() { t.loadMore(r, false) })
					widgets.StatusButton("Fetch All").Key("fetch-all").Tooltip(keymap.HintFn("Read every document", keymap.FetchAll)).OnClick(func() { t.loadMore(r, true) })
				})
			})
		})
	})
}

// readOnlyNote says why a console's documents are not edited.
const readOnlyNote = "Read-only: open the collection to edit documents"

// cancelLoad aborts any in-flight page read and retires the cursor, since
// cancelling a MongoDB cursor's context leaves it permanently unusable.
func (r *consoleResult) cancelLoad(a Host) bool {
	r.loadGen++
	if r.cancel != nil {
		r.cancel()
		r.cancel = nil
	}
	was := r.loading
	r.loading = false
	if was {
		r.retireCursor(a)
	}
	return was
}

func (r *consoleResult) retireCursor(a Host) {
	r.cursorClosed = true
	if cur := r.cursor; cur != nil {
		r.cursor = nil
		closeCursorAsync(a, cur)
	}
}

func (t *ConsoleTab) canLoadMore(r *consoleResult) bool {
	return !r.done && !r.cursorClosed && (r.cursor != nil || t.fetchPage != nil)
}

// The widths the result bar's parts take, roughly, to tell whether the
// note fits: a pill's or a button's from its label.
const (
	modeSwitchWidth   = 90
	readOnlyNoteWidth = 300
)

func pillWidth(label string) float32 {
	if label == "" {
		return 0
	}
	return float32(len([]rune(label))*7 + 28)
}

// findCollection is the collection a find reads, which Open in opens; ""
// for another statement.
func findCollection(op mongosh.Op) string {
	if op.Method == "find" && op.Collection != "" {
		return op.Collection
	}
	return ""
}

// outputView lists what ran and what failed.
func (t *ConsoleTab) outputView() {
	ui.ScrollView().Style(style.Grow(1), style.Width(style.Fill), style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD))).Children(func() {
		ui.Dynamic(func() {
			t.ver.Get()
			if len(t.output) == 0 {
				ui.Text(func() string {
					keymap.Version()
					if k := widgets.KeyLabel(keymap.First(keymap.Run)); k != "" {
						return `Write a statement, as db.orders.find({ status: "paid" }), and run it with ` + k + "."
					}
					return `Write a statement, as db.orders.find({ status: "paid" }), and run it with Run.`
				}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
				return
			}
			for i, l := range t.output {
				st := style.Of(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall))
				if l.err {
					st = style.Of(st, style.TextColor(style.Palette.Danger))
				}
				ui.Text(l.text).Key("line" + strconv.Itoa(i)).Style(st).Selectable()
			}
			if t.running {
				ui.Text("Running…").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
			}
		})
	})
}
