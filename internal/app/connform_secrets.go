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
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// passwordSource is where a connection's password comes from.
type passwordSource int

const (
	sourceKeychain passwordSource = iota
	sourceEnv
	sourceCommand
	sourceAsk
	sourceIdentity // last: offered for an engine that takes a cloud identity's token
)

var passwordSources = []string{"System keychain", "Environment variable", "Command", "Ask every time", "Cloud identity"}

// passwordSourcesOf are the sources an engine's connections may take
// their password from.
func passwordSourcesOf(e db.Engine) []string {
	if e.CloudIdentity() {
		return passwordSources
	}
	return passwordSources[:sourceIdentity]
}

var sshSources = []string{"System keychain", "Command"}

func sourceOf(cfg *db.Config) passwordSource {
	switch {
	case cfg.Identity != "":
		return sourceIdentity
	case cfg.AskPassword:
		return sourceAsk
	case cfg.PasswordCommand != "":
		return sourceCommand
	case cfg.PasswordEnv != "":
		return sourceEnv
	}
	return sourceKeychain
}

// passwordSource is the source the form chose, the keychain when it is
// one the engine chosen now does not offer.
func (f *connForm) passwordSource() passwordSource {
	if !slices.Contains(passwordSourcesOf(engineByLabel(f.engine)), f.source) {
		return sourceKeychain
	}
	return sourceByLabel(f.source)
}

