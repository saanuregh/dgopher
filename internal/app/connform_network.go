package app

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/netproxy"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// networkSection is how the app reaches the server: TLS, an SSH tunnel
// and a proxy, each a row whose fields open under it once it is on. A
// row says only what its setting makes of it; what the row is for is its
// name's tooltip.
func (f *connForm) networkSection(a *App, engine db.Engine) {
	sectionHeading("Network", nil)
	ui.Column().Children(func() {
		if connectionFields(engine).CertPin {
			f.pinTLSRow(a)
		} else {
			tlsShown := db.TLSModes()
			chosenSig := ui.NewSignal(max(0, slices.Index(tlsShown, f.tlsMode())))
			ui.Watch(chosenSig.Get, func(i, _ int) {
				if i >= 0 && i < len(tlsShown) && f.tls != tlsLabels[tlsShown[i]] {
					f.tls = tlsLabels[tlsShown[i]]
					f.onFieldChange()
				}
			})
			ui.Watch(f.verSig().Get, func(_, _ uint64) {
				if i := slices.Index(tlsShown, f.tlsMode()); i >= 0 && chosenSig.Peek() != i {
					chosenSig.Set(i)
				}
			})
			sheetRow(rowOf{
				name:      "TLS",
				noteFn:    func() string { _ = f.verSig().Get(); return tlsState(f.tlsMode()) },
				noteTipFn: func() string { _ = f.verSig().Get(); return tlsExplained(f.tlsMode()) },
				extra:     f.clientCertIcon(),
				control: func() {
					seg := ui.Segmented(chosenSig, "Off", "Prefer", "Require", "Verify").Label("TLS")
					f.focusIf(fieldTLS, seg)
				},
				problemFn: f.fieldErrorFn(fieldTLS),
			})
			f.tlsFields(a, engine)
		}
		sshNoteFn := func() string {
			_ = f.verSig().Get()
			cfg := f.config()
			if s := withAlias(cfg).SSH; s.Enabled && strings.TrimSpace(s.Host) != "" {
				note := strings.TrimPrefix(strings.TrimSpace(s.User)+"@"+strings.TrimSpace(s.Host), "@")
				if s.Alias != "" {
					note = s.Alias + " → " + note
				}
				return note
			}
			return ""
		}
		sheetRow(rowOf{
			name:   "SSH tunnel",
			tip:    "Reach the server through an SSH server.",
			noteFn: sshNoteFn,
			control: func() {
				ui.Switch(bindValue(&f.bind, &f.cfg.SSH.Enabled, nil), "").Label("SSH tunnel")
			},
		})
		ui.Show(func() bool {
			_ = f.verSig().Get()
			return f.cfg.SSH.Enabled
		}, func() {
			f.sshFields(a)
		})
		proxyNoteFn := func() string {
			_ = f.verSig().Get()
			if p := f.config().Proxy; p.Kind != "" && p.Host != "" {
				return userAt("", p.Host, p.Port)
			}
			return ""
		}
		sheetRow(rowOf{
			name:   "Proxy",
			tip:    "The connection goes through it to the server, or to the SSH host when there is one.",
			noteFn: proxyNoteFn,
			control: func() {
				ui.Segmented(bindValue(&f.bind, &f.proxy, nil), proxyLabels...).Label("Proxy")
			},
		})
		ui.Show(func() bool {
			_ = f.verSig().Get()
			return f.proxy != 0
		}, func() {
			f.proxyFields(a)
		})
	})
}

// rowOf is a row of the sheet's Safety and Network sections: its name,
// which tip explains, by an info mark after it when mark is set; what its
// setting makes of it, which noteTip says more of; extra, a small control
// just before its own, as the client certificate's; its control; and
// problem, why its value is refused, under it.
type rowOf struct {
	name, tip     string
	mark          bool
	note, noteTip string
	noteFn        func() string
	noteTipFn     func() string
	mono          bool // the note is code, as a command
	extra         func()
	control       func()
	problem       string
	problemFn     func() string
}

