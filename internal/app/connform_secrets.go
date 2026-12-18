package app

import (
	"runtime"
	"slices"
	"strconv"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/project"
	"dgopher/internal/secretcmd"
	"dgopher/internal/trust"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// passwordSources are the form's labels of the password sources, indexed
// by trust.PasswordSource.
var passwordSources = []string{"System keychain", "Environment variable", "Command", "Ask every time", "Cloud identity"}

// passwordSourcesOf are the sources an engine's connections may take
// their password from.
func passwordSourcesOf(e db.Engine) []string {
	if e.CloudIdentity() {
		return passwordSources
	}
	return passwordSources[:trust.SourceIdentity]
}

var sshSources = []string{"System keychain", "Command"}

// passwordSource is the source the form chose, the keychain when it is
// one the engine chosen now does not offer.
func (f *connForm) passwordSource() trust.PasswordSource {
	if !slices.Contains(passwordSourcesOf(engineByLabel(f.engine)), f.source) {
		return trust.SourceKeychain
	}
	return sourceByLabel(f.source)
}

func sourceByLabel(label string) trust.PasswordSource {
	for i, l := range passwordSources {
		if l == label {
			return trust.PasswordSource(i)
		}
	}
	return trust.SourceKeychain
}

// keychainName names the system keychain MyGo's Secrets uses on this
// system.
func keychainName() string {
	switch runtime.GOOS {
	case "darwin":
		return "the macOS Keychain"
	case "windows":
		return "the Windows Credential Manager"
	}
	return "the Secret Service (GNOME Keyring or KWallet)"
}

// keychainNote says where secrets go in the keychain, and how they are
// kept, by their accounts there.
func keychainNote(accounts ...string) string {
	quoted := lists.Map(accounts, strconv.Quote)
	what := "account " + quoted[0]
	if len(quoted) > 1 {
		what = "accounts " + strings.Join(quoted, " and ")
	}
	return "Saved in " + keychainName() + " under the service " + strconv.Quote(keychainService) + ", " + what +
		". The keychain encrypts it with your login; it is never written to " + project.File + " or any other file."
}

// storageNote says where, and how, the form's password would be kept.
func (f *connForm) storageNote(a *App, cfg *db.Config) string {
	switch f.passwordSource() {
	case trust.SourceEnv:
		name := "the variable above"
		if cfg.PasswordEnv != "" {
			name = "$" + cfg.PasswordEnv
		}
		return "Not stored. Read from " + name + " each time you connect."
	case trust.SourceCommand:
		return "Not stored. The command runs each time you connect, without a shell; on each computer you approve it once, and again whenever it changes. What it prints is never logged or saved."
	case trust.SourceAsk:
		return "Not stored. Asked for on each connect, and kept in memory only until you disconnect."
	case trust.SourceIdentity:
		return "No password: a token of your cloud login, which its command-line tool prints, logs in, made again for new connections as it ages. It goes only over verified TLS: Verify certificate and host."
	}
	if !a.st.Secrets().Available() {
		return "Not saved: no system keychain is available on this computer, so it is asked for on each connect."
	}
	if cfg.Password == "" {
		return "Nothing to save: no password is typed."
	}
	return keychainNote(trust.KeychainKey(f.formID(a, cfg), "password"))
}

// formID is the connection with the ID it has, or will have once saved.
func (f *connForm) formID(a *App, cfg *db.Config) *db.Config {
	c := *cfg
	switch {
	case f.editing != nil:
	case f.project != nil:
		c.ID = a.uniqueConnID(f.project, c.Name)
	case f.saveIn != "":
		// The project Save makes has none yet: the name is its own.
		c.ID = project.Prefix(f.saveInDir()) + project.Slug(c.Name)
	}
	return &c
}

// passwordSourceNames are the sources as the menu shows the one chosen.
var passwordSourceNames = []string{"Keychain", "Variable", "Command", "Ask", "Cloud identity"}

// sourceMenu is the menu at the end of a secret's label that chooses
// where it comes from: what is chosen, by its short name, and the
// sources by their full ones, the chosen ticked.
func sourceMenu(b *fieldBinder, label string, shown func() string, open *bool, sources func() []string, chosen func() string, choose func(string)) {
	openSig := bindValue(b, open, nil)
	el := widgets.RowButton(label, openSig).Style(style.Padding(widgets.Pad(widgets.SpaceXXS, widgets.SpaceXS)))
	el.Children(func() {
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceXS)), style.Align(style.Center)).Children(func() {
			ui.Text(shown).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
			ui.Icon(widgets.IconDropdown).Style(style.FontSize(widgets.IconSmall), style.TextColor(widgets.MutedColor()))
		})
	})
	el.PopoverMenuButton(func(m *ui.Menu) {
		cur := ui.Untrack(chosen)
		for _, src := range ui.Untrack(sources) {
			s := src
			m.Item(s).Checked(s == cur).OnClick(func() {
				*open = false
				choose(s)
			})
		}
	}, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Align: style.End}, Open: openSig})
}

