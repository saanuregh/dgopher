package app

import (
	"cmp"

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
func (a *App) sshFields(c *ui.Context, f *connForm) {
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
		a.sshSignIn(c, f)
	})
}

// sshSignIn is how the tunnel signs in: the ways ticked, which the app
// tries in turn, agent, key file, password, each with its own fields; and
// where their secrets come from, the keychain or a command.
func (a *App) sshSignIn(c *ui.Context, f *connForm) {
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
	note := a.sshSecretNote(f)
	passphrase := func() {
		ui.Field(c, "Passphrase", func() {
			a.keychainInput(c, &f.cfg.SSH.KeyPassphrase, "Passphrase", "If the key has one", note)
		})
		a.secretFieldNotes(c, f, "ssh-passphrase", f.cfg.SSH.KeyPassphrase, "key passphrase")
	}
	switch {
	case command && (f.sshKey || f.sshPassword):
		what := "password"
		if f.sshKey {
			what = "passphrase"
		}
		cmd := func() { a.sshCommandField(c, f, "Command that prints the "+what) }
		if f.sshKey {
			fieldRow(c, span(6, func() { a.keyField(c, f) }), span(6, cmd))
		} else {
			fieldRow(c, span(12, cmd))
		}
	case f.sshKey:
		fieldRow(c, span(6, func() { a.keyField(c, f) }), span(6, passphrase))
	}
	if !command && f.sshPassword {
		fieldRow(c, span(6, func() {
			ui.Field(c, "SSH password", func() {
				f.focusIf(fieldSSHPassword, a.keychainInput(c, &f.cfg.SSH.Password, "SSH password", "If no key is used", note))
			}).Error(f.fieldError(fieldSSHPassword))
			a.secretFieldNotes(c, f, "ssh-password", f.cfg.SSH.Password, "SSH password")
		}))
	}
	if f.sshJump {
		fieldRow(c, span(12, func() { f.jumpField(c) }))
	}
}

// sshCommandField is the command that prints the key's passphrase, or
// the SSH password without a key, as resolveCommandSecrets runs it.
func (a *App) sshCommandField(c *ui.Context, f *connForm, label string) {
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
func (a *App) secretFieldNotes(c *ui.Context, f *connForm, name, value, what string) {
	if !a.st.Secrets().Available() {
		fieldNote(c, "No system keychain here to keep it", "", c.Theme().Warning)
	}
	unreadSecretNote(c, f, name, value, what)
}