// sheetRow is a row of the sheet's Safety and Network sections: one
// line, the name at its start and the control at its end, over a
// hairline.
func sheetRow(r rowOf) {
	noteGet := r.noteFn
	if noteGet == nil {
		noteGet = func() string { return r.note }
	}
	tipGet := r.noteTipFn
	if tipGet == nil {
		tipGet = func() string { return cmp.Or(r.noteTip, noteGet()) }
	}
	probGet := r.problemFn
	if probGet == nil {
		probGet = func() string { return r.problem }
	}
	ui.Column().Style(style.BorderColor(style.Palette.Border), style.Padding(widgets.PadToolbarY, 0), style.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceMD)), style.Align(style.Center), style.MinHeight(30)).Children(func() {
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceXS)), style.Align(style.Center), style.MinWidth(networkNameWidth), style.NoShrink(true)).Children(func() {
				n := ui.Text(r.name).Style(style.FontWeight(500), style.SingleLine(true))
				if r.tip != "" {
					n.Tooltip(r.tip)
				}
				if r.mark {
					ui.Icon(widgets.IconInfo).Style(style.FontSize(widgets.IconSmall), style.TextColor(widgets.MutedColor())).Tooltip(r.tip)
				}
			})
			ui.Row().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0)).Children(func() {
				ui.Show(func() bool { return noteGet() != "" }, func() {
					n := ui.Text(noteGet).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Shrink(1)).Tooltip(tipGet)
					if r.mono {
						n.Style(style.Font(widgets.MonoFont))
					}
				})
			})
			if r.extra != nil {
				ui.Row().Style(style.NoShrink(true), style.Align(style.Center)).Children(r.extra)
			}
			ui.Row().Style(style.NoShrink(true)).Children(r.control)
		})
		ui.Show(func() bool { return probGet() != "" }, func() {
			widgets.FormError(probGet)
		})
	})
}

// tlsState says what a TLS mode does, as the TLS row shows it in every
// mode: Prefer and Require do not check who the server is.
func tlsState(mode db.TLSMode) string {
	switch mode {
	case db.TLSPrefer:
		return "if offered, not verified"
	case db.TLSRequire:
		return "not verified"
	case db.TLSVerifyFull:
		return "server checked"
	}
	return "not encrypted"
}

// tlsExplained says what a TLS mode does, in a few more words.
func tlsExplained(mode db.TLSMode) string {
	switch mode {
	case db.TLSPrefer:
		return "Encrypted if the server offers it; the server is not verified."
	case db.TLSRequire:
		return "Encrypted, but the server is not verified."
	case db.TLSVerifyFull:
		return "Encrypted, and the server's certificate and host name checked."
	}
	return "Not encrypted."
}

// tlsFields are the files TLS uses, once it is on: the CA certificate
// verifying the server, an Oracle wallet, and a client certificate and
// its key.
func (f *connForm) tlsFields(a *App, engine db.Engine) {
	wallet := connectionFields(engine).Wallet
	type tlsShape struct {
		off, verify, hasCert, showCert bool
	}
	ui.DynamicOn(func() tlsShape {
		_ = f.verSig().Get()
		return tlsShape{
			off:      f.tlsOff(),
			verify:   f.tls == tlsLabels[db.TLSVerifyFull],
			hasCert:  f.cfg.CertFile != "",
			showCert: f.clientCertShown(),
		}
	}, func(sh tlsShape) {
		if sh.off {
			return
		}
		if !sh.verify && !wallet && !sh.showCert {
			return
		}
		fieldsUnder(func() {
			if wallet {
				sheetField("Wallet", "The folder of an Oracle wallet, as Autonomous Database's: TLS trusts its certificates, and logs in with its client certificate. Read from its cwallet.sso.", nil, func() {
					f.walletField(a, &f.cfg.Oracle.Wallet)
				})
			}
			ca := func() {
				ui.Field("CA certificate", func() {
					f.fileField(a, &f.cfg.CAFile, "System certificates", "Choose the CA Certificate")
				})
			}
			cert := func() {
				sheetFieldFor("Client certificate", "A PEM certificate the server may ask the connection to log in with.", nil, func(bind func(ui.Element)) {
					bind(f.focusIf(fieldClientCert, f.fileField(a, &f.cfg.CertFile, "none", "Choose the Client Certificate")))
				}).Error(f.fieldErrorFn(fieldClientCert))
			}
			key := func() {
				ui.Field("Client key", func() {
					f.focusIf(fieldClientKey, f.fileField(a, &f.cfg.KeyFile, "the certificate's key, in PEM", "Choose the Client Key"))
				}).Error(f.fieldErrorFn(fieldClientKey))
			}
			switch {
			case sh.verify && sh.hasCert:
				fieldRow(span(12, ca))
				fieldRow(span(6, cert), span(6, key))
			case sh.verify:
				fieldRow(span(6, ca), span(6, cert))
			case sh.hasCert:
				fieldRow(span(6, cert), span(6, key))
			case sh.showCert:
				fieldRow(span(6, cert))
			}
		})
	})
}

