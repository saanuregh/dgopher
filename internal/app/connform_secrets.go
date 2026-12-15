package app

import (
	"cmp"
	"context"
	"errors"
	"net"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/project"
	"dgopher/internal/secretcmd"
	"dgopher/internal/trust"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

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
func (f *connForm) passwordField(a *App, c *ui.Context, cfg *db.Config) {
	engine := cfg.Engine
	source := f.passwordSource()
	label := "Password"
	if connectionFields(engine).Token {
		label = "Token"
	}
	menu := func() {
		sourceMenu(c, label+" from", passwordSourceNames[source], &f.passwordMenu, passwordSourcesOf(engine), passwordSources[source], func(s string) {
			f.source = s
		})
	}
	var live string
	note := f.storageNote(a, cfg)
	sheetField(c, label, "", menu, func() {
		var in ui.Element
		switch source {
		case trust.SourceKeychain:
			placeholder := ""
			if f.unread["password"] != nil && f.cfg.Password == "" {
				placeholder = "Leave empty to keep the saved one"
			}
			in = a.keychainInput(c, &f.cfg.Password, label, placeholder, note)
		case trust.SourceEnv:
			in = ui.TextInput(c, &f.cfg.PasswordEnv).Placeholder("DGOPHER_BILLING_PASSWORD").Font(widgets.MonoFont).FontSize(widgets.TextBody).Label("Variable")
			live = trust.EnvAllowed(cfg)
		case trust.SourceCommand:
			in = ui.TextInput(c, &f.cfg.PasswordCommand).Placeholder(`op read "op://Vault/Billing DB/password"`).Font(widgets.MonoFont).FontSize(widgets.TextBody).Label("Command")
			if cfg.PasswordCommand != "" {
				if _, err := secretcmd.Split(cfg.PasswordCommand); err != nil {
					live = err.Error()
				}
			}
		case trust.SourceAsk:
			asked := ""
			in = ui.TextInput(c, &asked).Placeholder("Asked when you connect").Label(label).Disabled(true)
		case trust.SourceIdentity:
			labels := lists.Map(engine.CloudIdentities(), db.Identity.Label)
			if !slices.Contains(labels, f.identity) {
				f.identity = labels[0] // the engine chosen now takes another
			}
			in = ui.Select(c, &f.identity, labels).Label("Identity")
		}
		f.focusIf(fieldPassword, in)
	}).Error(f.showError(fieldPassword, live))
	switch line := f.passwordNote(a); {
	case line == "":
	case source == trust.SourceKeychain:
		fieldNote(c, line, note, c.Theme().Warning) // no keychain: unusual, said plainly
	default:
		fieldNote(c, line, note, widgets.PaletteOf(c).Muted).SingleLine()
	}
	unreadSecretNote(c, f, "password", f.cfg.Password, "password")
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
func (f *connForm) sentinelFields(a *App, c *ui.Context) {
	fieldRow(c, span(6, func() {
		textField(c, "Sentinel user", &f.cfg.Redis.SentinelUser, "none")
	}), span(6, func() {
		note := f.optionalSecretNote(a, f.cfg.Redis.SentinelPassword, "sentinel-password", "Not needed when the sentinels ask for no password.")
		sheetField(c, "Sentinel password", "Sentinels may keep a password of their own, apart from the servers'.", nil, func() {
			f.focusIf(fieldSentinelPassword, a.keychainInput(c, &f.cfg.Redis.SentinelPassword, "Sentinel password", "If the sentinels ask for one", note))
		}).Error(f.fieldError(fieldSentinelPassword))
		f.secretFieldNotes(a, c, "sentinel-password", f.cfg.Redis.SentinelPassword, "sentinel password")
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

// pinChoices are the TLS row's choices for an engine whose TLS may pin
// the server's certificate (db.ConnectionFields.CertPin): it checks the
// server itself, so TLS is off, verified, or pinned.
var pinChoices = []string{"Off", "Verify", "Pin"}

const (
	pinOff = iota
	pinVerify
	pinPinned
)

// pinRead is "Read from server": the certificate read, to compare and
// use, or why it could not be.
type pinRead struct {
	run     int
	reading bool
	started time.Time
	cert    *db.ServerCertificate
	err     error
	// where is how it was reached, as the question says it; from is the
	// server read, host:port, which a change of either makes stale.
	where, from string
	// focusUse gives Use This Fingerprint the focus as it appears.
	focusUse bool
}

// pinChoice is the choice the TLS row shows. A new connection's follows
// its host, as DuckDB's default does, until the user chooses.
func (f *connForm) pinChoice() int {
	switch {
	case f.tlsPin:
		return pinPinned
	case f.tlsAuto:
		if db.IsLoopbackHost(strings.TrimSpace(f.cfg.Host)) {
			return pinOff
		}
		return pinVerify
	case f.tlsMode() == db.TLSDisable:
		return pinOff
	}
	return pinVerify
}

// pinTLS sets the form's TLS from a choice of pinChoices.
func (f *connForm) pinTLS(choice int) {
	f.tlsAuto, f.tlsPin = false, choice == pinPinned
	f.tls = tlsLabels[db.TLSVerifyFull]
	if choice == pinOff {
		f.tls = tlsLabels[db.TLSDisable]
	}
}

// pinConfig sets cfg's TLS and pin as the form's choice has them, for an
// engine whose TLS may pin; any other keeps no pin.
func (f *connForm) pinConfig(cfg *db.Config) {
	if !connectionFields(cfg.Engine).CertPin {
		cfg.TLSFingerprint = ""
		return
	}
	switch f.pinChoice() {
	case pinOff:
		cfg.TLS, cfg.TLSFingerprint = db.TLSDisable, ""
	case pinVerify:
		cfg.TLS, cfg.TLSFingerprint = db.TLSVerifyFull, ""
	default:
		cfg.TLS = db.TLSVerifyFull
		if fp, err := db.NormalizeFingerprint(cfg.TLSFingerprint); err == nil {
			cfg.TLSFingerprint = fp
		}
	}
	cfg.CAFile, cfg.CertFile, cfg.KeyFile = "", "", ""
}

// pinState is what the TLS row says of a choice.
func pinState(choice int) (note, tip string) {
	switch choice {
	case pinOff:
		return "not encrypted", "Not encrypted."
	case pinVerify:
		return "server checked", "Encrypted, and the server's certificate and host name checked against the system's certificates."
	}
	return "certificate pinned", "Encrypted, and the server's certificate checked against the fingerprint pinned, whatever names or signed it."
}

// pinTLSRow is the TLS row of an engine whose TLS may pin: Off, Verify or
// Pin, and under Pin the fingerprint with Read from server. Verify
// through an SSH tunnel or a proxy says at once why it cannot work: the
// server is reached at 127.0.0.1, which no certificate names.
func (f *connForm) pinTLSRow(a *App, c *ui.Context, cfg *db.Config) {
	choice := f.pinChoice()
	note, tip := pinState(choice)
	problem := f.fieldError(fieldTLS)
	if choice == pinVerify && (cfg.SSH.Enabled || cfg.Proxy.Kind != "") {
		problem = "Through an SSH tunnel or a proxy the server's host name can't be checked. Choose Pin."
	}
	sheetRow(c, rowOf{name: "TLS", note: note, noteTip: tip, control: func() {
		if f.focusIf(fieldTLS, ui.Segmented(c, &choice, pinChoices...).Label("TLS")).Changed() {
			f.pinTLS(choice)
		}
	}, problem: problem})
	if choice == pinPinned {
		fieldsUnder(c, func() { f.pinFields(a, c, cfg) })
	}
}

// pinFields are the pinned certificate's fingerprint, shown in groups of
// eight as the question shows it, Read from server, and what reading it
// found.
func (f *connForm) pinFields(a *App, c *ui.Context, cfg *db.Config) {
	pal := widgets.PaletteOf(c)
	why, busy := "", ""
	if strings.TrimSpace(cfg.Host) == "" {
		why = "Enter the server's host first."
	}
	if f.pinRead.reading {
		busy = "Reading the certificate"
	}
	sheetField(c, "Certificate fingerprint (SHA-256)", "The SHA-256 of the server's certificate: DuckDB trusts the certificate that has it, whatever names or signed it.", nil, func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			f.focusIf(fieldFingerprint, ui.TextInput(c, &f.cfg.TLSFingerprint).Placeholder("64 hex digits, from the server's administrator").
				Font(widgets.MonoFont).FontSize(widgets.TextBody).Label("Certificate fingerprint").Grow(1))
			if widgets.Clicked(ui.Button(c, "Read from server"), cmp.Or(why, busy)) {
				f.askReadServerCertificate(a, *cfg)
			}
		})
	}).Error(f.fieldError(fieldFingerprint))
	r := &f.pinRead
	if r.from != "" && r.from != serverAddress(cfg) {
		*r = pinRead{run: r.run + 1} // read from another server; a read under way is dropped
	}
	switch {
	case why != "":
		fieldNote(c, why, "", pal.Muted)
	case r.reading:
		fieldNote(c, "Reading the certificate "+r.where+"… "+waitedText(time.Since(r.started)), "", pal.Muted)
	case r.err != nil:
		fieldNote(c, "Couldn't read the certificate: "+sentence(r.err.Error()), "", c.Theme().Danger)
	case r.cert != nil:
		f.pinQuestion(a, c, r)
	default:
		if fp, err := db.NormalizeFingerprint(f.cfg.TLSFingerprint); err == nil {
			fieldNote(c, groupHex(fp), "", pal.Muted).Font(widgets.MonoFont)
		}
	}
}

// pinQuestion shows the certificate read, to compare before it is used,
// as an SSH server's key is compared the first time.
func (f *connForm) pinQuestion(a *App, c *ui.Context, r *pinRead) {
	cert := r.cert
	askBox(c, func() {
		ui.Text(c, r.from+" presented this certificate").FontWeight(600)
		ui.Text(c, "Read "+r.where+". Compare it with the one from the server's administrator:").FontSize(widgets.TextSmall)
		ui.Text(c, groupHex(cert.Fingerprint)).Font(widgets.MonoFont).FontSize(widgets.TextSmall).Selectable()
		about := cert.Subject
		if cert.SelfSigned {
			about = "Self-signed · " + about
		}
		ui.Text(c, about+" · expires "+cert.NotAfter.Format("2006-01-02")).FontSize(widgets.TextSmall).TextColor(widgets.PaletteOf(c).Muted)
		ui.Row(c).Gap(6).Margin(2, 0, 0, 0).Children(func() {
			use := widgets.StatusButton(c, "Use This Fingerprint")
			if r.focusUse {
				use.Focus()
				r.focusUse = false
			}
			if widgets.Activated(c, use) {
				f.cfg.TLSFingerprint, f.pinRead = cert.Fingerprint, pinRead{run: r.run + 1}
			}
			if widgets.StatusButton(c, "Copy").Clicked() {
				a.WriteClipboard(cert.Fingerprint)
			}
			if widgets.StatusButton(c, "Cancel").Clicked() {
				f.pinRead = pinRead{run: r.run + 1}
			}
		})
	})
}

// askReadServerCertificate reads the certificate of cfg's server, once
// agreed to where a project file chose its route, as a test asks
// (testConnection): the read sends the SSH or proxy's secrets.
func (f *connForm) askReadServerCertificate(a *App, cfg db.Config) {
	if cn := f.editing; cn != nil && !reconnectNeeded(f.loaded, cfg) {
		if ask, details := a.trustCheck(cn); ask {
			q := &connectFlow{reads: true}
			askAgreement(q, cn, &cfg, details, "Read the certificate of "+cfg.Name+"?")
			q.answer = func() {
				a.trust(cn)
				f.readServerCertificate(a, cfg)
			}
			f.question = q
			return
		}
	}
	f.readServerCertificate(a, cfg)
}

// serverAddress is a connection's server, host:port.
func serverAddress(cfg *db.Config) string {
	return net.JoinHostPort(strings.TrimSpace(cfg.Host), strconv.Itoa(cfg.EffectivePort()))
}

// readServerCertificate reads the certificate cfg's server presents, by
// the route a connect takes, off the main thread.
func (f *connForm) readServerCertificate(a *App, cfg db.Config) {
	run := f.pinRead.run + 1
	where := "directly"
	switch {
	case cfg.SSH.Enabled:
		where = "through " + strings.TrimPrefix(strings.TrimSpace(cfg.SSH.User)+"@"+strings.TrimSpace(cfg.SSH.Host), "@")
	case cfg.Proxy.Kind != "":
		where = "through the proxy"
	}
	f.pinRead = pinRead{run: run, reading: true, started: time.Now(), where: where, from: serverAddress(&cfg)}
	known := a.knownHosts()
	go func() {
		defer host.RecoverBackground(a.Post, a.ShowReport, func() {
			if f.pinRead.run == run {
				f.pinRead.reading, f.pinRead.err = false, errors.New("stopped on an internal error")
			}
		})
		// The SSH tunnel's secrets, as a connect reads them.
		a.loadSecrets(&cfg)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cert, err := db.ReadServerCertificate(ctx, cfg, known)
		a.Post(func() {
			if f.pinRead.run != run {
				return // read again, or put away
			}
			f.pinRead.reading, f.pinRead.err = false, err
			if err == nil {
				f.pinRead.cert, f.pinRead.focusUse = &cert, true
			}
		})
	}()
}

// groupHex is a fingerprint in groups of eight hex digits, as it is read
// out to compare.
func groupHex(s string) string {
	var groups []string
	for len(s) > 8 {
		groups = append(groups, s[:8])
		s = s[8:]
	}
	return strings.Join(append(groups, s), " ")
}