// passwordNote is the one line under the password's field: where it is
// kept, said in full by storageNote.
func (f *connForm) passwordNote(a *App) string {
	switch f.passwordSource() {
	case trust.SourceEnv:
		return "Not stored. Read each time you connect."
	case trust.SourceCommand:
		return "Not stored. Runs without a shell; approved once per computer."
	case trust.SourceAsk:
		return "Kept in memory until you disconnect."
	case trust.SourceIdentity:
		return "A cloud login's token; verified TLS only."
	}
	if !a.st.Secrets().Available() {
		return "No system keychain here: asked at each connect."
	}
	return "" // the lock in the field says it
}

// passwordField is the password, or what gives it, as its source has
// it, with the menu of sources on its label's line and a line under it
// saying where it is kept.
func (f *connForm) passwordField(a *App, engine db.Engine) {
	label := "Password"
	if connectionFields(engine).Token {
		label = "Token"
	}
	menu := func() {
		sourceMenu(&f.bind, label+" from",
			func() string { _ = f.verSig().Get(); return passwordSourceNames[f.passwordSource()] },
			&f.passwordMenu,
			func() []string { return passwordSourcesOf(engine) },
			func() string { _ = f.verSig().Get(); return passwordSources[f.passwordSource()] },
			func(s string) {
				f.source = s
				f.sync()
			},
		)
	}
	liveFn := func() string {
		cfg := f.config()
		switch f.passwordSource() {
		case trust.SourceEnv:
			return trust.EnvAllowed(&cfg)
		case trust.SourceCommand:
			if cfg.PasswordCommand != "" {
				if _, err := secretcmd.Split(cfg.PasswordCommand); err != nil {
					return err.Error()
				}
			}
		}
		return ""
	}
	noteFn := func() string {
		_ = f.verSig().Get()
		cfg := f.config()
		return f.storageNote(a, &cfg)
	}
	sheetFieldFor(label, "", menu, func(bind func(ui.Element)) {
		ui.DynamicOn(func() trust.PasswordSource {
			_ = f.verSig().Get()
			return f.passwordSource()
		}, func(source trust.PasswordSource) {
			var in ui.Element
			switch source {
			case trust.SourceKeychain:
				placeholder := func() string {
					_ = f.verSig().Get()
					if f.unread["password"] != nil && f.cfg.Password == "" {
						return "Leave empty to keep the saved one"
					}
					return ""
				}
				in = a.keychainInput(&f.bind, &f.cfg.Password, label, placeholder, noteFn)
			case trust.SourceEnv:
				in = ui.TextInput(bindValue(&f.bind, &f.cfg.PasswordEnv, nil)).Placeholder("DGOPHER_BILLING_PASSWORD").Label("Variable").Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody))
			case trust.SourceCommand:
				in = ui.TextInput(bindValue(&f.bind, &f.cfg.PasswordCommand, nil)).Placeholder(`op read "op://Vault/Billing DB/password"`).Label("Command").Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody))
			case trust.SourceAsk:
				asked := ui.NewSignal("")
				in = ui.TextInput(asked).Placeholder("Asked when you connect").Label(label).Disabled(true)
			case trust.SourceIdentity:
				labels := lists.Map(engine.CloudIdentities(), db.Identity.Label)
				if !slices.Contains(labels, f.identity) {
					f.identity = labels[0] // the engine chosen now takes another
				}
				in = ui.Select(bindValue(&f.bind, &f.identity, nil), labels).Label("Identity")
			}
			bind(f.focusIf(fieldPassword, in))
		})
	}).Error(f.showErrorFn(fieldPassword, liveFn))
	ui.Dynamic(func() {
		_ = f.verSig().Get()
		source := f.passwordSource()
		cfg := f.config()
		note := f.storageNote(a, &cfg)
		switch line := f.passwordNote(a); {
		case line == "":
		case source == trust.SourceKeychain:
			fieldNote(line, note, style.Palette.Warning) // no keychain: unusual, said plainly
		default:
			fieldNote(line, note, widgets.MutedColor()).Style(style.SingleLine(true))
		}
		unreadSecretNote(f, "password", f.cfg.Password, "password")
	})
}