// tlsOff reports whether the form's TLS is off, or not chosen.
func (f *connForm) tlsOff() bool { return f.tls == tlsLabels[db.TLSDisable] || f.tls == "" }

// clientCertShown reports whether the client certificate's fields show
// under a TLS that does not verify: once one is set, asked for, or a
// failure points at them.
func (f *connForm) clientCertShown() bool {
	return f.cfg.CertFile != "" || f.showClientCert || f.errField == fieldClientCert || f.errField == fieldClientKey
}

// clientCertIcon is the TLS row's button that brings out the client
// certificate's fields, while TLS is on: in the accent while they show;
// hidden while TLS is off.
func (f *connForm) clientCertIcon() func() {
	return func() {
		ui.Show(func() bool {
			_ = f.verSig().Get()
			return !f.tlsOff()
		}, func() {
			widgets.ToggleIconButtonTip(widgets.IconCertificate, "Add a client certificate", "Client certificate…", func() bool {
				_ = f.verSig().Get()
				return f.clientCertShown() || f.tls == tlsLabels[db.TLSVerifyFull]
			}).OnClick(func() {
				f.showClientCert, f.focus = true, fieldClientCert
				f.bump()
				f.bumpFocus()
			})
		})
	}
}

// networkNameWidth is the room of a network row's name.
const networkNameWidth = 92

// fieldsUnder holds the fields a network row opens, under it.
func fieldsUnder(fn func()) {
	ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Padding(widgets.PadToolbarX, 0), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 1, 0)).Children(fn)
}

// jumpField is the SSH servers reached before the SSH host.
func (f *connForm) jumpField() {
	sheetFieldFor("Jump hosts", "SSH servers reached in turn before the SSH host, as ssh -J does; each logs in with the private key or the SSH agent, never the SSH password, and its host key is checked.", nil, func(bind func(ui.Element)) {
		in := ui.TextInput(bindValue(&f.bind, &f.cfg.SSH.Jump, nil)).Placeholder("none, or user@jump.example.com").Label("Jump hosts")
		bind(f.focusIf(fieldSSHJump, in))
	}).Error(f.fieldErrorFn(fieldSSHJump))
}

// keyField is the SSH private key's file.
func (f *connForm) keyField(a *App) {
	ui.Field("Key file", func() {
		f.focusIf(fieldSSHKey, f.fileField(a, &f.cfg.SSH.KeyPath, "~/.ssh/id_ed25519", "Choose a Private Key"))
	}).Error(f.fieldErrorFn(fieldSSHKey))
}

// walletField is a wallet's folder typed, or chosen by its cwallet.sso.
func (f *connForm) walletField(a *App, dir *string) {
	ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceXS)), style.Align(style.Center)).Children(func() {
		ui.TextInput(bindValue(&f.bind, dir, nil)).Placeholder("~/wallet_mydb").Style(style.Grow(1)).Label("Wallet folder")
		widgets.IconButton(widgets.IconFolder, "Choose the Wallet's cwallet.sso").OnClick(func() {
			start := db.ExpandPath(*dir)
			if *dir == "" {
				start, _ = os.UserHomeDir()
			}
			widgets.ChoosePath(host.FileDialog(a), mygo.OpenDialogOptions{Title: "Choose the Wallet's cwallet.sso", DefaultPath: start, ShowHiddenFiles: true}, func(chosen string) {
				if a.dialogSlots.connForm.Peek() == f {
					*dir = filepath.Dir(chosen) // the form's field, while the form is open
					f.sync()
				}
			})
		})
	})
}

