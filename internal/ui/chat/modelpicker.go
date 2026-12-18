package chat

import (
	"cmp"
	"slices"
	"strings"

	agent "github.com/saanuregh/agent-cli-connector/bindings/go"

	"dgopher/internal/keymap"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// pickerHeight is the most the model picker's list takes, which scrolls
// past it: pi lists hundreds of models.
const pickerHeight = 360

// modelPicker is the model picker's state: whether it shows, what is
// typed in its search, and the model the keys are on.
type modelPicker struct {
	open  *ui.Signal[bool]
	query *ui.Signal[string]
	hi    *ui.Signal[int]
	// moved bumps when the keys move hi so the highlighted row scrolls into view.
	moved *ui.Signal[uint64]
}

func newModelPicker() modelPicker {
	return modelPicker{
		open:  ui.NewSignal(false),
		query: ui.NewSignal(""),
		hi:    ui.NewSignal(0),
		moved: ui.NewSignal[uint64](0),
	}
}

// pickEntry is a model the picker offers: id "" for the agent's default.
// header is non-empty on the first entry of a provider group.
type pickEntry struct {
	id, label, detail, group, header string
}

// pickEntries are the models matching the search, the default first,
// then by group, as the agent lists them.
func (t *Chat) pickEntries(l *modelList, query string) []pickEntry {
	def := pickEntry{label: "Default"}
	if d := l.modelOf(""); d != nil {
		if name := cmp.Or(d.DisplayName, d.ID); !strings.HasPrefix(name, "Default") {
			def.detail = name
		}
	}
	all := []pickEntry{def}
	var groups []string
	for _, md := range l.models {
		if md.Provider != "" && !slices.Contains(groups, md.Provider) {
			groups = append(groups, md.Provider)
		}
	}
	add := func(md agent.Model, group string) {
		if md.IsDefault {
			return // Default's, above
		}
		all = append(all, pickEntry{id: md.ID, label: cmp.Or(md.DisplayName, md.ID), detail: md.ID, group: group})
	}
	if len(groups) < 2 {
		for _, md := range l.models {
			add(md, "")
		}
	} else {
		for _, g := range groups {
			for _, md := range l.models {
				if md.Provider == g {
					add(md, g)
				}
			}
		}
	}
	if words := strings.Fields(strings.ToLower(query)); len(words) > 0 {
		// Every word typed, anywhere in its name, ID or group.
		all = slices.DeleteFunc(all, func(e pickEntry) bool {
			hay := strings.ToLower(e.label + " " + e.id + " " + e.group + " " + e.detail)
			return slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(hay, w) })
		})
	}
	group := ""
	for i := range all {
		if all[i].group != group {
			group = all[i].group
			all[i].header = group
		}
	}
	return all
}

