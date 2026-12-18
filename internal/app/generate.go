package app

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/schemadoc"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// What the generate dialog writes.
const (
	generateScript = iota
	generateDocs
)

// Formats of the documentation.
const (
	docsHTML = iota
	docsMarkdown
)

// generateState is the dialog writing the script creating a schema's
// objects, or documentation of them, from those the user chooses.
type generateState struct {
	open             *ui.Signal[bool]
	conn             *connection.Conn
	database, schema string

	output, format *ui.Signal[int]
	choices        []generateChoice
	choicesVer     *ui.Signal[uint64]
	filter         *ui.Signal[string]
	loading        *ui.Signal[bool]
	err            *ui.Signal[string]

	running     *ui.Signal[bool]
	done, total atomic.Int64
	progVer     *ui.Signal[uint64]
	cancel      context.CancelFunc
	dismiss     widgets.DismissGuard
}

func (g *generateState) keepAlive() bool { return g.running.Get() }

// inputs are what the user chose in the dialog (DismissGuard): what to
// write, how, and which objects.
func (g *generateState) inputs() any {
	chosen := make([]bool, len(g.choices))
	for i, ch := range g.choices {
		chosen[i] = ch.chosen.Peek()
	}
	return struct {
		output, format int
		chosen         []bool
	}{g.output.Peek(), g.format.Peek(), chosen}
}

// generateChoice is an object the user may choose to write.
type generateChoice struct {
	object *db.Object
	item   *db.Item
	chosen *ui.Signal[bool]
}

func (ch generateChoice) label() string {
	if ch.object != nil {
		return ch.object.Name
	}
	return ch.item.Label()
}

func (ch generateChoice) kind() string {
	if ch.object != nil {
		return string(ch.object.Kind)
	}
	return string(ch.item.Kind)
}

// openGenerate opens the dialog on a schema's objects, every one chosen.
func (a *App) openGenerate(cn *connection.Conn, database, schema string, output int) {
	g := &generateState{
		open:       ui.NewSignal(true),
		conn:       cn,
		database:   database,
		schema:     schema,
		output:     ui.NewSignal(output),
		format:     ui.NewSignal(docsHTML),
		choicesVer: ui.NewSignal[uint64](0),
		filter:     ui.NewSignal(""),
		loading:    ui.NewSignal(true),
		err:        ui.NewSignal(""),
		running:    ui.NewSignal(false),
		progVer:    ui.NewSignal[uint64](0),
	}
	a.dialogSlots.generating.Set(g)
	poolOf := cn.PoolFor(database)
	host.BackgroundResetOnPanic(a, func() { g.loading.Set(false) }, func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		d, err := poolOf(ctx)
		var objs []db.Object
		var items []db.Item
		if err == nil {
			objs, err = d.Dialect.Objects(ctx, d.Catalog(), schema)
		}
		if err == nil {
			items, err = d.Dialect.Items(ctx, d.Catalog(), schema)
		}
		return func() {
			untouched := !g.dismiss.Edited(g.inputs())
			defer func() {
				if untouched {
					g.dismiss.Used() // the objects read are the dialog's, not the user's
				}
			}()
			g.loading.Set(false)
			if err != nil {
				g.err.Set(err.Error())
				return
			}
			for i := range objs {
				g.choices = append(g.choices, generateChoice{object: &objs[i], chosen: ui.NewSignal(true)})
			}
			for i := range items {
				g.choices = append(g.choices, generateChoice{item: &items[i], chosen: ui.NewSignal(true)})
			}
			g.choicesVer.Set(g.choicesVer.Peek() + 1)
		}
	})
}

// shown is the choices the filter keeps.
func (g *generateState) shown() []int {
	g.choicesVer.Get()
	f := strings.ToLower(strings.TrimSpace(g.filter.Get()))
	var out []int
	for i, ch := range g.choices {
		if f == "" || strings.Contains(strings.ToLower(ch.label()), f) || strings.Contains(ch.kind(), f) {
			out = append(out, i)
		}
	}
	return out
}

