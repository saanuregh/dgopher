package app

import (
	"strings"

	"dgopher/internal/keymap"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// shortcutsDialog is the list of keys, with find to filter it.
type shortcutsDialog struct {
	open *ui.Signal[bool]
	find *ui.Signal[string]
}

func (a *App) openShortcuts() {
	if a.dialogSlots.shortcuts.Peek() == nil {
		a.dialogSlots.shortcuts.Set(&shortcutsDialog{
			open: ui.NewSignal(true),
			find: ui.NewSignal(""),
		})
	}
}

func (a *App) toggleShortcuts() {
	if a.dialogSlots.shortcuts.Peek() != nil {
		a.dialogSlots.shortcuts.Clear()
		return
	}
	a.openShortcuts()
}

// shortcutRows are the keys of a scope as the list shows them: its
// commands' as they are set, then those that cannot be changed; those
// whose keys or text hold find, ignoring case.
func shortcutRows(scope keymap.Scope, find string) [][2]string {
	var out [][2]string
	find = strings.ToLower(strings.TrimSpace(find))
	add := func(keys, does string) {
		if strings.Contains(strings.ToLower(keys), find) || strings.Contains(strings.ToLower(does), find) {
			out = append(out, [2]string{keys, does})
		}
	}
	for _, cmd := range keymap.Commands {
		if label := keymap.Label(cmd.ID); cmd.Scope == scope && label != "" {
			add(label, cmd.Title)
		}
	}
	for _, f := range keymap.Fixed {
		if f.Scope == scope {
			add(widgets.KeyLabel(f.Keys), f.Does)
		}
	}
	return out
}

func (d *shortcutsDialog) view(_ *App) *ui.Signal[bool] {
	c := ui.Current()
	size := c.Size()
	if d.open == nil {
		d.open = ui.NewSignal(true)
	}
	if d.find == nil {
		d.find = ui.NewSignal("")
	}
	widgets.Dialog(d.open, widgets.DialogLarge, func(panel ui.Element) {
		panel.Style(s.Height(func() float32 { return min(680, size.Get().Height-60) })).Label("Keyboard shortcuts")
		widgets.DialogHeader(func() {
			widgets.DialogTitle("Keyboard Shortcuts").Style(s.Grow(1))
			ui.Text(func() string {
				keymap.Version()
				return "Change them in Settings · " + keymap.Label(keymap.ShortcutsList) + " or Esc to close"
			}).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
		}).Style(s.Align(s.Baseline))
		ui.Row().Style(s.Padding(widgets.Pad(widgets.SpaceMD, widgets.SpaceXL, 0))).Children(func() {
			widgets.SearchBox(d.find, "Find a key or a command", 0).AutoFocus()
		})
		type shortcutsKey struct {
			find string
			ver  uint64
		}
		ui.ScrollView().Style(s.Grow(1)).Children(func() {
			ui.DynamicOn(func() shortcutsKey {
				return shortcutsKey{find: d.find.Get(), ver: keymap.Version()}
			}, func(sk shortcutsKey) {
				ui.Box().Style(s.Columns(s.Repeat(2, s.Fr(1))), s.GapX(widgets.Space(widgets.SpaceXXL)), s.GapY(widgets.Space(widgets.SpaceLG)), s.Padding(widgets.Pad(widgets.SpaceLG, widgets.SpaceXL))).Children(func() {
					for _, scope := range keymap.Scopes {
						rows := shortcutRows(scope, sk.find)
						if len(rows) == 0 {
							continue
						}
						ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
							widgets.SectionHeading(scope.Label(), widgets.HeadingSection)
							for _, k := range rows {
								ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceMD)), s.Align(s.Start)).Children(func() {
									ui.Text(k[0]).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextMeta), s.Padding(widgets.Pad(widgets.SpaceXXS, widgets.SpaceSM)), s.Radius(widgets.RadiusSmall), s.Background(widgets.HoverColor()), s.MinWidth(64))
									ui.Text(widgets.KeyLabel(k[1])).Style(widgets.FontSize(widgets.TextBody), s.Grow(1), s.Shrink(1))
								})
							}
						})
					}
				})
			})
		})
	})
	return d.open
}

func (*shortcutsDialog) onClose(*App) {}
