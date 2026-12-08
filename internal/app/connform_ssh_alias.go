package app

import (
	"strconv"
	"strings"

	"dgopher/internal/sshconfig"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// formAlias is the Host of ~/.ssh/config the form's SSH host names, and
// the file; ok is false when it names none.
func (f *connForm) formAlias() (h sshconfig.Host, file *sshconfig.File, ok bool) {
	file = sshConfigFile()
	name := strings.TrimSpace(f.cfg.SSH.Host)
	// Resolved once while the host and the file stay the same: the SSH
	// fields ask several times a frame, and resolving reads files.
	if m := f.aliasSeen; m.file != file || m.name != name {
		m.file, m.name = file, name
		m.h, m.ok = fileAlias(file, name)
		f.aliasSeen = m
	}
	return f.aliasSeen.h, file, f.aliasSeen.ok
}

// aliasMemo is the last host of ~/.ssh/config the form resolved.
type aliasMemo struct {
	file *sshconfig.File
	name string
	h    sshconfig.Host
	ok   bool
}

// aliasButtonWhy is why the button choosing a host of file is
// unavailable, "" when it is not.
func aliasButtonWhy(file *sshconfig.File) string {
	switch {
	case !file.Exists():
		return "No ~/.ssh/config on this computer"
	case file.Err() != nil:
		return "~/.ssh/config could not be read: " + file.Err().Error()
	case !file.HasAliases():
		return "~/.ssh/config names no host"
	}
	return ""
}

// sshHostInput is the SSH host's box, with the button beside it that
// chooses a host of ~/.ssh/config, which Alt+Down opens too.
func (f *connForm) sshHostInput(c *ui.Context) {
	file := sshConfigFile()
	ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
		in := ui.TextInput(c, &f.cfg.SSH.Host).Placeholder("bastion.example.com, or a Host of ~/.ssh/config").Grow(1).Label("SSH host")
		f.focusIf(fieldSSHHost, in)
		why := aliasButtonWhy(file)
		if why == "" && in.Shortcut(ui.Alt, ui.KeyDown) {
			f.aliasMenu = true
		}
		b := widgets.Unavailable(widgets.IconButton(c, widgets.IconMenu, "Choose a host from ~/.ssh/config"), why)
		if why != "" {
			return
		}
		b.Tooltip("Choose a host from ~/.ssh/config (Alt+↓)")
		b.PopoverMenuButton(func(m *ui.Menu) {
			for _, h := range file.Aliases() {
				it := m.Item(h.Alias).Subtitle(aliasSummary(h)).Checked(h.Alias == strings.TrimSpace(f.cfg.SSH.Host))
				if h.ProxyCommand {
					it.Disabled(true).Tooltip("Uses ProxyCommand, which DGopher does not run")
					continue
				}
				if it.Chosen() {
					f.cfg.SSH.Host = h.Alias
				}
			}
			if file.SkippedMatch() {
				m.Separator()
				m.Item("Match blocks other than host are skipped").Disabled(true)
			}
		}, ui.PopoverMenuButtonOptions{At: ui.AnchorBottomEnd, Self: ui.AnchorTopEnd, Open: &f.aliasMenu})
	})
}

// aliasSummary is where a host of ~/.ssh/config leads, in a few words.
func aliasSummary(h sshconfig.Host) string {
	if h.ProxyCommand {
		return "uses ProxyCommand, not run"
	}
	s := userAt(h.User, h.HostName, 0)
	if len(h.Jumps) > 0 {
		s += " through " + strings.Join(h.Jumps, ", ")
	}
	return s
}

// aliasLine says, under the SSH fields, what the host of ~/.ssh/config
// the form names gives: its address, key and jump hosts, those the form
// does not set; or, for a name without a dot the file does not have, that
// it is used as a host name.
func (f *connForm) aliasLine(c *ui.Context) {
	pal := widgets.PaletteOf(c)
	h, file, ok := f.formAlias()
	name := strings.TrimSpace(f.cfg.SSH.Host)
	if !ok {
		if name != "" && file.Exists() && file.Err() == nil && !looksLikeHostName(name) {
			fieldNote(c, "Not in ~/.ssh/config: used as a host name.", "", pal.Muted)
		}
		return
	}
	parts := []string{h.HostName}
	if !f.sshKey && h.IdentityFile != "" {
		parts = append(parts, "key "+h.IdentityFile)
	}
	if !f.sshJump && len(h.Jumps) > 0 {
		parts = append(parts, "through "+strings.Join(h.Jumps, ", "))
	}
	text := "From ~/.ssh/config: " + strings.Join(parts, " · ")
	ui.Text(c, text).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine().Tooltip(text)
}

// aliasPlaceholder is what an SSH field shows empty: the alias's value
// when the form names one, else sample.
func (f *connForm) aliasPlaceholder(value func(sshconfig.Host) string, sample string) string {
	if h, _, ok := f.formAlias(); ok {
		return value(h)
	}
	return sample
}

// typedOverNote says under a field typed over the alias's value what the
// file says, "" when it is not typed over.
func (f *connForm) typedOverNote(typed string, value func(sshconfig.Host) string) string {
	h, _, ok := f.formAlias()
	if !ok || strings.TrimSpace(typed) == "" || value(h) == "" || strings.TrimSpace(typed) == value(h) {
		return ""
	}
	return "The file says " + value(h)
}

func aliasUser(h sshconfig.Host) string { return h.User }

func aliasPort(h sshconfig.Host) string {
	if h.Port == 0 {
		return ""
	}
	return strconv.Itoa(h.Port)
}