// fileField is a path typed, or chosen with a button: the dialog starts
// in the folder of the path there, else in ~/.ssh, and shows hidden files.
// It returns the input.
func (f *connForm) fileField(a *App, path *string, placeholder, title string) ui.Element {
	var in ui.Element
	ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceXS)), style.Align(style.Center)).Children(func() {
		in = ui.TextInput(bindValue(&f.bind, path, nil)).Placeholder(placeholder).Label(title).Style(style.Grow(1))
		widgets.IconButton(widgets.IconFolder, title).OnClick(func() {
			start := filepath.Dir(db.ExpandPath(*path))
			if *path == "" {
				home, _ := os.UserHomeDir()
				start = filepath.Join(home, ".ssh")
			}
			widgets.ChoosePath(host.FileDialog(a), mygo.OpenDialogOptions{Title: title, DefaultPath: start, ShowHiddenFiles: true}, func(chosen string) {
				if a.dialogSlots.connForm.Peek() == f {
					*path = chosen // the form's field, while the form is open
					f.sync()
				}
			})
		})
	})
	return in
}

// proxyKinds are the proxy choices of the form, as proxyLabels names them.
var (
	proxyKinds  = []string{"", netproxy.SOCKS5, netproxy.HTTP}
	proxyLabels = []string{"None", "SOCKS5", "HTTP"}
)

// proxyFields show the proxy the connection goes through, and how it
// logs in to it.
func (f *connForm) proxyFields(a *App) {
	fieldsUnder(func() {
		fieldRow(span(6, func() {
			ui.Field("Proxy host", func() {
				in := ui.TextInput(bindValue(&f.bind, &f.cfg.Proxy.Host, nil)).Placeholder("proxy.example.com").Label("Proxy host")
				f.focusIf(fieldProxyHost, in)
			}).Error(f.fieldErrorFn(fieldProxyHost))
		}), span(2, func() {
			f.portCell(fieldProxyPort, &f.proxyPort, func() string { return "1080" }, "Proxy port", "proxy port")
		}), span(4, func() {
			ui.Field("User", func() {
				ui.TextInput(bindValue(&f.bind, &f.cfg.Proxy.User, nil)).Placeholder("none").Label("Proxy user")
			})
		}))
		fieldRow(span(6, func() {
			noteFn := func() string {
				_ = f.verSig().Get()
				return f.optionalSecretNote(a, f.cfg.Proxy.Password, "proxy-password", "Not needed when the proxy asks for no password.")
			}
			ui.Field("Proxy password", func() {
				f.focusIf(fieldProxyPassword, a.keychainInput(&f.bind, &f.cfg.Proxy.Password, "Proxy password", "If the proxy asks for one", noteFn))
			}).Error(f.fieldErrorFn(fieldProxyPassword))
			ui.Dynamic(func() {
				_ = f.verSig().Get()
				f.secretFieldNotes(a, "proxy-password", f.cfg.Proxy.Password, "proxy password")
			})
		}))
	})
}

// The connection form's fields of a document engine: how it finds its
// servers, and how it logs in and reads, beyond Host and Port.

// mongoForm is what the form holds of a document engine beyond its
// config: its more hosts as typed, and its auth mechanism and read
// preference as labels.
type mongoForm struct{ hosts, auth, read string }

