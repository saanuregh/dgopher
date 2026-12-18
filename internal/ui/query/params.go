package query

import (
	"strings"
	"time"

	"dgopher/internal/params"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// keptParamsVer notifies mounted parameter bars when a parameter value is saved.
var keptParamsVer = ui.NewSignal[uint64](0)

func bumpKeptParams() { keptParamsVer.Set(keptParamsVer.Peek() + 1) }

// paramForm asks the values of a run's parameters.
type paramForm struct {
	open    *ui.Signal[bool]
	fields  []paramField
	run     func(values map[string]params.Input)
	dismiss widgets.DismissGuard
}

type paramField struct {
	key   string
	value *ui.Signal[string]
	kind  *ui.Signal[int] // in params.Kinds
}

func (f *paramForm) snapshot() []params.Input {
	out := make([]params.Input, len(f.fields))
	for i, fl := range f.fields {
		out[i] = params.Input{Value: fl.value.Peek(), Kind: params.Kinds[fl.kind.Peek()]}
	}
	return out
}

func (f *paramForm) submit() {
	values := map[string]params.Input{}
	for _, fl := range f.fields {
		values[fl.key] = params.Input{Value: fl.value.Peek(), Kind: params.Kinds[fl.kind.Peek()]}
	}
	f.dismiss.AllowClose()
	f.open.Set(false)
	f.run(values)
}

func paramsView(f *paramForm) {
	widgets.Modal(f.open, widgets.DialogMedium, func() {
		ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle("Parameters")
			ui.Text(":name values are sent apart from the SQL, as text, numbers or NULL; ${name} values are written into it. They are kept for this connection's editors: change them in the Parameters bar.").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
			ui.Form(func() {
				for i := range f.fields {
					fl := &f.fields[i]
					ui.Field(fl.key, func() {
						ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
							in := ui.TextInput(fl.value).OnSubmit(f.submit)
							in.Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody), style.Grow(1)).Label(fl.key)
							if i == 0 {
								in.AutoFocus()
							}
							if !strings.HasPrefix(fl.key, "${") {
								ui.Segmented(fl.kind, "Auto", "Text", "Number", "NULL").Label("Send as")
							}
						})
					}).Description(func() string { return paramKind(fl) })
				}
			})
			widgets.DialogFooter(f.open, "Run", f.submit)
		})
	})
	f.dismiss.Keep(f.open, func() any { return f.snapshot() }, nil)
}

func paramKind(fl *paramField) string {
	if strings.HasPrefix(fl.key, "${") {
		return "written into the SQL as typed"
	}
	if fl.kind.Get() == 0 {
		return "Auto: NULL for null; on PostgreSQL text the server converts; elsewhere a number when it reads as one"
	}
	return ""
}

// DialogsView mounts the query tab's open dialogs.
func DialogsView(a Host) {
	d := a.QueryDialogs()
	mountSlot(&d.params, func(f *paramForm) *ui.Signal[bool] { return f.open }, paramsView)
	mountSlot(&d.outline, func(o *outlineDialog) *ui.Signal[bool] { return o.open }, outlineView)
	mountSlot(&d.usages, func(u *usagesDialog) *ui.Signal[bool] { return u.open }, func(u *usagesDialog) { usagesView(a, u) })
	mountSlot(&d.rename, func(r *renameForm) *ui.Signal[bool] { return r.open }, renameView)
}

// textParams are the parameters of the editor's whole text, found again
// as it changes.
func (q *Tab) textParams() []string {
	if q.Editor.Text() != q.paramKeysText {
		var stmts []string
		for _, s := range sqltext.SplitWith(q.Editor.Text(), q.Editor.Dialect, SplitOptions(q.a.Settings())) {
			stmts = append(stmts, s.Text)
		}
		q.paramKeysText, q.paramKeys = q.Editor.Text(), params.Keys(stmts, q.Editor.Dialect)
	}
	return q.paramKeys
}

// paramsBarState is the parameters bar's state: the values kept for
// the connection, as last read, and those typed over them.
type paramsBarState struct {
	conn    string // the connection's ID the values are of
	version int64  // dataview.ParamsVersion as kept was read
	kept    map[string]params.Input
	edits   map[string]*paramEdit
	typedAt time.Time
}

// paramEdit is a value of the bar: as typed, as last seen typed, and as
// kept when typing began over it.
type paramEdit struct {
	now, seen, base params.Input
	val             *ui.Signal[string]
	kind            *ui.Signal[string]
}

func newParamEdit(base params.Input) *paramEdit {
	return &paramEdit{
		now:  base,
		seen: base,
		base: base,
		val:  ui.NewSignal(base.Value),
		kind: ui.NewSignal(base.Kind),
	}
}

