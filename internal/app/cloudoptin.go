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

	"github.com/egoist/mygo/ui"
)

// cloudMarkLabel names the cloud on the row of a DuckDB file allowed to
// read cloud storage.
const cloudMarkLabel = "Cloud access on"

// cloudOptIn is the question before a DuckDB file may read cloud storage.
type cloudOptIn struct {
	open bool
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
		a.cloudOptIn = &cloudOptIn{open: true, cn: cn}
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
		for _, c := range open {
			a.disconnect(c)
			a.Connect(c, nil)
		}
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

// cloudOptInView draws the question of AskCloudAccess: the file, what it
// will read and who signs it, and where the choice is kept. Cancel has
// the focus, so Enter does not grant it.
func (a *App) cloudOptInView(c *ui.Context) {
	x := a.cloudOptIn
	if x == nil {
		return
	}
	t := c.Theme()
	pal := widgets.PaletteOf(c)
	file, _ := duckDBFile(x.cn)
	if abs, err := filepath.Abs(db.ExpandPath(file)); err == nil {
		file = abs
	}
	title := "Allow cloud access for " + filepath.Base(file) + "?"
	widgets.Dialog(c, &x.open, widgets.DialogMedium, func(panel ui.Element) {
		panel.Role(ui.RoleAlertDialog).Label(title)
		widgets.DialogBody(c, func() {
			widgets.DialogTitle(c, title)
			ui.Text(c, file).Font(widgets.MonoFont).FontSize(widgets.TextSmall).Padding(7, 10).Radius(widgets.RadiusLarge).
				Background(pal.EditorBg).Border(1, t.Border).Selectable()
			ui.Row(c).Gap(8).AlignItems(ui.Start).Padding(10, 12).Radius(widgets.RadiusLarge).
				Background(widgets.TintNotice(t.Warning)).Border(1, t.Warning.Alpha(0.3)).Children(func() {
				ui.Icon(c, widgets.IconAlert).TextColor(t.Warning).FontSize(widgets.IconMedium)
				ui.Text(c, cloudReadsText(credentialNames(x.cn))).Grow(1).Shrink(1)
			})
			ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
				ui.Icon(c, widgets.IconInfo).TextColor(pal.Muted).FontSize(widgets.IconMedium)
				ui.Text(c, "Kept in your own settings for this file only, never in the project. Turn it off from the connection's menu.").
					TextColor(pal.Muted).Grow(1).Shrink(1)
			})
		})
		widgets.DialogActions(c, func() {
			ui.Spacer(c)
			if ui.Button(c, "Cancel").AutoFocus().Clicked() {
				x.open = false
			}
			if widgets.Activated(c, ui.PrimaryButton(c, "Allow and Reconnect")) {
				x.open = false
				a.setCloudAccess(x.cn, true)
			}
		})
	})
	if !x.open && a.cloudOptIn == x {
		a.cloudOptIn = nil
	}
}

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
func (a *App) cloudMark(c *ui.Context, cn *connection.Conn) {
	if file, on := a.CloudAccessFile(cn); file == "" || !on {
		return
	}
	ui.Icon(c, widgets.IconCloud).TextColor(widgets.PaletteOf(c).Muted).FontSize(widgets.IconSmall).
		Label(cloudMarkLabel).Tooltip(cloudMarkLabel + " · turn off in its menu")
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
	if item.Chosen() {
		if on {
			a.setCloudAccess(cn, false)
		} else {
			a.AskCloudAccess(cn)
		}
	}
}
