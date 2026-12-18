package modelview

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/datamodel"
	"dgopher/internal/db"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// whyNoMigration says why the migration cannot be opened or applied, ""
// when it can.
func whyNoMigration(differs, applying, readOnly bool) string {
	switch {
	case !differs:
		return "Nothing differs: there is no migration"
	case applying:
		return "The migration is running"
	case readOnly:
		return "The connection is read-only"
	}
	return ""
}

// comparison is a model compared with a database's schema, or another
// model.
type comparison struct {
	label  string // what the model is compared with
	other  *datamodel.Model
	diffs  []datamodel.TableDiff
	counts map[datamodel.State]int // diffs in each state, counted once
	// The database's, when the model is compared with one.
	conn             *connection.Conn
	database, schema string

	drop     *ui.Signal[bool] // a migration drops what the model lacks
	showSame *ui.Signal[bool]
	applying *ui.Signal[bool]
	cancel   func() // stops the migration running
}

func newComparison(label string, other *datamodel.Model, diffs []datamodel.TableDiff, conn *connection.Conn, database, schema string) *comparison {
	counts := map[datamodel.State]int{}
	for _, d := range diffs {
		counts[d.State]++
	}
	return &comparison{
		label:    label,
		other:    other,
		diffs:    diffs,
		counts:   counts,
		conn:     conn,
		database: database,
		schema:   schema,
		drop:     ui.NewSignal(false),
		showSame: ui.NewSignal(false),
		applying: ui.NewSignal(false),
	}
}

// stateLabel names how a table of the model stands in what it is compared
// with.
func stateLabel(s datamodel.State) string {
	switch s {
	case datamodel.OnlyInA:
		return "missing"
	case datamodel.OnlyInB:
		return "not in the model"
	case datamodel.Changed:
		return "differs"
	}
	return "same"
}

func (t *Tab) comparisonView(r *comparison) {
	muted := widgets.MutedColor()
	counts := r.counts
	ui.Column().Style(style.Grow(1)).Children(func() {
		widgets.Bar("Comparison", func() {
			widgets.BarTitle(func() {
				ui.Text("Compared with "+r.label).Style(style.FontWeight(style.Bold), style.SingleLine(true), style.Shrink(1))
				if r.conn != nil {
					widgets.EnvBadgeForSafety(host.ConnConfig(t.h, r.conn))
				}
				ui.Textf("%d missing · %d differ · %d not in the model · %d the same",
					counts[datamodel.OnlyInA], counts[datamodel.Changed], counts[datamodel.OnlyInB], counts[datamodel.Same]).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(muted), style.SingleLine(true))
			})
			ui.Spacer()
			ui.Checkbox(r.showSame, "Show the same")
			if r.conn != nil {
				widgets.OnClick(
					widgets.ToolButton(widgets.IconRefresh, "Compare Again", "Read the schema again"),
					func() string { return widgets.When(r.applying.Get(), "The changes are being applied") },
					func() { t.recompare() },
				)
			}
			widgets.OnClick(
				widgets.ToolButton(widgets.IconX, "Close", "Back to the model's tables"),
				func() string { return widgets.When(r.applying.Get(), "The migration is running") },
				func() { t.result.Set(nil) },
			)
		})
		ui.ScrollView().Style(widgets.FlexFill, style.Overflow(style.ScrollBoth)).Children(func() {
			ui.Column().Style(style.Padding(widgets.Pad(widgets.SpaceMD, widgets.SpaceLG)), style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
				ui.DynamicOn(r.showSame.Get, func(showSame bool) {
					shown := 0
					for i, d := range r.diffs {
						if d.State == datamodel.Same && !showSame {
							continue
						}
						shown++
						ui.Column().Key(fmt.Sprint("diff-", i)).Style(style.Gap(widgets.Space(widgets.SpaceXS))).Children(func() {
							ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
								ui.Text(d.Name).Style(style.FontWeight(style.Bold), style.Font(widgets.MonoFont))
								var colorAttr style.Attr
								switch d.State {
								case datamodel.OnlyInA:
									colorAttr = style.TextColor(style.Palette.Success)
								case datamodel.OnlyInB:
									colorAttr = style.TextColor(style.Palette.Danger)
								case datamodel.Changed:
									colorAttr = style.TextColor(style.Palette.Warning)
								default:
									colorAttr = style.TextColor(muted)
								}
								ui.Text(stateLabel(d.State)).Style(widgets.FontSize(widgets.TextSmall), colorAttr)
							})
							for _, ch := range d.Changes {
								ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceMD)), style.Padding(widgets.Pad(0, widgets.SpaceMD))).Children(func() {
									ui.Text(strings.TrimSpace(ch.What+" "+ch.Name)).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.Width(260), style.NoShrink(true), style.SingleLine(true))
									side := func(s, none string) {
										if s == "" {
											ui.Text(none).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(muted), style.Width(320), style.NoShrink(true), style.SingleLine(true))
										} else {
											ui.Text(s).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.Width(320), style.NoShrink(true), style.SingleLine(true)).TooltipTruncated()
										}
									}
									side(ch.A, "not in the model")
									side(ch.B, "missing")
								})
							}
						})
					}
					if shown == 0 {
						ui.Text("No table differs.").Style(style.TextColor(muted))
					}
				})
			})
		})
		t.migrationBar(r)
	})
}

