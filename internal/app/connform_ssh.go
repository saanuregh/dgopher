package app

import (
	"cmp"
	"strconv"
	"strings"

	"dgopher/internal/sshconfig"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// initSSHChips ticks the SSH tunnel's ways to sign in the connection
// uses: a key file with it or its passphrase, which a passphrase the
// keychain could not read keeps too; a password, kept, unread, or what a
// command prints without a key; jump hosts.
func (f *connForm) initSSHChips() {
	s := f.cfg.SSH
	f.sshKey = s.KeyPath != "" || s.KeyPassphrase != "" || f.unread["ssh-passphrase"] != nil
	f.sshPassword = s.Password != "" || f.unread["ssh-password"] != nil || s.PasswordCommand != "" && s.KeyPath == ""
	f.sshJump = s.Jump != ""
}

// revealField ticks the way to sign in that shows field, as a refusal or
// a failure pointing at it asks.
func (f *connForm) revealField(field formField) {
	switch field {
	case fieldSSHKey:
		f.sshKey = true
	case fieldSSHPassword:
		f.sshPassword = true
	case fieldSSHJump:
		f.sshJump = true
	case fieldClientCert, fieldClientKey:
		f.showClientCert = true
	}
}

// sshFields are the SSH server the tunnel goes through, and how the
// connection signs in to it.
func (f *connForm) sshFields(a *App, c *ui.Context) {
	fieldsUnder(c, func() {
		fieldRow(c, span(7, func() {
			ui.Field(c, "SSH host", func() { f.sshHostInput(c) }).Error(f.fieldError(fieldSSHHost))
		}), span(2, func() {
			f.portCell(c, fieldSSHPort, &f.sshPort, cmp.Or(f.aliasPlaceholder(aliasPort, "22"), "22"), "SSH port", "SSH port")
			if note := f.typedOverNote(f.sshPort, aliasPort); note != "" {
				fieldNote(c, note, "", c.Theme().Accent)
			}
		}), span(3, func() {
			ui.Field(c, "User", func() {
				f.focusIf(fieldSSHUser, ui.TextInput(c, &f.cfg.SSH.User).Placeholder(f.aliasPlaceholder(aliasUser, "ubuntu")).Label("SSH user"))
			}).Error(f.fieldError(fieldSSHUser))
			if note := f.typedOverNote(f.cfg.SSH.User, aliasUser); note != "" {
				fieldNote(c, note, "", c.Theme().Accent)
			}
		}))
		f.aliasLine(c)
		f.sshSignIn(a, c)
	})
}

// sshSignIn is how the tunnel signs in: the ways ticked, which the app
// tries in turn, agent, key file, password, each with its own fields; and
// where their secrets come from, the keychain or a command.
func (f *connForm) sshSignIn(a *App, c *ui.Context) {
	command := f.sshSource == sshSources[1]
	menu := func() {
		shown := "Keychain"
		if command {
			shown = "Command"
		}
		sourceMenu(c, "SSH secrets from", "Secrets from: "+shown, &f.sshSecretMenu, sshSources, f.sshSource, func(s string) { f.sshSource = s })
	}
	sheetField(c, "Sign in with", "", menu, func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			signInChip(c, "SSH agent", &f.cfg.SSH.UseAgent, false, "")
			signInChip(c, "Key file", &f.sshKey, false, "")
			signInChip(c, "Password", &f.sshPassword, false, widgets.When(command && f.sshKey, "The command prints the key's passphrase while a key file is ticked."))
			ui.Spacer(c)
			signInChip(c, "Jump hosts…", &f.sshJump, true, "")
		})
	})
	note := f.sshSecretNote(a)
	passphrase := func() {
		ui.Field(c, "Passphrase", func() {
			a.keychainInput(c, &f.cfg.SSH.KeyPassphrase, "Passphrase", "If the key has one", note)
		})
		f.secretFieldNotes(a, c, "ssh-passphrase", f.cfg.SSH.KeyPassphrase, "key passphrase")
	}
	switch {
	case command && (f.sshKey || f.sshPassword):
		what := "password"
		if f.sshKey {
			what = "passphrase"
		}
		cmd := func() { f.sshCommandField(c, "Command that prints the "+what) }
		if f.sshKey {
			fieldRow(c, span(6, func() { f.keyField(a, c) }), span(6, cmd))
		} else {
			fieldRow(c, span(12, cmd))
		}
	case f.sshKey:
		fieldRow(c, span(6, func() { f.keyField(a, c) }), span(6, passphrase))
	}
	if !command && f.sshPassword {
		fieldRow(c, span(6, func() {
			ui.Field(c, "SSH password", func() {
				f.focusIf(fieldSSHPassword, a.keychainInput(c, &f.cfg.SSH.Password, "SSH password", "If no key is used", note))
			}).Error(f.fieldError(fieldSSHPassword))
			f.secretFieldNotes(a, c, "ssh-password", f.cfg.SSH.Password, "SSH password")
		}))
	}
	if f.sshJump {
		fieldRow(c, span(12, func() { f.jumpField(c) }))
	}
}

