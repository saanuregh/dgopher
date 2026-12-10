package app

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/netproxy"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// networkSection is how the app reaches the server: TLS, an SSH tunnel
// and a proxy, each a row whose fields open under it once it is on. A
// row says only what its setting makes of it; what the row is for is its
// name's tooltip.
func (a *App) networkSection(c *ui.Context, f *connForm, cfg *db.Config) {
	sectionHeading(c, "Network", nil)
	ui.Column(c).Children(func() {
		if connectionFields(cfg.Engine).CertPin {
			a.pinTLSRow(c, f, cfg)
		} else {
			mode := f.tlsMode()
			tlsShown := db.TLSModes()
			chosen := slices.Index(tlsShown, mode)
			sheetRow(c, rowOf{name: "TLS", note: tlsState(mode), noteTip: tlsExplained(mode), extra: f.clientCertIcon(c), control: func() {
				if f.focusIf(fieldTLS, ui.Segmented(c, &chosen, "Off", "Prefer", "Require", "Verify").Label("TLS")).Changed() {
					f.tls = tlsLabels[tlsShown[chosen]]
				}
			}, problem: f.fieldError(fieldTLS)})
			a.tlsFields(c, f)
		}
		sshNote := ""
		if s := withAlias(*cfg).SSH; s.Enabled && strings.TrimSpace(s.Host) != "" {
			sshNote = strings.TrimPrefix(strings.TrimSpace(s.User)+"@"+strings.TrimSpace(s.Host), "@")
			if s.Alias != "" {
				sshNote = s.Alias + " → " + sshNote
			}
		}
		sheetRow(c, rowOf{name: "SSH tunnel", tip: "Reach the server through an SSH server.", note: sshNote, control: func() {
			ui.Switch(c, &f.cfg.SSH.Enabled).Label("SSH tunnel")
		}})
		if f.cfg.SSH.Enabled {
			a.sshFields(c, f)
		}
		proxyNote := ""
		if p := cfg.Proxy; p.Kind != "" && p.Host != "" {
			proxyNote = userAt("", p.Host, p.Port)
		}
		sheetRow(c, rowOf{name: "Proxy", tip: "The connection goes through it to the server, or to the SSH host when there is one.", note: proxyNote, control: func() {
			ui.Segmented(c, &f.proxy, proxyLabels...).Label("Proxy")
		}})
		if f.proxy != 0 {
			a.proxyFields(c, f)
		}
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
	mono          bool // the note is code, as a command
	extra         func()
	control       func()
	problem       string
}

// sheetRow is a row of the sheet's Safety and Network sections: one
// line, the name at its start and the control at its end, over a
// hairline.
func sheetRow(c *ui.Context, r rowOf) {
	t := c.Theme()
	pal := widgets.PaletteOf(c)
	ui.Column(c).BorderWidth(0, 0, 1, 0).BorderColor(t.Border).PaddingY(3).Children(func() {
		ui.Row(c).Gap(12).AlignItems(ui.Center).MinHeight(30).Children(func() {
			ui.Row(c).Gap(5).AlignItems(ui.Center).MinWidth(networkNameWidth).Shrink(0).Children(func() {
				n := ui.Text(c, r.name).FontWeight(500).SingleLine()
				if r.tip != "" {
					n.Tooltip(r.tip)
				}
				if r.mark {
					ui.Icon(c, widgets.IconInfo).FontSize(widgets.IconSmall).TextColor(pal.Muted).Tooltip(r.tip)
				}
			})
			ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				if r.note != "" {
					n := ui.Text(c, r.note).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine().Shrink(1).Tooltip(cmp.Or(r.noteTip, r.note))
					if r.mono {
						n.Font(widgets.MonoFont)
					}
				}
			})
			if r.extra != nil {
				ui.Row(c).Shrink(0).AlignItems(ui.Center).Children(r.extra)
			}
			ui.Row(c).Shrink(0).Children(r.control)
		})
		if r.problem != "" {
			widgets.FormError(c, r.problem)
		}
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
func (a *App) tlsFields(c *ui.Context, f *connForm) {
	if f.tlsOff() {
		return
	}
	verify := f.tls == tlsLabels[db.TLSVerifyFull]
	wallet := connectionFields(engineByLabel(f.engine)).Wallet
	if !verify && !wallet && !f.clientCertShown() {
		return
	}
	fieldsUnder(c, func() {
		if wallet {
			sheetField(c, "Wallet", "The folder of an Oracle wallet, as Autonomous Database's: TLS trusts its certificates, and logs in with its client certificate. Read from its cwallet.sso.", nil, func() {
				a.walletField(c, &f.cfg.Oracle.Wallet)
			})
		}
		ca := func() {
			ui.Field(c, "CA certificate", func() {
				a.fileField(c, &f.cfg.CAFile, "System certificates", "Choose the CA Certificate")
			})
		}
		cert := func() {
			sheetField(c, "Client certificate", "A PEM certificate the server may ask the connection to log in with.", nil, func() {
				f.focusIf(fieldClientCert, a.fileField(c, &f.cfg.CertFile, "none", "Choose the Client Certificate"))
			}).Error(f.fieldError(fieldClientCert))
		}
		key := func() {
			ui.Field(c, "Client key", func() {
				f.focusIf(fieldClientKey, a.fileField(c, &f.cfg.KeyFile, "the certificate's key, in PEM", "Choose the Client Key"))
			}).Error(f.fieldError(fieldClientKey))
		}
		switch {
		case verify && f.cfg.CertFile != "":
			fieldRow(c, span(12, ca))
			fieldRow(c, span(6, cert), span(6, key))
		case verify:
			fieldRow(c, span(6, ca), span(6, cert))
		case f.cfg.CertFile != "":
			fieldRow(c, span(6, cert), span(6, key))
		case f.clientCertShown():
			fieldRow(c, span(6, cert))
		}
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
// nil while TLS is off.
func (f *connForm) clientCertIcon(c *ui.Context) func() {
	if f.tlsOff() {
		return nil
	}
	return func() {
		shown := f.clientCertShown() || f.tls == tlsLabels[db.TLSVerifyFull]
		if widgets.ToggleIconButtonTip(c, widgets.IconCertificate, "Add a client certificate", "Client certificate…", shown).Clicked() {
			f.showClientCert, f.focus = true, fieldClientCert
		}
	}
}

// networkNameWidth is the room of a network row's name.
const networkNameWidth = 92

// fieldsUnder holds the fields a network row opens, under it.
func fieldsUnder(c *ui.Context, fn func()) {
	ui.Column(c).Gap(8).PaddingY(8).BorderWidth(0, 0, 1, 0).BorderColor(c.Theme().Border).Children(fn)
}

// jumpField is the SSH servers reached before the SSH host.
func (f *connForm) jumpField(c *ui.Context) {
	sheetField(c, "Jump hosts", "SSH servers reached in turn before the SSH host, as ssh -J does; each logs in with the private key or the SSH agent, never the SSH password, and its host key is checked.", nil, func() {
		f.focusIf(fieldSSHJump, ui.TextInput(c, &f.cfg.SSH.Jump).Placeholder("none, or user@jump.example.com").Label("Jump hosts"))
	}).Error(f.fieldError(fieldSSHJump))
}

// keyField is the SSH private key's file.
func (a *App) keyField(c *ui.Context, f *connForm) {
	ui.Field(c, "Key file", func() {
		f.focusIf(fieldSSHKey, a.fileField(c, &f.cfg.SSH.KeyPath, "~/.ssh/id_ed25519", "Choose a Private Key"))
	}).Error(f.fieldError(fieldSSHKey))
}

// walletField is a wallet's folder typed, or chosen by its cwallet.sso.
func (a *App) walletField(c *ui.Context, dir *string) {
	ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
		ui.TextInput(c, dir).Placeholder("~/wallet_mydb").Grow(1).Label("Wallet folder")
		if widgets.IconButton(c, widgets.IconFolder, "Choose the Wallet's cwallet.sso").Clicked() {
			form, start := a.dialogSlots.connForm, db.ExpandPath(*dir)
			if *dir == "" {
				start, _ = os.UserHomeDir()
			}
			widgets.ChoosePath(host.FileDialog(a), mygo.OpenDialogOptions{Title: "Choose the Wallet's cwallet.sso", DefaultPath: start, ShowHiddenFiles: true}, func(chosen string) {
				if a.dialogSlots.connForm == form {
					*dir = filepath.Dir(chosen) // the form's field, while the form is open
				}
			})
		}
	})
}

// fileField is a path typed, or chosen with a button: the dialog starts
// in the folder of the path there, else in ~/.ssh, and shows hidden files.
// It returns the input.
func (a *App) fileField(c *ui.Context, path *string, placeholder, title string) ui.Element {
	var in ui.Element
	ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
		in = ui.TextInput(c, path).Placeholder(placeholder).Grow(1).Label(title)
		if widgets.IconButton(c, widgets.IconFolder, title).Clicked() {
			form, start := a.dialogSlots.connForm, filepath.Dir(db.ExpandPath(*path))
			if *path == "" {
				home, _ := os.UserHomeDir()
				start = filepath.Join(home, ".ssh")
			}
			widgets.ChoosePath(host.FileDialog(a), mygo.OpenDialogOptions{Title: title, DefaultPath: start, ShowHiddenFiles: true}, func(chosen string) {
				if a.dialogSlots.connForm == form {
					*path = chosen // the form's field, while the form is open
				}
			})
		}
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
func (a *App) proxyFields(c *ui.Context, f *connForm) {
	fieldsUnder(c, func() {
		fieldRow(c, span(6, func() {
			ui.Field(c, "Proxy host", func() {
				f.focusIf(fieldProxyHost, ui.TextInput(c, &f.cfg.Proxy.Host).Placeholder("proxy.example.com").Label("Proxy host"))
			}).Error(f.fieldError(fieldProxyHost))
		}), span(2, func() {
			f.portCell(c, fieldProxyPort, &f.proxyPort, "1080", "Proxy port", "proxy port")
		}), span(4, func() {
			ui.Field(c, "User", func() {
				ui.TextInput(c, &f.cfg.Proxy.User).Placeholder("none").Label("Proxy user")
			})
		}))
		fieldRow(c, span(6, func() {
			note := a.optionalSecretNote(f, f.cfg.Proxy.Password, "proxy-password", "Not needed when the proxy asks for no password.")
			ui.Field(c, "Proxy password", func() {
				f.focusIf(fieldProxyPassword, a.keychainInput(c, &f.cfg.Proxy.Password, "Proxy password", "If the proxy asks for one", note))
			}).Error(f.fieldError(fieldProxyPassword))
			a.secretFieldNotes(c, f, "proxy-password", f.cfg.Proxy.Password, "proxy password")
		}))
	})
}