// mongoAuthLabels and mongoReadLabels are the choices of
// db.MongoAuthMechanisms and db.MongoReadPreferences, in their order,
// "" named for what it leaves to the server.
var (
	// "Default" alone, closed and open: MyGo's select shows the same
	// words in both, and longer ones are cut; the fields' tooltips say what
	// each default is.
	mongoAuthLabels = mongoChoiceLabels(db.MongoAuthMechanisms, "Default")
	mongoReadLabels = mongoChoiceLabels(db.MongoReadPreferences, "Default")
)

func mongoChoiceLabels(values []string, unset string) []string {
	labels := slices.Clone(values)
	for i, v := range labels {
		if v == "" {
			labels[i] = unset
		}
	}
	return labels
}

// mongoChoice is the value of a label of labels, which values holds at
// its place; a label none has is a value kept as it was (mongoLabel),
// which Save refuses.
func mongoChoice(values, labels []string, label string) string {
	if i := slices.Index(labels, label); i >= 0 {
		return values[i]
	}
	return strings.TrimSuffix(label, notAChoice)
}

// mongoLabel is the label of a value of values. A value none has shows as
// it is, rather than as the default it is not; one that reads as a label,
// as "Default", is marked, so as not to save as that label's value.
func mongoLabel(values, labels []string, value string) string {
	if i := slices.Index(values, value); i >= 0 {
		return labels[i]
	}
	if slices.Contains(labels, value) {
		return value + notAChoice
	}
	return value
}

// notAChoice marks a value of the file that is none of the choices but
// reads as one.
const notAChoice = " (not a choice)"

// loadMongo shows cfg's MongoDB settings in the form.
func (f *connForm) loadMongo(cfg *db.Config) {
	f.mongo.hosts = strings.Join(cfg.Mongo.Hosts, ", ")
	f.mongo.auth = mongoLabel(db.MongoAuthMechanisms, mongoAuthLabels, cfg.Mongo.AuthMechanism)
	f.mongo.read = mongoLabel(db.MongoReadPreferences, mongoReadLabels, cfg.Mongo.ReadPreference)
}

// mongoConfig keeps in cfg the MongoDB settings the form shows, none for
// an engine of another family; a DNS SRV record names the ports, so the
// port typed before it was chosen goes.
func (f *connForm) mongoConfig(cfg *db.Config) {
	if !cfg.Engine.IsDocument() {
		cfg.Mongo = db.MongoConfig{}
		return
	}
	m := &cfg.Mongo
	m.Hosts = nil
	if !m.SRV {
		for h := range strings.FieldsFuncSeq(f.mongo.hosts, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' }) {
			m.Hosts = append(m.Hosts, h)
		}
	} else {
		cfg.Port = 0
	}
	if m.SRV || len(m.Hosts) > 0 {
		m.DirectConnection = false // to one host only
	}
	m.ReplicaSet, m.AuthSource = strings.TrimSpace(m.ReplicaSet), strings.TrimSpace(m.AuthSource)
	m.AuthMechanism = mongoChoice(db.MongoAuthMechanisms, mongoAuthLabels, f.mongo.auth)
	m.ReadPreference = mongoChoice(db.MongoReadPreferences, mongoReadLabels, f.mongo.read)
}

// fillMongo keeps in the form what a pasted URL says of a document
// engine: its MongoDB settings and certificates, which only a MongoDB
// URL names.
func (f *connForm) fillMongo(cfg *db.Config) {
	f.cfg.Mongo = cfg.Mongo
	f.loadMongo(cfg)
	if cfg.CAFile != "" {
		f.cfg.CAFile = cfg.CAFile
	}
	if cfg.CertFile != "" {
		f.cfg.CertFile, f.cfg.KeyFile = cfg.CertFile, cfg.KeyFile
	}
}

// mongoDestination is at, where a connection goes, for a document
// engine: its DNS SRV record's host, or its host and port, then its more
// hosts.
func mongoDestination(cfg *db.Config, at string) string {
	if !cfg.Engine.IsDocument() {
		return at
	}
	if cfg.Mongo.SRV {
		at = cfg.Host + " (DNS SRV)"
	}
	for _, h := range cfg.Mongo.Hosts {
		at += ", " + h
	}
	return at
}