func (g *generateState) chosenCount() int {
	g.choicesVer.Get()
	n := 0
	for _, ch := range g.choices {
		if ch.chosen.Get() {
			n++
		}
	}
	return n
}

// title names what is written: the schema, its database, its
// connection.
func (g *generateState) title() string {
	name := g.schema
	if g.database != "" {
		name = g.database + "." + g.schema
	}
	return name + " · " + g.conn.Config.Name
}

// generate reads the chosen objects and writes what the dialog says: the
// script into a new editor, documentation into a file the user names.
func (a *App) generate(g *generateState) {
	var objs []db.Object
	var items []db.Item
	for _, ch := range g.choices {
		switch {
		case !ch.chosen.Peek():
		case ch.object != nil:
			objs = append(objs, *ch.object)
		default:
			items = append(items, *ch.item)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	g.running.Set(true)
	g.cancel = cancel
	g.err.Set("")
	g.dismiss.Used()
	g.done.Store(0)
	g.total.Store(int64(len(objs) + len(items)))
	poolOf, output, format, title := g.conn.PoolFor(g.database), g.output.Peek(), g.format.Peek(), g.title()
	job := "Reading " + title + " for its script: stopping it changes nothing, and writes no script."
	if output == generateDocs {
		job = "Reading " + title + " for its documentation: stopping it changes nothing, and writes no documentation."
	}
	stopped := func() {
		g.running.Set(false)
		g.err.Set("It stopped on an internal error.")
	}
	begun := time.Now()
	host.RunJob(a, g.conn, job, cancel, stopped, func() func() {
		defer cancel()
		d, err := poolOf(ctx)
		var s *schemadoc.Schema
		if err == nil {
			s, err = schemadoc.Read(ctx, d, objs, items, output == generateDocs, func(done, _ int) { g.done.Store(int64(done)) })
		}
		var text string
		if err == nil {
			switch {
			case output == generateScript:
				text = schemadoc.Script(s)
			case format == docsMarkdown:
				text = schemadoc.Markdown(s, title)
			default:
				text, err = schemadoc.HTML(s, title)
			}
		}
		canceled := ctx.Err() != nil
		return func() {
			g.running.Set(false)
			switch {
			case a.dialogSlots.generating.Peek() != g || canceled:
				return // closed or canceled
			case err != nil:
				g.err.Set(err.Error())
				a.Notify(host.Notice{Started: begun, Title: "Generating failed", Body: title + "\n" + host.NoticeError(err.Error())})
			case output == generateScript:
				g.dismiss.AllowClose()
				g.open.Set(false)
				a.NewQueryTab(g.conn, g.database, text)
				a.Notify(host.Notice{Started: begun, Title: "Script generated", Body: title})
			default:
				g.dismiss.AllowClose()
				g.open.Set(false)
				// The save dialog waits for the user.
				a.Notify(host.Notice{Started: begun, Title: "Documentation ready to save", Body: title})
				a.saveDocs(g.schema, format, text)
			}
		}
	})
}

// saveDocs writes documentation to a file the user names.
func (a *App) saveDocs(schema string, format int, text string) {
	ext := ".html"
	if format == docsMarkdown {
		ext = ".md"
	}
	host.FileDialog(a).SaveFile(mygo.SaveDialogOptions{Title: "Save the Documentation", DefaultPath: schema + ext}, 0o644, []byte(text), func(path string, err error) {
		if err != nil {
			a.ShowReport(widgets.ErrorReportOf("Could not save the documentation", err))
			return
		}
		a.Toast("Saved the documentation to "+filepath.Base(path), "", nil)
	})
}

func (g *generateState) view(a *App) *ui.Signal[bool] {
	c := ui.Current()
	var stopProg func()
	stopTimer := func() {
		if stopProg != nil {
			stopProg()
			stopProg = nil
		}
	}
	var tick func()
	tick = func() {
		if !g.running.Peek() {
			stopProg = nil
			return
		}
		g.progVer.Set(g.progVer.Peek() + 1)
		stopProg = c.After(200*time.Millisecond, tick)
	}
	ui.Watch(g.running.Get, func(on, _ bool) {
		stopTimer()
		if on {
			stopProg = c.After(200*time.Millisecond, tick)
		}
	})
	ui.OnCleanup(stopTimer)

	widgets.Modal(g.open, widgets.DialogMedium, func() {
		ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle("Generate from " + g.title()).Style(style.SingleLine(true))
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
				ui.Segmented(g.output, "SQL Script", "Documentation").Label("Output")
				ui.Show(func() bool { return g.output.Get() == generateDocs }, func() {
					ui.Segmented(g.format, "HTML", "Markdown").Label("Format")
				})
			})
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
				widgets.SearchBox(g.filter, "Filter objects", 0).Style(style.Grow(1))
				whyRunning := func() string { return widgets.When(g.running.Get(), "The script is being written") }
				widgets.OnClick(ui.Button("All"), whyRunning, func() {
					for _, i := range ui.Untrack(g.shown) {
						g.choices[i].chosen.Set(true)
					}
				})
				widgets.OnClick(ui.Button("None"), whyRunning, func() {
					for _, i := range ui.Untrack(g.shown) {
						g.choices[i].chosen.Set(false)
					}
				})
			})
			ui.ScrollView().Style(style.Height(320), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Radius(widgets.RadiusMedium)).Children(func() {
				ui.Column().Style(style.Padding(widgets.Pad(widgets.SpaceXS))).Children(func() {
					ui.For(g.shown, func(i int) int { return i }, func(i int) {
						ch := &g.choices[i]
						ui.Row().Key(fmt.Sprint("choice-", i)).Style(style.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceSM)), style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
							ui.Checkbox(ch.chosen, ch.label()).Disabled(g.running).Style(style.Grow(1), style.Shrink(1))
							ui.Text(ch.kind()).Style(widgets.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()))
						})
					})
					ui.Show(func() bool { return !g.loading.Get() && len(g.shown()) == 0 }, func() {
						ui.Text("No objects.").Style(style.TextColor(widgets.MutedColor()), style.Padding(widgets.Pad(widgets.SpaceMD)))
					})
				})
			})
			ui.Text(func() string {
				if g.running.Get() {
					g.progVer.Get()
					return fmt.Sprintf("Reading %d of %d objects…", g.done.Load(), g.total.Load())
				}
				return fmt.Sprintf("%d of %d objects chosen", g.chosenCount(), len(g.choices))
			}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
			ui.DynamicOn(g.err.Get, func(msg string) {
				if msg != "" {
					widgets.FormError(msg).Selectable()
				}
			})
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
				ui.Spacer()
				ui.Button("Cancel").OnClick(func() {
					if g.running.Peek() {
						if g.cancel != nil {
							g.cancel()
						}
					} else {
						g.open.Set(false)
					}
				})
				actionLabel := func() string {
					if g.output.Get() == generateDocs {
						return "Save…"
					}
					return "Open in Editor"
				}
				widgets.OnConfirmUnless(widgets.MorphPrimaryButton(actionLabel), func() string {
					return cmp.Or(
						widgets.When(g.running.Get(), "The script is being written"),
						widgets.When(g.loading.Get(), "The schema is being read"),
						widgets.When(g.chosenCount() == 0, "Choose a table first"),
					)
				}, func() { a.generate(g) })
			})
		})
	})
	g.dismiss.Keep(g.open, g.inputs, g.running.Peek)
	return g.open
}

func (g *generateState) onClose(*App) {
	if g.cancel != nil {
		g.cancel()
	}
}