// sshCommandField is the command that prints the key's passphrase, or
// the SSH password without a key, as resolveCommandSecrets runs it.
func (f *connForm) sshCommandField(c *ui.Context, label string) {
	sheetField(c, label, "", nil, func() {
		f.focusIf(fieldSSHSecret, ui.TextInput(c, &f.cfg.SSH.PasswordCommand).Placeholder(`op read "op://Vault/Bastion/password"`).
			Font(widgets.MonoFont).FontSize(widgets.TextBody).Label("SSH command"))
	}).Description("Not stored. Prints the key's passphrase when a key is set, else the SSH password.").Error(f.fieldError(fieldSSHSecret)).
		Tooltip("Prints the key's passphrase when a key is set, else the SSH password. Not stored: it runs each time you connect, without a shell, once you approve it on this computer.")
}

// signInChip is a way to sign in, ticked or not: a check box drawn as a
// rounded chip with a tick when on, dashed while off when it is quiet. A
// why not "" makes it unavailable, saying why.
func signInChip(c *ui.Context, name string, on *bool, quiet bool, why string) ui.Element {
	t := c.Theme()
	pal := widgets.PaletteOf(c)
	ticked := *on
	b := ui.CheckboxBase(c, &ticked).Label(name).Padding(3, 10).Radius(widgets.RadiusRound).Border(1, t.Border.Mix(t.Text, 0.15))
	if why == "" {
		*on = ticked
	} else {
		widgets.Unavailable(b, why)
	}
	switch {
	case *on:
		b.Background(widgets.TintNotice(t.Accent)).Border(1, t.Accent)
	case quiet:
		b.BorderStyle(ui.BorderDashed)
	}
	if !*on && b.Hovered() && why == "" {
		b.Background(pal.Hover)
	}
	b.Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			if *on {
				ui.Icon(c, widgets.IconCheck).FontSize(widgets.IconSmall).TextColor(t.Accent)
			}
			txt := ui.Text(c, name).FontSize(widgets.TextBody).SingleLine()
			if quiet && !*on {
				txt.TextColor(pal.Muted)
			}
		})
	})
	return b
}

// keychainInput is a secret's field kept in the keychain: a lock at its
// end, and the field's description, say where, as note says in full.
func (a *App) keychainInput(c *ui.Context, value *string, label, placeholder, note string) ui.Element {
	var in ui.Element
	ui.Column(c).Children(func() {
		in = ui.TextInput(c, value).Password().Placeholder(placeholder).Label(label)
		if !a.st.Secrets().Available() {
			return
		}
		in.PaddingEnd(30).Tooltip(note)
		ui.Row(c).Absolute().Top(0).Bottom(0).Right(10).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, widgets.IconLock).FontSize(widgets.IconSmall).TextColor(widgets.PaletteOf(c).Muted).Tooltip(note)
		})
	})
	return in
}

// secretFieldNotes are the lines under a secret's field: that no keychain
// is here to keep it, what the lock says otherwise, and unreadSecretNote.
func (f *connForm) secretFieldNotes(a *App, c *ui.Context, name, value, what string) {
	if !a.st.Secrets().Available() {
		fieldNote(c, "No system keychain here to keep it", "", c.Theme().Warning)
	}
	unreadSecretNote(c, f, name, value, what)
}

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
