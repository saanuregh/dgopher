package app

import (
	"net"
	"strconv"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// kubectlForm is the kubectl port-forward popover: what it asks, and
// what Undo puts back after it wrote the command.
type kubectlForm struct {
	open                                    bool
	context, namespace, target, port, local string
	// freeLocal is the local port offered, free when the popover opened.
	freeLocal int
	// undo is the form as it was before the command was written; nil
	// when there is nothing to undo. setHost is the host it set.
	undo    *kubectlUndo
	setHost string
}

// kubectlUndo is what writing the kubectl command changed.
type kubectlUndo struct {
	onConnect      db.OnConnect
	runBefore      bool
	host, port     string
	readyWithinTxt string
}

// kubectlFirstPort is where the local port offered starts looking.
const kubectlFirstPort = 15432

// kubectlLink opens the popover from the end of the Command's label.
func (a *App) kubectlLink(c *ui.Context, f *connForm) {
	link := widgets.RowButton(c, "kubectl port-forward…", f.kubectl.open).Padding(1, 4).Tooltip("Fill in a kubectl port-forward command")
	link.Children(func() {
		ui.Text(c, "kubectl port-forward…").FontSize(widgets.TextSmall).TextColor(c.Theme().Accent)
	})
	if link.Clicked() && !f.kubectl.open {
		f.kubectl.open = true
		f.kubectl.freeLocal = freePortFrom(kubectlFirstPort)
	}
	ui.Popover(c, link, &f.kubectl.open, func() { a.kubectlPopover(c, f) })
}

// kubectlPopover asks for the service to forward to, shows the command
// it makes and what else it changes, and writes it.
func (a *App) kubectlPopover(c *ui.Context, f *connForm) {
	k := &f.kubectl
	pal := widgets.PaletteOf(c)
	ui.Column(c).Width(400).Padding(14).Gap(10).Children(func() {
		ui.Text(c, "kubectl port-forward").FontWeight(600)
		field := func(label, placeholder string, value *string, mono bool) func() {
			return func() {
				ui.Field(c, label, func() {
					in := ui.TextInput(c, value).Placeholder(placeholder).Label(label)
					if mono {
						in.Font(widgets.MonoFont).FontSize(widgets.TextBody)
					}
				})
			}
		}
		fieldRow(c, span(6, field("Context", "current", &k.context, false)), span(6, field("Namespace", "default", &k.namespace, false)))
		fieldRow(c, span(6, field("Service or pod", "svc/postgres", &k.target, true)),
			span(3, field("Its port", strconv.Itoa(f.remotePort()), &k.port, false)),
			span(3, field("Local port", strconv.Itoa(f.localPort()), &k.local, false)))
		ui.Text(c, f.kubectlLine()).Font(widgets.MonoFont).FontSize(widgets.TextBody).Selectable()
		ui.Text(c, f.kubectlAlso()).FontSize(widgets.TextSmall).TextColor(pal.Muted)
		if w := f.kubectlWarning(); w != "" {
			ui.Text(c, w).FontSize(widgets.TextSmall).TextColor(c.Theme().Warning)
		}
		ui.Row(c).Gap(8).Children(func() {
			ui.Spacer(c)
			if ui.Button(c, "Cancel").Clicked() {
				k.open = false
			}
			why := widgets.When(strings.TrimSpace(k.target) == "", "Name the service or pod to forward to.")
			write := widgets.Unavailable(ui.PrimaryButton(c, "Write Command"), why)
			if why == "" && widgets.Activated(c, write) {
				f.writeKubectl()
				a.Toast("Wrote the command and set Server to 127.0.0.1:"+f.port, "Undo", f.undoKubectl)
			}
		})
	})
}

// remotePort is the service's port the popover forwards to: as typed,
// else the engine's default.
func (f *connForm) remotePort() int {
	return typedPort(f.kubectl.port, engineByLabel(f.engine).DefaultPort())
}

// localPort is the port on this computer the popover forwards from: as
// typed, else the one free when it opened.
func (f *connForm) localPort() int {
	return typedPort(f.kubectl.local, max(f.kubectl.freeLocal, kubectlFirstPort))
}

// kubectlLine is the command the popover writes.
func (f *connForm) kubectlLine() string {
	k := f.kubectl
	words := []string{"kubectl", "port-forward"}
	if c := strings.TrimSpace(k.context); c != "" {
		words = append(words, "--context", c)
	}
	if ns := strings.TrimSpace(k.namespace); ns != "" {
		words = append(words, "-n", ns)
	}
	target := strings.TrimSpace(k.target)
	if target == "" {
		target = "svc/postgres"
	}
	words = append(words, target, strconv.Itoa(f.localPort())+":"+strconv.Itoa(f.remotePort()))
	for i, w := range words {
		if strings.ContainsAny(w, " \t'\"\\$") {
			// As the command's words split again (secretcmd.Split).
			words[i] = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
		}
	}
	return strings.Join(words, " ")
}

// kubectlAlso says what writing the command changes besides it.
func (f *connForm) kubectlAlso() string {
	at := "127.0.0.1:" + strconv.Itoa(f.localPort())
	text := "Also sets Server to " + at
	if host := strings.TrimSpace(f.cfg.Host); host != "" {
		text += " (now " + net.JoinHostPort(host, strconv.Itoa(f.shownPort())) + ")"
	}
	text += ", Keep it running, and Ready when open to " + at + "."
	if f.runBefore && strings.TrimSpace(f.cfg.OnConnect.Before) != "" {
		text = "Replaces the command in Command. " + text
	}
	return text
}

// kubectlWarning says that TLS's check of the server's name fails on
// 127.0.0.1, "" when TLS does not check it.
func (f *connForm) kubectlWarning() string {
	switch {
	case f.cfg.SSH.Enabled:
		return "The SSH tunnel is on, so 127.0.0.1 would be the SSH server's, not this computer's. Turn the tunnel off."
	case f.tls == tlsLabels[db.TLSVerifyFull]:
		return "TLS is set to Verify, which checks the server's name; 127.0.0.1 will not match it. Use Require."
	}
	return ""
}

// shownPort is the form's port, or the engine's default when it is empty.
func (f *connForm) shownPort() int {
	return typedPort(f.port, engineByLabel(f.engine).DefaultPort())
}

// typedPort is the positive port typed in text, else fallback.
func typedPort(text string, fallback int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(text)); err == nil && n > 0 {
		return n
	}
	return fallback
}