func sourceByLabel(label string) passwordSource {
	for i, l := range passwordSources {
		if l == label {
			return passwordSource(i)
		}
	}
	return sourceKeychain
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
func (a *App) storageNote(f *connForm, cfg *db.Config) string {
	switch f.passwordSource() {
	case sourceEnv:
		name := "the variable above"
		if cfg.PasswordEnv != "" {
			name = "$" + cfg.PasswordEnv
		}
		return "Not stored. Read from " + name + " each time you connect."
	case sourceCommand:
		return "Not stored. The command runs each time you connect, without a shell; on each computer you approve it once, and again whenever it changes. What it prints is never logged or saved."
	case sourceAsk:
		return "Not stored. Asked for on each connect, and kept in memory only until you disconnect."
	case sourceIdentity:
		return "No password: a token of your cloud login, which its command-line tool prints, logs in, made again for new connections as it ages. It goes only over verified TLS: Verify certificate and host."
	}
	if !a.st.Secrets().Available() {
		return "Not saved: no system keychain is available on this computer, so it is asked for on each connect."
	}
	if cfg.Password == "" {
		return "Nothing to save: no password is typed."
	}
	return keychainNote(secretKey(a.formID(f, cfg), "password"))
}

// formID is the connection with the ID it has, or will have once saved.
func (a *App) formID(f *connForm, cfg *db.Config) *db.Config {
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
func sourceMenu(c *ui.Context, label, shown string, open *bool, sources []string, chosen string, choose func(string)) {
	pal := widgets.PaletteOf(c)
	b := widgets.RowButton(c, label, *open).Padding(1, 4)
	b.Children(func() {
		ui.Row(c).Gap(3).AlignItems(ui.Center).Children(func() {
			ui.Text(c, shown).FontSize(widgets.TextSmall).TextColor(pal.Muted)
			ui.Icon(c, widgets.IconDropdown).FontSize(widgets.IconSmall).TextColor(pal.Muted)
		})
	})
	b.PopoverMenuButton(func(m *ui.Menu) {
		for _, s := range sources {
			if m.Item(s).Checked(s == chosen).Chosen() {
				choose(s)
			}
		}
	}, ui.PopoverMenuButtonOptions{At: ui.AnchorBottomEnd, Self: ui.AnchorTopEnd, Open: open})
}

// passwordNote is the one line under the password's field: where it is
// kept, said in full by storageNote.
func (a *App) passwordNote(f *connForm) string {
	switch f.passwordSource() {
	case sourceEnv:
		return "Not stored. Read each time you connect."
	case sourceCommand:
		return "Not stored. Runs without a shell; approved once per computer."
	case sourceAsk:
		return "Kept in memory until you disconnect."
	case sourceIdentity:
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
func (a *App) passwordField(c *ui.Context, f *connForm, cfg *db.Config) {
	engine := cfg.Engine
	source := f.passwordSource()
	menu := func() {
		sourceMenu(c, "Password from", passwordSourceNames[source], &f.passwordMenu, passwordSourcesOf(engine), passwordSources[source], func(s string) {
			f.source = s
		})
	}
	var live string
	note := a.storageNote(f, cfg)
	sheetField(c, "Password", "", menu, func() {
		var in ui.Element
		switch source {
		case sourceKeychain:
			placeholder := ""
			if f.unread["password"] != nil && f.cfg.Password == "" {
				placeholder = "Leave empty to keep the saved one"
			}
			in = a.keychainInput(c, &f.cfg.Password, "Password", placeholder, note)
		case sourceEnv:
			in = ui.TextInput(c, &f.cfg.PasswordEnv).Placeholder("DGOPHER_BILLING_PASSWORD").Font(widgets.MonoFont).FontSize(widgets.TextBody).Label("Variable")
			live = envAllowed(cfg)
		case sourceCommand:
			in = ui.TextInput(c, &f.cfg.PasswordCommand).Placeholder(`op read "op://Vault/Billing DB/password"`).Font(widgets.MonoFont).FontSize(widgets.TextBody).Label("Command")
			if cfg.PasswordCommand != "" {
				if _, err := secretcmd.Split(cfg.PasswordCommand); err != nil {
					live = err.Error()
				}
			}
		case sourceAsk:
			asked := ""
			in = ui.TextInput(c, &asked).Placeholder("Asked when you connect").Label("Password").Disabled(true)
		case sourceIdentity:
			labels := lists.Map(engine.CloudIdentities(), db.Identity.Label)
			if !slices.Contains(labels, f.identity) {
				f.identity = labels[0] // the engine chosen now takes another
			}
			in = ui.Select(c, &f.identity, labels).Label("Identity")
		}
		f.focusIf(fieldPassword, in)
	}).Error(f.showError(fieldPassword, live))
	switch line := a.passwordNote(f); {
	case line == "":
	case source == sourceKeychain:
		fieldNote(c, line, note, c.Theme().Warning) // no keychain: unusual, said plainly
	default:
		fieldNote(c, line, note, widgets.PaletteOf(c).Muted).SingleLine()
	}
	unreadSecretNote(c, f, "password", f.cfg.Password, "password")
}

// optionalSecretNote says where a password the server may not need is
// kept: unneeded while it is empty, else the keychain entry.
func (a *App) optionalSecretNote(f *connForm, password, account, unneeded string) string {
	switch {
	case password == "":
		return unneeded
	case !a.st.Secrets().Available():
		return "No system keychain is available on this computer to keep it."
	}
	cfg := f.config()
	return keychainNote(secretKey(a.formID(f, &cfg), account))
}

// sentinelFields show how the connection logs in to the sentinels, which
// keep credentials of their own, and where their password would be kept.
func (a *App) sentinelFields(c *ui.Context, f *connForm) {
	fieldRow(c, span(6, func() {
		textField(c, "Sentinel user", &f.cfg.Redis.SentinelUser, "none")
	}), span(6, func() {
		note := a.optionalSecretNote(f, f.cfg.Redis.SentinelPassword, "sentinel-password", "Not needed when the sentinels ask for no password.")
		sheetField(c, "Sentinel password", "Sentinels may keep a password of their own, apart from the servers'.", nil, func() {
			f.focusIf(fieldSentinelPassword, a.keychainInput(c, &f.cfg.Redis.SentinelPassword, "Sentinel password", "If the sentinels ask for one", note))
		}).Error(f.fieldError(fieldSentinelPassword))
		a.secretFieldNotes(c, f, "sentinel-password", f.cfg.Redis.SentinelPassword, "sentinel password")
	}))
}

// sshSecretNote says where the SSH passphrase and password would be
// kept, by their keychain accounts.
func (a *App) sshSecretNote(f *connForm) string {
	saved := f.config()
	cfg := a.formID(f, &saved)
	var accounts []string
	if saved.SSH.KeyPassphrase != "" {
		accounts = append(accounts, secretKey(cfg, "ssh-passphrase"))
	}
	if saved.SSH.Password != "" {
		accounts = append(accounts, secretKey(cfg, "ssh-password"))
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
func unreadSecretNote(c *ui.Context, f *connForm, name, value, what string) {
	why := f.unread[name]
	if why == nil || value != "" {
		return
	}
	note := "Couldn't read the saved " + what + " from the keychain: " + why.Error() + ". Leave this empty to keep it."
	ui.Row(c).Gap(5).AlignItems(ui.Start).Children(func() {
		ui.Icon(c, widgets.IconAlert).FontSize(widgets.IconSmall).TextColor(c.Theme().Warning).Margin(2, 0, 0, 0)
		ui.Text(c, note).FontSize(widgets.TextSmall).TextColor(c.Theme().Warning).Selectable().Grow(1).Shrink(1)
	})
}
