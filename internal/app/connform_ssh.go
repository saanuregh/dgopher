package app

import (
	"cmp"
	"strconv"
	"strings"

	"dgopher/internal/sshconfig"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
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
func (f *connForm) sshFields(a *App) {
	fieldsUnder(func() {
		fieldRow(span(7, func() {
			ui.Field("SSH host", func() { f.sshHostInput() }).Error(f.fieldErrorFn(fieldSSHHost))
		}), span(2, func() {
			f.portCell(fieldSSHPort, &f.sshPort, func() string {
				_ = f.verSig().Get()
				return cmp.Or(f.aliasPlaceholder(aliasPort, "22"), "22")
			}, "SSH port", "SSH port")
			ui.Dynamic(func() {
				_ = f.verSig().Get()
				if note := f.typedOverNote(f.sshPort, aliasPort); note != "" {
					fieldNote(note, "", style.Palette.Accent)
				}
			})
		}), span(3, func() {
			ui.Field("User", func() {
				in := ui.TextInput(bindValue(&f.bind, &f.cfg.SSH.User, nil)).Placeholder(func() string {
					_ = f.verSig().Get()
					return f.aliasPlaceholder(aliasUser, "ubuntu")
				}).Label("SSH user")
				f.focusIf(fieldSSHUser, in)
			}).Error(f.fieldErrorFn(fieldSSHUser))
			ui.Dynamic(func() {
				_ = f.verSig().Get()
				if note := f.typedOverNote(f.cfg.SSH.User, aliasUser); note != "" {
					fieldNote(note, "", style.Palette.Accent)
				}
			})
		}))
		ui.Dynamic(func() {
			_ = f.verSig().Get()
			f.aliasLine()
		})
		f.sshSignIn(a)
	})
}

// sshSignIn is how the tunnel signs in: the ways ticked, which the app
// tries in turn, agent, key file, password, each with its own fields; and
// where their secrets come from, the keychain or a command.
func (f *connForm) sshSignIn(a *App) {
	menu := func() {
		shownFn := func() string {
			_ = f.verSig().Get()
			if f.sshSource == sshSources[1] {
				return "Secrets from: Command"
			}
			return "Secrets from: Keychain"
		}
		chosenFn := func() string {
			_ = f.verSig().Get()
			return f.sshSource
		}
		sourceMenu(&f.bind, "SSH secrets from", shownFn, &f.sshSecretMenu, func() []string { return sshSources }, chosenFn, func(s string) {
			f.sshSource = s
			f.sync()
		})
	}
	sheetField("Sign in with", "", menu, func() {
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
			signInChip(&f.bind, "SSH agent", &f.cfg.SSH.UseAgent, false, nil)
			signInChip(&f.bind, "Key file", &f.sshKey, false, nil)
			signInChip(&f.bind, "Password", &f.sshPassword, false, func() string {
				_ = f.verSig().Get()
				return widgets.When(f.sshSource == sshSources[1] && f.sshKey, "The command prints the key's passphrase while a key file is ticked.")
			})
			ui.Spacer()
			signInChip(&f.bind, "Jump hosts…", &f.sshJump, true, nil)
		})
	})
	type sshShape struct {
		command, key, password, jump bool
	}
	ui.DynamicOn(func() sshShape {
		_ = f.verSig().Get()
		return sshShape{
			command:  f.sshSource == sshSources[1],
			key:      f.sshKey,
			password: f.sshPassword,
			jump:     f.sshJump,
		}
	}, func(sh sshShape) {
		noteFn := func() string {
			_ = f.verSig().Get()
			return f.sshSecretNote(a)
		}
		passphrase := func() {
			ui.Field("Passphrase", func() {
				a.keychainInput(&f.bind, &f.cfg.SSH.KeyPassphrase, "Passphrase", "If the key has one", noteFn)
			})
			ui.Dynamic(func() {
				_ = f.verSig().Get()
				f.secretFieldNotes(a, "ssh-passphrase", f.cfg.SSH.KeyPassphrase, "key passphrase")
			})
		}
		switch {
		case sh.command && (sh.key || sh.password):
			what := "password"
			if sh.key {
				what = "passphrase"
			}
			cmd := func() { f.sshCommandField("Command that prints the " + what) }
			if sh.key {
				fieldRow(span(6, func() { f.keyField(a) }), span(6, cmd))
			} else {
				fieldRow(span(12, cmd))
			}
		case sh.key:
			fieldRow(span(6, func() { f.keyField(a) }), span(6, passphrase))
		}
		if !sh.command && sh.password {
			fieldRow(span(6, func() {
				ui.Field("SSH password", func() {
					f.focusIf(fieldSSHPassword, a.keychainInput(&f.bind, &f.cfg.SSH.Password, "SSH password", "If no key is used", noteFn))
				}).Error(f.fieldErrorFn(fieldSSHPassword))
				ui.Dynamic(func() {
					_ = f.verSig().Get()
					f.secretFieldNotes(a, "ssh-password", f.cfg.SSH.Password, "SSH password")
				})
			}))
		}
		if sh.jump {
			fieldRow(span(12, func() { f.jumpField() }))
		}
	})
}