func (e *paramEdit) reset(base params.Input) {
	e.now, e.seen, e.base = base, base, base
	e.val.Set(base.Value)
	e.kind.Set(base.Kind)
}

func (e *paramEdit) syncNow() params.Input {
	e.now = params.Input{Value: e.val.Peek(), Kind: e.kind.Peek()}
	return e.now
}

// paramKeepDelay is how long typing in the bar stops before what is
// typed is kept.
const paramKeepDelay = 500 * time.Millisecond

// paramsBar edits the values kept for the parameters of the editor's
// text, kept once typing stops: a run takes them without asking, and
// asks for one left empty. One kept from another editor shows.
func (q *Tab) paramsBar(keys []string) {
	c := ui.Current()
	b := &q.paramsBarState
	q.readKeptParams()
	if b.edits == nil {
		b.edits = map[string]*paramEdit{}
	}
	edits := make([]*paramEdit, len(keys))
	for i, k := range keys {
		base := b.keptOf(k)
		e := b.edits[k]
		if e == nil {
			e = newParamEdit(base)
			b.edits[k] = e
		}
		edits[i] = e
	}

	var cancelKeep func()
	stopKeep := func() {
		if cancelKeep != nil {
			cancelKeep()
			cancelKeep = nil
		}
	}
	ui.OnCleanup(stopKeep)

	scheduleKeep := func() {
		stopKeep()
		pending := false
		for _, e := range edits {
			now := e.syncNow()
			if now != e.seen {
				e.seen, b.typedAt = now, q.a.Now()
			}
			pending = pending || now != e.base
		}
		if !pending {
			return
		}
		wait := paramKeepDelay - q.a.Now().Sub(b.typedAt)
		if wait <= 0 {
			q.keepParamEdits()
			return
		}
		cancelKeep = c.After(wait, func() {
			cancelKeep = nil
			if !q.closed {
				q.keepParamEdits()
			}
		})
	}

	ui.Watch(keptParamsVer.Get, func(_, _ uint64) {
		q.readKeptParams()
		for i, k := range keys {
			base := b.keptOf(k)
			if edits[i].base != base {
				edits[i].reset(base)
			}
		}
	})

	ui.Row().Style(style.Padding(widgets.PadBarY, widgets.PadBarX), style.Gap(widgets.Space(widgets.SpaceMD)), style.Wrap(true), style.Align(style.Center), style.NoShrink(true), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Text("Parameters").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
		for i, k := range keys {
			k, e := k, edits[i]
			ui.Row().Key("param-"+k).Style(style.Gap(widgets.Space(widgets.SpaceXS)), style.Align(style.Center)).Children(func() {
				ui.Text(k).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
				ui.TextInput(e.val).Placeholder("asked when run").OnChange(scheduleKeep).Style(style.Width(140), style.Font(widgets.MonoFont)).Label("Value of " + k)
				if !strings.HasPrefix(k, "${") {
					ui.Select(e.kind, params.Kinds).Style(style.Width(90)).Label("Send " + k + " as").
						OnChange(scheduleKeep)
				}
				ui.Box().Style(style.Width(24), style.Height(24), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
					ui.Show(func() bool {
						return params.Input{Value: e.val.Get(), Kind: e.kind.Get()} != blankParam
					}, func() {
						widgets.IconButton(widgets.IconX, "Forget the value of "+k).OnClick(func() {
							e.val.Set(blankParam.Value)
							e.kind.Set(blankParam.Kind)
							scheduleKeep()
						})
					})
				})
			})
		}
	})
}

// blankParam is a parameter's value before one is given.
var blankParam = params.Input{Kind: params.Kinds[0]}

// readKeptParams reads the values kept for the connection again when
// they changed since, or the connection's ID did.
func (q *Tab) readKeptParams() {
	b := &q.paramsBarState
	if id := q.connID(); b.conn != id || b.version != dataview.ParamsVersion() {
		b.conn, b.version, b.kept = id, dataview.ParamsVersion(), dataview.ParamValues(q.Conn.Project, id)
	}
}

// keptOf is the value kept for a parameter, blank for none.
func (b *paramsBarState) keptOf(key string) params.Input {
	if in, ok := b.kept[key]; ok {
		return in
	}
	return blankParam
}

// keepParamEdits keeps what was typed in the parameters bar, unless the
// value it was typed over changed since, as in another editor while this
// one was not shown: the later value stays, and shows in the bar.
func (q *Tab) keepParamEdits() {
	b := &q.paramsBarState
	if len(b.edits) == 0 {
		return
	}
	q.readKeptParams()
	for k, e := range b.edits {
		now := e.syncNow()
		kept := b.keptOf(k)
		if now != e.base && kept == e.base {
			q.keepParam(b.conn, k, now)
			e.base = now
		} else if kept != e.base {
			e.reset(kept)
		}
	}
}
