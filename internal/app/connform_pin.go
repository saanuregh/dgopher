package app

import (
	"cmp"
	"context"
	"net"
	"strconv"
	"strings"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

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
func (a *App) pinTLSRow(c *ui.Context, f *connForm, cfg *db.Config) {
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
		fieldsUnder(c, func() { a.pinFields(c, f, cfg) })
	}
}

// pinFields are the pinned certificate's fingerprint, shown in groups of
// eight as the question shows it, Read from server, and what reading it
// found.
func (a *App) pinFields(c *ui.Context, f *connForm, cfg *db.Config) {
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
				a.askReadServerCertificate(f, *cfg)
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
		a.pinQuestion(c, f, r)
	default:
		if fp, err := db.NormalizeFingerprint(f.cfg.TLSFingerprint); err == nil {
			fieldNote(c, groupHex(fp), "", pal.Muted).Font(widgets.MonoFont)
		}
	}
}

// pinQuestion shows the certificate read, to compare before it is used,
// as an SSH server's key is compared the first time.
func (a *App) pinQuestion(c *ui.Context, f *connForm, r *pinRead) {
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
func (a *App) askReadServerCertificate(f *connForm, cfg db.Config) {
	if cn := f.editing; cn != nil && !reconnectNeeded(f.loaded, cfg) {
		if ask, details := a.trustCheck(cn); ask {
			q := &connectFlow{reads: true}
			askAgreement(q, cn, &cfg, details, "Read the certificate of "+cfg.Name+"?")
			q.answer = func() {
				a.trust(cn)
				a.readServerCertificate(f, cfg)
			}
			f.question = q
			return
		}
	}
	a.readServerCertificate(f, cfg)
}

// serverAddress is a connection's server, host:port.
func serverAddress(cfg *db.Config) string {
	port := cfg.Port
	if port == 0 {
		port = cfg.Engine.DefaultPort()
	}
	return net.JoinHostPort(strings.TrimSpace(cfg.Host), strconv.Itoa(port))
}

// readServerCertificate reads the certificate cfg's server presents, by
// the route a connect takes, off the main thread.
func (a *App) readServerCertificate(f *connForm, cfg db.Config) {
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
		defer host.RecoverBackground(a.Post, a.ShowReport, nil)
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