// sshCommandField is the command that prints the key's passphrase, or
// the SSH password without a key, as resolveCommandSecrets runs it.
func (f *connForm) sshCommandField(label string) {
	sheetFieldFor(label, "", nil, func(bind func(ui.Element)) {
		in := ui.TextInput(bindValue(&f.bind, &f.cfg.SSH.PasswordCommand, nil)).Placeholder(`op read "op://Vault/Bastion/password"`).Label("SSH command").Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody))
		bind(f.focusIf(fieldSSHSecret, in))
	}).Description("Not stored. Prints the key's passphrase when a key is set, else the SSH password.").Error(f.fieldErrorFn(fieldSSHSecret)).
		Tooltip("Prints the key's passphrase when a key is set, else the SSH password. Not stored: it runs each time you connect, without a shell, once you approve it on this computer.")
}

// signInChip is a way to sign in, ticked or not: a check box drawn as a
// rounded chip with a tick when on, dashed while off when it is quiet. A
// whyFn returning non-empty makes it unavailable, saying why.
func signInChip(b *fieldBinder, name string, on *bool, quiet bool, whyFn func() string) ui.Element {
	c := ui.Current()
	if whyFn == nil {
		whyFn = func() string { return "" }
	}
	sig := ui.NewSignal(*on)
	ui.Watch(sig.Get, func(v, _ bool) {
		if *on == v {
			return
		}
		if ui.Untrack(whyFn) != "" {
			sig.Set(*on)
			return
		}
		*on = v
		if b != nil && b.onSet != nil {
			b.onSet()
		}
	})
	if b != nil {
		if b.syncs == nil {
			b.syncs = map[int]func(){}
		}
		id := b.next
		b.next++
		b.syncs[id] = func() {
			if v := *on; sig.Peek() != v {
				sig.Set(v)
			}
		}
		ui.OnCleanup(func() { delete(b.syncs, id) })
	}
	el := ui.CheckboxBase(sig).Label(name).Style(
		style.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceMD)), style.Radius(widgets.RadiusRound), style.BorderWidth(1),
		style.Dynamic(func() style.Attr {
			if sig.Get() {
				return style.Of(
					style.Background(widgets.TintNotice(style.Palette.Accent)),
					style.BorderColor(style.Palette.Accent),
					style.BorderStyle(style.Solid),
				)
			}
			t := c.Theme()
			border := t.Resolve(t.Border).Mix(t.Resolve(t.Text), 0.15)
			bs := style.Solid
			if quiet {
				bs = style.Dashed
			}
			if whyFn() == "" {
				return style.Of(
					style.Background(style.Transparent),
					style.BorderColor(border),
					style.BorderStyle(bs),
					style.Hover(style.Background(widgets.PaletteFor(c).Hover)),
				)
			}
			return style.Of(
				style.Background(style.Transparent),
				style.BorderColor(border),
				style.BorderStyle(bs),
			)
		}),
	)
	widgets.Unavailable(el, whyFn)
	el.Children(func() {
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceXS)), style.Align(style.Center)).Children(func() {
			ui.Show(sig.Get, func() {
				ui.Icon(widgets.IconCheck).Style(style.FontSize(widgets.IconSmall), style.TextColor(style.Palette.Accent))
			})
			ui.Text(name).Style(
				widgets.FontSize(widgets.TextBody), style.SingleLine(true),
				style.TextColor(func() style.Color {
					if quiet && !sig.Get() {
						return widgets.PaletteFor(c).Muted
					}
					return style.Palette.Text
				}),
			)
		})
	})
	return el
}