// migrationBar offers the migration making what the model is compared
// with like it: to run on the database, or as a script.
func (t *Tab) migrationBar(r *comparison) {
	differs := slices.ContainsFunc(r.diffs, func(d datamodel.TableDiff) bool { return d.State != datamodel.Same })
	ui.Row().Style(style.Padding(widgets.PadBarY, widgets.PadBarX), style.Gap(widgets.Space(widgets.SpaceMD)), style.Align(style.Center), style.NoShrink(true), style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0)).Children(func() {
		ui.Checkbox(r.drop, "Drop what the model lacks")
		ui.Text("Otherwise kept: a column renamed reads as one dropped and one added.").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Shrink(1))
		ui.Spacer()
		widgets.DelayedSpinner(r.applying, "Running migration", 14)
		ui.Show(func() bool { return r.applying.Get() && r.cancel != nil }, func() {
			widgets.Appear(ui.Button("Cancel").Key("cancel")).OnClick(func() {
				if r.cancel != nil {
					r.cancel()
				}
			})
		})
		if r.conn == nil {
			widgets.OnClickTip(
				ui.Button("Copy Migration Script"),
				"The statements making the other model's schema like this one",
				widgets.When(!differs, "The two schemas are the same"),
				func() {
					if text, ok := t.migrationText(); ok {
						t.h.WriteClipboard(text)
						t.h.Toast("The migration script is copied.", "", nil)
					}
				},
			)
			return
		}
		whyNot := func() string { return whyNoMigration(differs, r.applying.Get(), false) }
		widgets.OnClickTip(
			ui.Button("Open as Script"),
			"Open the migration in a new editor",
			whyNot,
			func() {
				if text, ok := t.migrationText(); ok {
					t.h.NewQueryTab(r.conn, r.database, text)
				}
			},
		)
		why := func() string {
			t.h.TrackConn(r.conn)
			return whyNoMigration(differs, r.applying.Get(), r.conn.Config.ReadOnly)
		}
		tip := func() string {
			t.h.TrackConn(r.conn)
			return "Run the migration on " + r.conn.Config.Name + ", once you have reviewed it"
		}
		widgets.OnClickTip(
			ui.PrimaryButton("Apply…"),
			tip,
			why,
			func() { t.applyMigration() },
		)
	})
}

// migration is the change making what the model is compared with like
// it, with what it leaves out.
func (t *Tab) migration() (db.SchemaChange, []string, bool) {
	r := t.result.Peek()
	ch, notes, err := datamodel.Migration(t.m, r.other, r.schema, r.drop.Peek())
	if err != nil {
		t.h.ShowReport(widgets.ErrorReportOf("Could not write the migration", err))
		return db.SchemaChange{}, nil, false
	}
	if len(ch.Steps) == 0 {
		t.h.Toast("Nothing to change: "+strings.Join(notes, " "), "", nil)
		return db.SchemaChange{}, nil, false
	}
	return ch, notes, true
}

func (t *Tab) migrationText() (string, bool) {
	ch, notes, ok := t.migration()
	if !ok {
		return "", false
	}
	var b strings.Builder
	b.WriteString(sqltext.LineComment(fmt.Sprintf("Makes %s like the data model %q.", t.result.Peek().label, t.m.Name)) + "\n")
	for _, n := range notes {
		b.WriteString(sqltext.LineComment(n) + "\n")
	}
	b.WriteString("\n" + ch.Text() + "\n")
	return b.String(), true
}

func (t *Tab) applyMigration() {
	r := t.result.Peek()
	if r == nil || r.conn == nil {
		return
	}
	ch, notes, ok := t.migration()
	if !ok {
		return
	}
	always := "Review the statements before they run."
	if len(notes) > 0 {
		always += " " + strings.Join(notes, " ")
	}
	var started time.Time
	aborted := false
	host.ApplyChange(t.h, r.conn, r.database, "Make "+r.schema+" like the model?", ch, always,
		func(cancel func()) {
			if t.closed || t.result.Peek() != r {
				aborted = true
				cancel()
				return
			}
			r.cancel, started = cancel, time.Now()
			r.applying.Set(true)
		},
		func(err error) {
			r.cancel = nil
			r.applying.Set(false)
			if aborted || t.closed {
				return
			}
			r.conn.ForgetCatalog()
			// Without the error, which starts with the failing statement.
			title := "Migration applied"
			if err != nil {
				title = "Migration failed"
			}
			t.notify(started, title, r.conn.Config.Name, "")
			if err != nil {
				t.h.ShowReport(widgets.ErrorReportOf("The migration failed", err))
			}
			if t.result.Peek() == r {
				t.recompare()
			}
		})
}

// notify tells of the end of work on the database of conn begun at
// started, with the first line of errText, never SQL.
func (t *Tab) notify(started time.Time, title, conn, errText string) {
	body := host.NoticeBody(t.title.Peek(), conn, started, "", errText)
	t.h.Notify(host.Notice{Started: started, Title: title, Body: body, Tab: t})
}

// recompare reads the database compared with again, and compares anew.
func (t *Tab) recompare() {
	r := t.result.Peek()
	if t.closed || r == nil || r.conn == nil {
		return
	}
	r.applying.Set(true)
	t.readSchema(r.conn, r.database, r.schema, func(next *comparison, err error) {
		r.applying.Set(false)
		if t.closed || t.result.Peek() != r {
			return // closed, or compared with another since
		}
		if err != nil {
			t.err.Set(err.Error())
			return
		}
		next.drop.Set(r.drop.Peek())
		next.showSame.Set(r.showSame.Peek())
		t.result.Set(next)
	})
}