// mongoMoreHosts are a document engine's hosts beside its host; none for
// another engine.
func mongoMoreHosts(cfg *db.Config) []string {
	if !cfg.Engine.IsDocument() {
		return nil
	}
	return cfg.Mongo.Hosts
}

// mongoSRVChoice chooses, for a document engine, whether the servers are
// found by the host's DNS SRV record, as a mongodb+srv:// URL's are, or
// listed.
func mongoSRVChoice(f *connForm) {
	initial := 0
	if f.cfg.Mongo.SRV {
		initial = 1
	}
	chosenSig := ui.NewSignal(initial)
	ui.Watch(chosenSig.Get, func(v, _ int) {
		srv := v == 1
		if f.cfg.Mongo.SRV != srv {
			f.cfg.Mongo.SRV = srv
			f.onFieldChange()
		}
	})
	ui.Watch(f.verSig().Get, func(_, _ uint64) {
		want := 0
		if f.cfg.Mongo.SRV {
			want = 1
		}
		if chosenSig.Peek() != want {
			chosenSig.Set(want)
		}
	})
	ui.Segmented(chosenSig, "Hosts", "DNS SRV").Label("DNS SRV").
		Tooltip("DNS SRV: find the servers by the host's DNS SRV record (mongodb+srv://), as hosted services such as MongoDB Atlas publish them.")
}

// mongoServerFields are a document engine's servers: its host and port,
// its replica set and more hosts, or the host whose DNS SRV record names
// them; and the database.
func mongoServerFields(f *connForm, host, port, database func(), defaultPort int) {
	replicaSet := func() {
		sheetField("Replica set", "The replica set the servers must belong to.", nil, func() {
			ui.TextInput(bindValue(&f.bind, &f.cfg.Mongo.ReplicaSet, nil)).Placeholder("none, or rs0").Label("Replica set")
		})
	}
	if f.cfg.Mongo.SRV {
		// Kept with SRV too, as a mongodb+srv:// URL's replicaSet sets it.
		fieldRow(span(6, host), span(3, replicaSet), span(3, database))
		ui.Text("The record names the servers and their ports.").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
		return
	}
	fieldRow(span(7, host), span(2, port), span(3, replicaSet))
	p := strconv.Itoa(defaultPort)
	fieldRow(span(8, func() {
		sheetField("More hosts", "Other members of the replica set or routers of the cluster: any one that answers is enough.", nil, func() {
			ui.TextInput(bindValue(&f.bind, &f.mongo.hosts, nil)).Placeholder("10.0.0.2:"+p+", 10.0.0.3:"+p).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody)).Label("More hosts")
		})
	}), span(4, database))
}

// mongoLoginFields hold how a document engine's connection logs in and
// chooses the server it reads from, and whether it talks to one server
// alone.
func mongoLoginFields(f *connForm, engine db.Engine) {
	if !engine.IsDocument() {
		return
	}
	fieldRow(span(4, func() {
		sheetField("Auth source", "The database the user is defined in.", nil, func() {
			ui.TextInput(bindValue(&f.bind, &f.cfg.Mongo.AuthSource, nil)).Placeholder("else admin").Label("Auth source")
		})
	}), span(4, func() {
		sheetField("Auth mechanism", "Default: the server's. How the user's password is checked.", nil, func() {
			ui.Select(bindValue(&f.bind, &f.mongo.auth, nil), mongoAuthLabels).Label("Auth mechanism")
		})
	}), span(4, func() {
		sheetField("Read from", "Default: primary. The members of a replica set reads go to; writes always go to the primary.", nil, func() {
			ui.Select(bindValue(&f.bind, &f.mongo.read, nil), mongoReadLabels).Label("Read preference")
		})
	}))
	ui.Show(func() bool {
		_ = f.verSig().Get()
		return !f.cfg.Mongo.SRV && strings.TrimSpace(f.mongo.hosts) == ""
	}, func() {
		ui.Checkbox(bindValue(&f.bind, &f.cfg.Mongo.DirectConnection, nil), "Direct connection: talk to this server alone, not to its replica set")
	})
}