// keychainInput is a secret's field kept in the keychain: a lock at its
// end, and the field's description, say where, as note says in full.
func (a *App) keychainInput[P, N ui.StringValue](b *fieldBinder, value *string, label string, placeholder P, note N) ui.Element {
	var in ui.Element
	ui.Column().Children(func() {
		in = ui.TextInput(bindValue(b, value, nil)).Password(true).Placeholder(placeholder).Label(label)
		if !a.st.Secrets().Available() {
			return
		}
		const keychainIconReserve = 30 // room for the trailing lock icon
		in.Style(style.PaddingEnd(keychainIconReserve)).Tooltip(note)
		ui.Row().Style(style.Position(style.Absolute), style.Top(0), style.Bottom(0), style.Right(10), style.Align(style.Center)).Children(func() {
			ui.Icon(widgets.IconLock).Style(style.FontSize(widgets.IconSmall), style.TextColor(widgets.MutedColor())).Tooltip(note)
		})
	})
	return in
}

// secretFieldNotes are the lines under a secret's field: that no keychain
// is here to keep it, what the lock says otherwise, and unreadSecretNote.
func (f *connForm) secretFieldNotes(a *App, name, value, what string) {
	if !a.st.Secrets().Available() {
		fieldNote("No system keychain here to keep it", "", style.Palette.Warning)
	}
	unreadSecretNote(f, name, value, what)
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
func (f *connForm) sshHostInput() {
	file := sshConfigFile()
	menuSig := bindValue(&f.bind, &f.aliasMenu, nil)
	ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceXS)), style.Align(style.Center)).Children(func() {
		in := ui.TextInput(bindValue(&f.bind, &f.cfg.SSH.Host, nil)).Placeholder("bastion.example.com, or a Host of ~/.ssh/config").Label("SSH host").Style(style.Grow(1))
		f.focusIf(fieldSSHHost, in)
		why := aliasButtonWhy(file)
		if why == "" {
			in.OnShortcut(ui.Alt, ui.KeyDown, func() {
				menuSig.Set(true)
			})
		}
		b := widgets.Unavailable(widgets.IconButton(widgets.IconMenu, "Choose a host from ~/.ssh/config"), why)
		if why != "" {
			return
		}
		b.Tooltip("Choose a host from ~/.ssh/config (Alt+↓)")
		b.PopoverMenuButton(func(m *ui.Menu) {
			for _, h := range file.Aliases() {
				alias := h.Alias
				it := m.Item(alias).Subtitle(aliasSummary(h)).Checked(alias == strings.TrimSpace(f.cfg.SSH.Host))
				if h.ProxyCommand {
					it.Disabled(true).Tooltip("Uses ProxyCommand, which DGopher does not run")
					continue
				}
				it.OnClick(func() {
					f.cfg.SSH.Host = alias
					f.sync()
				})
			}
			if file.SkippedMatch() {
				m.Separator()
				m.Item("Match blocks other than host are skipped").Disabled(true)
			}
		}, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Align: style.End}, Open: menuSig})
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
func (f *connForm) aliasLine() {
	h, file, ok := f.formAlias()
	name := strings.TrimSpace(f.cfg.SSH.Host)
	if !ok {
		if name != "" && file.Exists() && file.Err() == nil && !looksLikeHostName(name) {
			fieldNote("Not in ~/.ssh/config: used as a host name.", "", widgets.MutedColor())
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
	ui.Text(text).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true)).TooltipTruncated()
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
