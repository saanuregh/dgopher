package app

import (
	"cmp"
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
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
func (f *connForm) pinTLSRow(a *App) {
	choiceSig := ui.NewSignal(f.pinChoice())
	ui.Watch(choiceSig.Get, func(ch, prev int) {
		if ch != prev && ch != f.pinChoice() {
			f.pinTLS(ch)
			f.onFieldChange()
		}
	})
	ui.Watch(f.verSig().Get, func(_, _ uint64) {
		if ch := f.pinChoice(); choiceSig.Peek() != ch {
			choiceSig.Set(ch)
		}
	})
	f.markFieldError(fieldTLS)
	problemFn := func() string {
		_ = f.verSig().Get()
		cfg := f.config()
		if f.pinChoice() == pinVerify && (cfg.SSH.Enabled || cfg.Proxy.Kind != "") {
			return "Through an SSH tunnel or a proxy the server's host name can't be checked. Choose Pin."
		}
		return f.fieldError(fieldTLS)
	}
	sheetRow(rowOf{
		name: "TLS",
		noteFn: func() string {
			_ = f.verSig().Get()
			n, _ := pinState(f.pinChoice())
			return n
		},
		noteTipFn: func() string {
			_ = f.verSig().Get()
			_, tip := pinState(f.pinChoice())
			return tip
		},
		control: func() {
			seg := ui.Segmented(choiceSig, pinChoices...).Label("TLS")
			f.focusIf(fieldTLS, seg)
		},
		problemFn: problemFn,
	})
	ui.Show(func() bool {
		_ = f.verSig().Get()
		return f.pinChoice() == pinPinned
	}, func() {
		fieldsUnder(func() { f.pinFields(a) })
	})
}

// pinFields are the pinned certificate's fingerprint, shown in groups of
// eight as the question shows it, Read from server, and what reading it
// found.
func (f *connForm) pinFields(a *App) {
	whyFn := func() string {
		_ = f.verSig().Get()
		if strings.TrimSpace(f.config().Host) == "" {
			return "Enter the server's host first."
		}
		return ""
	}
	busyFn := func() string {
		_ = f.verSig().Get()
		if f.pinRead.reading {
			return "Reading the certificate"
		}
		return ""
	}
	sheetFieldFor("Certificate fingerprint (SHA-256)", "The SHA-256 of the server's certificate: DuckDB trusts the certificate that has it, whatever names or signed it.", nil, func(bind func(ui.Element)) {
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
			in := ui.TextInput(bindValue(&f.bind, &f.cfg.TLSFingerprint, nil)).Placeholder("64 hex digits, from the server's administrator").Label("Certificate fingerprint").Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody), style.Grow(1))
			bind(f.focusIf(fieldFingerprint, in))
			widgets.OnClick(ui.Button("Read from server"), func() string {
				return cmp.Or(whyFn(), busyFn())
			}, func() {
				f.askReadServerCertificate(a, f.config())
			})
		})
	}).Error(f.fieldErrorFn(fieldFingerprint))
	ui.Dynamic(func() {
		_ = f.verSig().Get()
		cfg := f.config()
		r := &f.pinRead
		if r.from != "" && r.from != serverAddress(&cfg) {
			*r = pinRead{run: r.run + 1} // read from another server; a read under way is dropped
		}
		why := ""
		if strings.TrimSpace(cfg.Host) == "" {
			why = "Enter the server's host first."
		}
		switch {
		case why != "":
			fieldNote(why, "", widgets.MutedColor())
		case r.reading:
			pinReadingNote(r.where, r.started)
		case r.err != nil:
			fieldNote("Couldn't read the certificate: "+sentence(r.err.Error()), "", style.Palette.Danger)
		case r.cert != nil:
			f.pinQuestion(a, r)
		default:
			if fp, err := db.NormalizeFingerprint(f.cfg.TLSFingerprint); err == nil {
				fieldNote(groupHex(fp), "", widgets.MutedColor()).Style(style.Font(widgets.MonoFont))
			}
		}
	})
}

func pinReadingNote(where string, started time.Time) {
	c := ui.Current()
	elapsed := func() time.Duration { return max(0, time.Since(started)) }
	d := elapsed()
	label := ui.NewSignal("Reading the certificate " + where + "… " + waitedText(d))
	var cancel func()
	var tick func()
	tick = func() {
		d := elapsed()
		label.Set("Reading the certificate " + where + "… " + waitedText(d))
		cancel = c.After(time.Second-d%time.Second, tick)
	}
	cancel = c.After(time.Second-d%time.Second, tick)
	ui.OnCleanup(func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	})
	ui.Text(label).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
}

// pinQuestion shows the certificate read, to compare before it is used,
// as an SSH server's key is compared the first time.
func (f *connForm) pinQuestion(a *App, r *pinRead) {
	cert := r.cert
	askBox(func() {
		ui.Text(r.from + " presented this certificate").Style(style.FontWeight(600))
		ui.Text("Read " + r.where + ". Compare it with the one from the server's administrator:").Style(widgets.FontSize(widgets.TextSmall))
		ui.Text(groupHex(cert.Fingerprint)).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall)).Selectable()
		about := cert.Subject
		if cert.SelfSigned {
			about = "Self-signed · " + about
		}
		ui.Text(about+" · expires "+cert.NotAfter.Format("2006-01-02")).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Margin(2, 0, 0, 0)).Children(func() {
			use := widgets.StatusButton("Use This Fingerprint")
			if r.focusUse {
				use.AutoFocus()
				r.focusUse = false
			}
			widgets.OnConfirm(use, func() {
				f.cfg.TLSFingerprint, f.pinRead = cert.Fingerprint, pinRead{run: r.run + 1}
				f.sync()
			})
			widgets.StatusButton("Copy").OnClick(func() {
				a.WriteClipboard(cert.Fingerprint)
			})
			widgets.StatusButton("Cancel").OnClick(func() {
				f.pinRead = pinRead{run: r.run + 1}
				f.bump()
			})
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
			f.bump()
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
	f.bump()
	known := a.knownHosts()
	go func() {
		defer host.RecoverBackground(a.Post, a.ShowReport, func() {
			if f.pinRead.run == run {
				f.pinRead.reading, f.pinRead.err = false, errors.New("stopped on an internal error")
				f.bump()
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
			f.bump()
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