// writeKubectl writes the popover's command, kept running and ready when
// its local port opens, and points the server at that port.
func (f *connForm) writeKubectl() {
	k := &f.kubectl
	k.undo = &kubectlUndo{onConnect: f.cfg.OnConnect, runBefore: f.runBefore, host: f.cfg.Host, port: f.port, readyWithinTxt: f.readyWithinText}
	local := strconv.Itoa(f.localPort())
	f.cfg.OnConnect.Before, f.cfg.OnConnect.KeepRunning, f.cfg.OnConnect.ReadyAt = f.kubectlLine(), true, "127.0.0.1:"+local
	f.runBefore = true
	f.cfg.Host, f.port, k.setHost = "127.0.0.1", local, "127.0.0.1"
	k.open = false
	f.focus = fieldBefore
}

// undoKubectl puts back what writeKubectl changed.
func (f *connForm) undoKubectl() {
	u := f.kubectl.undo
	if u == nil {
		return
	}
	f.cfg.OnConnect, f.runBefore, f.cfg.Host, f.port, f.readyWithinText = u.onConnect, u.runBefore, u.host, u.port, u.readyWithinTxt
	f.kubectl.undo, f.kubectl.setHost = nil, ""
}

// hostSetNote is the muted note under Host while it holds what the
// kubectl command set, "" otherwise.
func (f *connForm) hostSetNote() string {
	if f.kubectl.setHost == "" || f.cfg.Host != f.kubectl.setHost {
		return ""
	}
	return "Set by kubectl port-forward"
}

// freePortFrom is the first port from first on that this computer can
// listen on, first itself when none of the next hundred is.
func freePortFrom(first int) int {
	for p := first; p < first+100; p++ {
		l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
		if err == nil {
			l.Close()
			return p
		}
	}
	return first
}
