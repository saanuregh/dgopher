package app

import (
	"path/filepath"
	"slices"
	"strings"

	"dgopher/internal/cloudstorage"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/settings"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// cloudMarkLabel names the cloud on the row of a DuckDB file allowed to
// read cloud storage.
const cloudMarkLabel = "Cloud access on"

// cloudOptIn is the question before a DuckDB file may read cloud storage.
type cloudOptIn struct {
	open *ui.Signal[bool]
	cn   *connection.Conn
}

// StorageSigner names the storage credential of cn's project whose scope
// holds url, with its environment, for the safety policy's review of
// writes to cloud files; nil when cn has no cloud access. The
// credentials are read now, on the main thread: the signer may be called
// off it.
func (a *App) StorageSigner(cn *connection.Conn) func(url string) (string, db.Environment, bool) {
	g := a.cloudAccessFor(cn)
	if g == nil || !g.allowed {
		return nil
	}
	creds := g.creds
	return func(url string) (string, db.Environment, bool) {
		c, ok := cloudstorage.Signer(creds, url)
		if !ok {
			return "", "", false
		}
		return c.Name, c.Env, true
	}
}

// CloudAccessFile is the file cn opens when it is a DuckDB file, and
// whether the user allowed it to read cloud storage; "" for an in-memory
// DuckDB, which always may, and for any other engine.
func (a *App) CloudAccessFile(cn *connection.Conn) (string, bool) {
	file, _ := duckDBFile(cn)
	if file == "" {
		return "", false
	}
	return file, a.settings.CloudAccessAllowed(file)
}

// AskCloudAccess asks to let cn's DuckDB file read cloud storage; nothing
// for another connection, or one already allowed.
func (a *App) AskCloudAccess(cn *connection.Conn) {
	if file, on := a.CloudAccessFile(cn); file != "" && !on {
		a.dialogSlots.cloudOptIn.Set(&cloudOptIn{open: ui.NewSignal(true), cn: cn})
	}
}

// setCloudAccess allows cn's DuckDB file to read cloud storage, or takes
// that back, in the user's settings, then reconnects every connection
// open on that file, as the access is set when it opens: once the user
// agrees to what disconnecting loses, as an open transaction. With none
// open, it changes the settings alone.
func (a *App) setCloudAccess(cn *connection.Conn, on bool) {
	file, _ := duckDBFile(cn)
	if file == "" {
		return
	}
	change := func() {
		changed := false
		if on {
			changed = a.settings.AllowCloudAccess(file)
		} else {
			changed = a.settings.RemoveCloudAccess(file)
		}
		if changed {
			a.notifySettingsChanged()
			a.SaveSettings()
		}
	}
	open := a.openOnFile(file)
	if len(open) == 0 {
		change()
		return
	}
	title := "Reconnect " + cn.Config.Name + "?"
	if len(open) > 1 {
		title = "Reconnect " + widgets.Count(len(open), "connection") + " to " + filepath.Base(file) + "?"
	}
	a.requestDisconnect(title, "Reconnect", open, func() {
		change()
		closing := make([]<-chan struct{}, len(open))
		gens := make([]int, len(open))
		for i, c := range open {
			closing[i], gens[i] = a.disconnect(c), c.Generation
		}
		// Every old pool closes before any opens: one left open would
		// keep its reads refused.
		a.afterClosed(closing, func() {
			for i, c := range open {
				if c.Generation == gens[i] { // not deleted or closed meanwhile
					a.Connect(c, nil)
				}
			}
		})
	})
}

// openOnFile are the DuckDB connections, connected or connecting, to the
// file at path, however their paths are written.
func (a *App) openOnFile(path string) []*connection.Conn {
	want := settings.CloudAccessPath(path)
	var out []*connection.Conn
	for _, c := range a.conns {
		f, _ := duckDBFile(c)
		if f == "" || settings.CloudAccessPath(f) != want || c.Status == connection.StatusIdle || c.Status == connection.StatusFailed {
			continue
		}
		out = append(out, c)
	}
	return out
}

// view mounts the question of AskCloudAccess: the file, what it
// will read and who signs it, and where the choice is kept. Cancel has
// the focus, so Enter does not grant it.
func (x *cloudOptIn) view(a *App) *ui.Signal[bool] {
	file, _ := duckDBFile(x.cn)
	if abs, err := filepath.Abs(db.ExpandPath(file)); err == nil {
		file = abs
	}
	title := "Allow cloud access for " + filepath.Base(file) + "?"
	widgets.Dialog(x.open, widgets.DialogMedium, func(panel ui.Element) {
		panel.Role(ui.RoleAlertDialog).Label(title)
		widgets.DialogBody(func() {
			widgets.DialogTitle(title)
			ui.Text(file).Style(
				s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall),
				s.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)), s.Radius(widgets.RadiusLarge),
				s.Background(widgets.EditorBgColor()), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
			).Selectable()
			widgets.Callout(widgets.CalloutWarning, func() {
				ui.Text(cloudReadsText(credentialNames(x.cn)))
			})
			ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Start)).Children(func() {
				ui.Icon(widgets.IconInfo).Style(s.TextColor(widgets.MutedColor()), s.FontSize(widgets.IconMedium))
				ui.Text("Kept in your own settings for this file only, never in the project. Turn it off from the connection's menu.").
					Style(s.TextColor(widgets.MutedColor()), s.Grow(1), s.Shrink(1))
			})
		})
		widgets.DialogActions(func() {
			ui.Spacer()
			ui.Button("Cancel").AutoFocus().OnClick(func() {
				x.open.Set(false)
			})
			widgets.OnConfirm(ui.PrimaryButton("Allow and Reconnect"), func() {
				x.open.Set(false)
				a.setCloudAccess(x.cn, true)
			})
		})
	})
	return x.open
}