// optionalSecretNote says where a password the server may not need is
// kept: unneeded while it is empty, else the keychain entry.
func (f *connForm) optionalSecretNote(a *App, password, account, unneeded string) string {
	switch {
	case password == "":
		return unneeded
	case !a.st.Secrets().Available():
		return "No system keychain is available on this computer to keep it."
	}
	cfg := f.config()
	return keychainNote(trust.KeychainKey(f.formID(a, &cfg), account))
}

// sentinelFields show how the connection logs in to the sentinels, which
// keep credentials of their own, and where their password would be kept.
func (f *connForm) sentinelFields(a *App) {
	fieldRow(span(6, func() {
		f.textField("Sentinel user", &f.cfg.Redis.SentinelUser, "none")
	}), span(6, func() {
		noteFn := func() string {
			_ = f.verSig().Get()
			return f.optionalSecretNote(a, f.cfg.Redis.SentinelPassword, "sentinel-password", "Not needed when the sentinels ask for no password.")
		}
		sheetFieldFor("Sentinel password", "Sentinels may keep a password of their own, apart from the servers'.", nil, func(bind func(ui.Element)) {
			bind(f.focusIf(fieldSentinelPassword, a.keychainInput(&f.bind, &f.cfg.Redis.SentinelPassword, "Sentinel password", "If the sentinels ask for one", noteFn)))
		}).Error(f.fieldErrorFn(fieldSentinelPassword))
		ui.Dynamic(func() {
			_ = f.verSig().Get()
			f.secretFieldNotes(a, "sentinel-password", f.cfg.Redis.SentinelPassword, "sentinel password")
		})
	}))
}

// sshSecretNote says where the SSH passphrase and password would be
// kept, by their keychain accounts.
func (f *connForm) sshSecretNote(a *App) string {
	saved := f.config()
	cfg := f.formID(a, &saved)
	var accounts []string
	if saved.SSH.KeyPassphrase != "" {
		accounts = append(accounts, trust.KeychainKey(cfg, "ssh-passphrase"))
	}
	if saved.SSH.Password != "" {
		accounts = append(accounts, trust.KeychainKey(cfg, "ssh-password"))
	}
	switch {
	case !a.st.Secrets().Available():
		return "Not saved: no system keychain is available on this computer."
	case len(accounts) > 0:
		return keychainNote(accounts...)
	}
	return "Nothing to save: no passphrase or SSH password is typed."
}

// unreadSecretNote says, under a secret's field the user left empty, that
// the keychain could not give the secret saved for it, which an empty
// field keeps.
func unreadSecretNote(f *connForm, name, value, what string) {
	why := f.unread[name]
	if why == nil || value != "" {
		return
	}
	note := "Couldn't read the saved " + what + " from the keychain: " + why.Error() + ". Leave this empty to keep it."
	ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceXS)), style.Align(style.Start)).Children(func() {
		ui.Icon(widgets.IconAlert).Style(style.FontSize(widgets.IconSmall), style.TextColor(style.Palette.Warning), style.Margin(2, 0, 0, 0))
		ui.Text(note).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(style.Palette.Warning), style.Grow(1), style.Shrink(1)).Selectable()
	})
}