// modelPickerView is the model button, and, open, the picker above it:
// a search field and the models, which the arrows walk and ↵ chooses.
func (t *Chat) modelPickerView(button ui.Element) {
	c := ui.Current()
	p := &t.picker
	button.OnClick(func() {
		next := !p.open.Peek()
		p.open.Set(next)
		p.query.Set("")
		p.hi.Set(0)
		p.moved.Set(p.moved.Peek() + 1)
		if next {
			t.models()
		}
	})
	ui.Popover(button, p.open, func(panel ui.Element) {
		panel.Role(ui.RoleMenu).Label("Models").Style(
			s.Width(340), s.Padding(widgets.Pad(widgets.SpaceSM)), s.Gap(widgets.Space(widgets.SpaceXS)),
			s.Radius(func() float32 { return c.Theme().Radius + 2 }),
		)
		entries := ui.NewMemoFunc(func() []pickEntry {
			return t.pickEntries(t.listed(), p.query.Get())
		}, slices.Equal)
		ui.Watch(func() int { return len(entries.Get()) }, func(n, _ int) {
			if hi := p.hi.Peek(); hi >= n {
				p.hi.Set(max(0, n-1))
			}
		})
		move := func(step int) {
			n := len(entries.Peek())
			if n <= 0 {
				return
			}
			p.hi.Set(max(0, min(p.hi.Peek()+step, n-1)))
			p.moved.Set(p.moved.Peek() + 1)
		}
		search := ui.TextInput(p.query).Placeholder("Search models").OnChange(func() {
			p.hi.Set(0)
			p.moved.Set(p.moved.Peek() + 1)
		}).OnSubmit(func() {
			list := entries.Peek()
			if hi := p.hi.Peek(); hi >= 0 && hi < len(list) {
				t.pick(list[hi])
			}
		}).Label("Search models").AutoFocus().Style(s.Width(s.Fill))
		search.OnShortcut(0, ui.KeyDown, func() { move(1) })
		search.OnShortcut(0, ui.KeyUp, func() { move(-1) })
		keymap.InterceptPending(search)
		ui.ScrollView().Style(s.MaxHeight(pickerHeight), s.Width(s.Fill)).Children(func() {
			ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceXXS))).Children(func() {
				ui.For(entries, func(e pickEntry) string { return e.id }, func(e pickEntry) {
					if e.header != "" {
						ui.Text(e.header).Style(widgets.FontSize(widgets.TextMeta), s.FontWeight(s.Bold), s.TextColor(widgets.MutedColor()), s.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceSM, widgets.SpaceXXS)))
					}
					t.pickRow(e, entries)
				})
				ui.Show(func() bool { return t.listed().loading }, func() {
					ui.Text("Listing the models…").Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.Padding(widgets.Pad(widgets.SpaceSM)))
				})
				ui.Show(func() bool { l := t.listed(); return !l.loading && l.err != "" }, func() {
					widgets.FormError(func() string { return "Not listed: " + widgets.OneLine(t.listed().err, 120) }).
						Style(s.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceSM))).
						Tooltip(func() string { return t.listed().err })
					ui.Button("Try Again").OnClick(func() {
						forgetModels(t.provider.Peek())
						t.models()
					})
				})
				ui.Show(func() bool { l := t.listed(); return !l.loading && l.err == "" && len(entries.Get()) == 0 }, func() {
					ui.Text("No model matches.").Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.Padding(widgets.Pad(widgets.SpaceSM)))
				})
			})
		})
	}, ui.Placement{Side: ui.SideTop, Align: s.Start, Offset: 6})
}

// pickRow is a model of the picker: its name, its ID, and a check on the
// one in use.
func (t *Chat) pickRow(e pickEntry, entries *ui.Memo[[]pickEntry]) {
	p := &t.picker
	isHi := func() bool {
		list := entries.Get()
		hi := p.hi.Get()
		return hi >= 0 && hi < len(list) && list[hi].id == e.id
	}
	row := widgets.RowButton(e.label, isHi)
	ui.Watch(p.moved.Get, func(_, _ uint64) {
		if ui.Untrack(isHi) {
			row.ScrollIntoView(ui.ScrollIntoViewOptions{NearestContainer: true})
		}
	})
	row.Children(func() {
		ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Grow(1), s.Align(s.Center)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0)).Children(func() {
				ui.Text(e.label).Style(widgets.FontSize(widgets.TextBody), s.SingleLine(true))
				if e.detail != "" && e.detail != e.label {
					ui.Text(e.detail).Style(widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()), s.SingleLine(true))
				}
			})
			ui.Show(func() bool { return e.id == t.modelID.Get() }, func() {
				ui.Icon(widgets.IconCheck).Style(s.FontSize(widgets.IconSmall), s.TextColor(s.Palette.Accent))
			})
		})
	})
	row.OnClick(func() {
		t.pick(e)
	})
}

// pick chooses a model of the picker, and closes it.
func (t *Chat) pick(e pickEntry) {
	t.picker.open.Set(false)
	t.chooseModel(e.id, t.effort.Peek())
	t.Focus()
}