func (*cloudOptIn) onClose(*App) {}

// credentialNames are the names of the storage credentials of cn's
// project, which sign its reads once it has cloud access.
func credentialNames(cn *connection.Conn) []string {
	if cn.Project == nil {
		return nil
	}
	var names []string
	for _, c := range cn.Project.StorageCredentials {
		names = append(names, c.Name)
	}
	return names
}

// cloudReadsText says what a DuckDB file allowed cloud access reads, and
// what signs it: the credentials named, and the AWS chain, which signs
// s3:// URLs no credential covers once DuckDB's aws extension is there.
func cloudReadsText(names []string) string {
	signers := append(slices.Clip(names), "your AWS chain, if set up")
	signedBy := signers[len(signers)-1]
	if len(signers) > 1 {
		signedBy = strings.Join(signers[:len(signers)-1], ", ") + " and " + signedBy
	}
	return "Its views and your queries will read https://, s3://, gs:// and az:// URLs, signed by " + signedBy + "."
}

// cloudMark is the cloud at the end of the row of a DuckDB file allowed
// to read cloud storage.
func (a *App) cloudMark(cn *connection.Conn) {
	ui.Show(func() bool {
		a.settingsVer.Get()
		file, on := a.CloudAccessFile(cn)
		return file != "" && on
	}, func() {
		ui.Icon(widgets.IconCloud).Style(s.TextColor(widgets.MutedColor()), s.FontSize(widgets.IconSmall)).
			Label(cloudMarkLabel).Tooltip(cloudMarkLabel + " · turn off in its menu")
	})
}

// cloudAccessItem is the menu item of a DuckDB file's connection that
// turns its cloud access off, or asks to turn it on.
func (a *App) cloudAccessItem(m *ui.Menu, cn *connection.Conn) {
	file, on := a.CloudAccessFile(cn)
	if file == "" {
		return
	}
	m.Separator()
	item := m.Item("Cloud Access").Checked(on)
	if on {
		item.Trailing("on for this file")
	}
	item.OnClick(func() {
		if on {
			a.setCloudAccess(cn, false)
		} else {
			a.AskCloudAccess(cn)
		}
	})
}
