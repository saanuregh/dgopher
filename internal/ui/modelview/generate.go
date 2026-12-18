package modelview

import (
	"fmt"
	"slices"
	"strings"

	"dgopher/internal/connection"
	"dgopher/internal/datamodel"
	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// generateForm asks for what engine and schema a model's DDL is written.
type generateForm struct {
	open    *ui.Signal[bool]
	engines []string // the labels of the engines a model may be written for
	engine  *ui.Signal[string]
	schema  *ui.Signal[string]
	conn    *ui.Signal[string] // the connection whose editor the script opens in

	// The script, written again once the engine or schema changes.
	wrote string // the engine and schema it was written for
	text  string
	notes bool

	dismiss widgets.DismissGuard
}

type generatedScript struct {
	to    db.Engine
	text  string
	notes bool
}

// previewBytes is how much of a script the dialog shows.
const previewBytes = 64 << 10

// engines are the engines a model is written for, in the order the app
// offers them.
func engines() []db.Engine {
	var out []db.Engine
	for _, e := range db.Engines() {
		if datamodel.Engine(e) {
			out = append(out, e)
		}
	}
	return out
}

func newGenerateForm(t *Tab) *generateForm {
	all := engines()
	labels := make([]string, len(all))
	for i, e := range all {
		labels[i] = e.Label()
	}
	schema := ""
	if s := t.m.Source; s != nil {
		schema = s.Schema
	}
	to := all[max(slices.Index(labels, t.m.Engine.Label()), 0)]
	conn := ""
	if conns := t.conns(to); len(conns) > 0 {
		conn = conns[0].Config.Name
	}
	return &generateForm{
		open:    ui.NewSignal(true),
		engines: labels,
		engine:  ui.NewSignal(t.m.Engine.Label()),
		schema:  ui.NewSignal(schema),
		conn:    ui.NewSignal(conn),
	}
}

// target is the engine chosen.
func (f *generateForm) target() db.Engine {
	all := engines()
	return all[max(slices.Index(f.engines, f.engine.Get()), 0)]
}

func (t *Tab) generateView(f *generateForm) {
	script := ui.NewMemo(func() generatedScript {
		to := f.target()
		schema := strings.TrimSpace(f.schema.Get())
		rev := t.rev.Get()
		if key := fmt.Sprint(to, "\x00", schema, "\x00", rev); key != f.wrote {
			ch, notes := datamodel.Script(t.m, to, schema)
			f.wrote, f.text, f.notes = key, datamodel.ScriptText(t.m, to, ch, notes), len(notes) > 0
		}
		return generatedScript{to: to, text: f.text, notes: f.notes}
	})
	ui.Watch(f.target, func(to, _ db.Engine) {
		conns := t.conns(to)
		names := lists.Map(conns, func(cn *connection.Conn) string { return cn.Config.Name })
		if !slices.Contains(names, f.conn.Peek()) && len(names) > 0 {
			f.conn.Set(names[0])
		}
	})
	closeForm := func() {
		f.dismiss.AllowClose()
		f.open.Set(false)
	}
	widgets.Modal(f.open, widgets.DialogLarge, func() {
		muted := widgets.MutedColor()
		ui.Column().Style(
			widgets.FlexFill,
			style.Height(widgets.ModalMaxHeight(560)),
			style.Gap(widgets.Space(widgets.SpaceMD)),
		).Children(func() {
			widgets.DialogTitle("Generate DDL")
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
				ui.Field("Engine", func() {
					ui.Select(f.engine, f.engines).Label("Engine").Style(style.Width(180)).AutoFocus()
				})
				ui.Field("Schema", func() {
					ui.TextInput(f.schema).Placeholder("none: the editor's own").Style(style.Font(widgets.MonoFont), style.Width(220)).Label("Schema")
				}).Description("The tables are made in it, and their keys point into it.")
			})
			ui.Show(func() bool { return script.Get().notes }, func() {
				ui.Text(func() string {
					return "The script leaves out what " + script.Get().to.Label() + " cannot have of the model; its first lines say what."
				}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(muted))
			})
			widgets.ScrollPane(func() {
				ui.Text(func() string {
					return widgets.TextStart(script.Get().text, previewBytes)
				}).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.Padding(widgets.Pad(widgets.SpaceSM))).Selectable()
			}).Style(style.Background(widgets.EditorBgColor()), style.Radius(widgets.RadiusSmall))
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
				connsMemo := ui.NewMemoFunc(func() []*connection.Conn {
					return t.conns(f.target())
				}, slices.Equal)
				namesMemo := ui.NewMemoFunc(func() []string {
					return lists.Map(connsMemo.Get(), func(cn *connection.Conn) string {
						t.h.TrackConn(cn)
						return cn.Config.Name
					})
				}, slices.Equal)
				ui.Show(func() bool { return len(connsMemo.Get()) > 0 }, func() {
					ui.Text("Open in an editor of").Style(widgets.FontSize(widgets.TextBody), style.TextColor(muted))
					ui.Select(f.conn, namesMemo).Label("Connection").Style(style.Width(200))
				})
				ui.Spacer()
				ui.Button("Cancel").OnClick(closeForm)
				ui.Button("Copy").OnClick(func() {
					t.h.WriteClipboard(ui.Untrack(script.Get).text)
					t.h.Toast("The script is copied.", "", nil)
					closeForm()
				})
				ui.Show(func() bool { return len(connsMemo.Get()) > 0 }, func() {
					widgets.OnConfirm(ui.PrimaryButton("Open in Editor"), func() {
						conns := ui.Untrack(connsMemo.Get)
						names := ui.Untrack(namesMemo.Get)
						if i := slices.Index(names, f.conn.Peek()); i >= 0 {
							cn := conns[i]
							t.h.NewQueryTab(cn, cn.Config.Database, ui.Untrack(script.Get).text)
							closeForm()
						}
					})
				})
			})
		})
	})
	f.dismiss.Keep(f.open, func() any { return [3]string{f.engine.Peek(), f.schema.Peek(), f.conn.Peek()} }, nil)
	ui.Watch(f.open.Get, func(open, _ bool) {
		if !open && t.generating.Peek() == f {
			t.generating.Set(nil)
		}
	})
}
