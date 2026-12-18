package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/project"
	"dgopher/internal/redact"
	"dgopher/internal/store"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// installExtensions downloads and loads DuckDB extensions; tests replace
// it so as not to download.
var installExtensions = db.InstallExtensions

// extensionUses say what each extension cloud files need is for.
var extensionUses = map[string]string{
	"httpfs": "reads s3://, gs:// and https://; carries Quack",
	"aws":    "signs in through the AWS chain",
	"azure":  "reads az:// and Azure Blob",
	"quack":  "talks to DuckDB servers",
}

// extensionsTimeout bounds a download of extensions and the credentials'
// reload after it, so its dialog cannot wait forever; tests shorten it.
var extensionsTimeout = 10 * time.Minute

// purposeExtensions is the audit's note of the app's own INSTALL.
const purposeExtensions = "to download DuckDB extensions the user agreed to"

type extensionStage int

const (
	extensionsAsking extensionStage = iota
	extensionsDownloading
	extensionsFailed
)

// extensionAsk is the question before DuckDB extensions are downloaded,
// then the download and how it failed.
type extensionAsk struct {
	open  *ui.Signal[bool]
	cn    *connection.Conn
	names []string
	// reason says what needs the extensions; button is the download's.
	reason string
	button string
	// cancel is the label of the button that declines.
	cancel string
	then   func()
	stage  *ui.Signal[extensionStage]
	// connecting is set while the download waits for its connection to
	// open: a failure to open ends it (extensionAsk.view).
	connecting bool
	// step is the index in names of the extension downloading.
	step   *ui.Signal[int]
	stop   context.CancelFunc
	err    error
	errVer *ui.Signal[uint64]
	// details is whether the failure's full text shows.
	details *ui.Signal[bool]
	// beforeConnect: the extensions are a connection's to connect, so they
	// download on a DuckDB of their own, cn's database not open yet, and
	// declined runs when the dialog closes without them.
	beforeConnect bool
	declined      func()
}

// AskExtensions is askExtensions, for the query tab.
func (a *App) AskExtensions(cn *connection.Conn, names []string, verb string, then func()) {
	a.askExtensions(cn, names, verb, then)
}

// askExtensions asks, in one dialog, to download the DuckDB extensions
// names, which cn needs; once they are downloaded and loaded into cn's
// database, the storage credentials skipped for want of them load, and
// then runs. Nothing is asked off DuckDB, nor while another such question is
// open: the error that asked keeps its button to ask again.
func (a *App) askExtensions(cn *connection.Conn, names []string, verb string, then func()) {
	a.askExtensionsAs(cn, names, extensionsReason(verb, len(names)), "Download and "+verb, "Cancel", then)
}

// askExtensionsAs is askExtensions with the question's sentence, reason,
// and its buttons' labels: the download's, and cancel's.
func (a *App) askExtensionsAs(cn *connection.Conn, names []string, reason, button, cancel string, then func()) {
	if len(names) == 0 || a.dialogSlots.extensions.Peek() != nil || a.cloudAccessFor(cn) == nil {
		return
	}
	a.dialogSlots.extensions.Set(&extensionAsk{
		open:    ui.NewSignal(true),
		cn:      cn,
		names:   names,
		reason:  reason,
		button:  button,
		cancel:  cancel,
		then:    then,
		stage:   ui.NewSignal(extensionsAsking),
		step:    ui.NewSignal(0),
		errVer:  ui.NewSignal[uint64](0),
		details: ui.NewSignal(false),
	})
}

// askConnectExtensions asks to download the DuckDB extensions names, which
// cn needs to connect, as a DuckDB server's connection does; then runs
// once they are downloaded, declined when the dialog closes without them.
// It reports false, asking nothing, while another such question is open.
func (a *App) askConnectExtensions(cn *connection.Conn, names []string, then, declined func()) bool {
	if len(names) == 0 || a.dialogSlots.extensions.Peek() != nil {
		return false
	}
	reason := fmt.Sprintf("Connecting to %s needs %d DuckDB extensions that aren't built into DGopher.", cn.Config.Name, len(names))
	if len(names) == 1 {
		reason = "Connecting to " + cn.Config.Name + " needs a DuckDB extension that isn't built into DGopher."
	}
	a.dialogSlots.extensions.Set(&extensionAsk{
		open:          ui.NewSignal(true),
		cn:            cn,
		names:         names,
		reason:        reason,
		button:        "Download and Connect",
		cancel:        "Cancel",
		then:          then,
		stage:         ui.NewSignal(extensionsAsking),
		step:          ui.NewSignal(0),
		errVer:        ui.NewSignal[uint64](0),
		details:       ui.NewSignal(false),
		beforeConnect: true,
		declined:      declined,
	})
	return true
}

func (x *extensionAsk) fail(err error) {
	x.err = err
	x.errVer.Set(x.errVer.Peek() + 1)
	x.stage.Set(extensionsFailed)
}

// downloadExtensions downloads x's extensions off the main thread: before
// a connect, on a DuckDB of its own; else on a connection of its
// connection's DuckDB database apart from the pool (db.DB.Apart): neither a transaction nor a long query of the user's
// holds it up. INSTALL works there even with cloud access off, as DuckDB's
// disabled file systems are not what it downloads with, and LOAD loads
// for the whole database. It stops after extensionsTimeout.
func (a *App) downloadExtensions(x *extensionAsk) {
	x.err = nil
	x.details.Set(false)
	x.step.Set(0)
	x.stage.Set(extensionsDownloading)
	cn := x.cn
	if !x.beforeConnect && cn.Status != connection.StatusConnected {
		a.Connect(cn, func() {
			if a.dialogSlots.extensions.Peek() == x {
				x.connecting = false
				a.downloadExtensions(x)
			}
		})
		switch cn.Status {
		case connection.StatusConnecting:
			x.connecting = true
		case connection.StatusFailed:
			x.fail(errors.New(cn.Err))
		case connection.StatusIdle:
			x.stage.Set(extensionsAsking) // the connect asks something first
		}
		return
	}
	cfg, names, pool := cn.Config, x.names, cn.DB()
	install := func(ctx context.Context, step func(int)) error { return installApart(ctx, pool, names, step) }
	if x.beforeConnect {
		install = func(ctx context.Context, step func(int)) error { return installScratch(ctx, names, step) }
	}
	reload := a.secretReloads(nil)
	ctx, cancel := context.WithTimeout(context.Background(), extensionsTimeout)
	x.stop = cancel
	started := time.Now()
	go func() {
		defer cancel()
		defer host.RecoverBackground(a.Post, a.ShowReport, func() {
			if a.dialogSlots.extensions.Peek() == x {
				x.fail(errors.New("stopped on an internal error"))
			}
		})
		err := install(ctx, func(i int) {
			a.Post(func() {
				if a.dialogSlots.extensions.Peek() == x {
					x.step.Set(i)
				}
			})
		})
		if errors.Is(err, context.DeadlineExceeded) {
			err = fmt.Errorf("the download took longer than %s: %w", extensionsTimeout, err)
		}
		var loaded map[*connection.Conn]string
		var problems []string
		if err == nil {
			loaded, problems = a.reloadSecrets(ctx, reload)
		}
		a.Post(func() {
			var stmts []string
			for _, n := range names {
				stmts = append(stmts, "INSTALL "+n, "LOAD "+n)
			}
			a.Record(&cfg, audit.Event{Kind: audit.KindStatement, Statement: strings.Join(stmts, ";\n"), Purpose: purposeExtensions,
				Rows: -1, DurationMS: time.Since(started).Milliseconds(), Err: err})
			for c, note := range loaded {
				a.Record(&c.Config, audit.Event{Kind: audit.KindConfig, Detail: "DuckDB extensions downloaded" + note})
			}
			if a.dialogSlots.extensions.Peek() != x {
				return // stopped
			}
			if err != nil {
				x.fail(err)
				return
			}
			x.declined = nil
			x.open.Set(false)
			a.dialogSlots.extensions.Clear()
			a.showReloadProblems(problems)
			x.then()
		})
	}()
}

// installApart installs extensions on a connection of d's database apart
// from its pool (installOn).
func installApart(ctx context.Context, d *db.DB, names []string, step func(int)) error {
	if d == nil {
		return errors.New("not connected")
	}
	apart, err := d.Apart()
	if err != nil {
		return err
	}
	defer apart.Close()
	return installOn(ctx, apart, names, step)
}

// installScratch installs extensions on a DuckDB of its own, which shares
// the extensions' folder with every DuckDB of the app's (installOn).
func installScratch(ctx context.Context, names []string, step func(int)) error {
	d, err := db.OpenScratchDuckDB(nil)
	if err != nil {
		return err
	}
	defer d.Close()
	return installOn(ctx, d, names, step)
}

// installOn installs extensions on DuckDB d one at a time, calling step
// with the index of each before it starts.
func installOn(ctx context.Context, d *sql.DB, names []string, step func(int)) error {
	for i, n := range names {
		step(i)
		if err := installExtensions(ctx, d, []string{n}); err != nil {
			return err
		}
	}
	return nil
}

// secretReload is a connected DuckDB connection's cloud access, whose
// credentials load again once an extension they need is there, or they
// change.
type secretReload struct {
	cn    *connection.Conn
	name  string
	pool  *db.DB
	grant *cloudGrant
}

// secretReloads are the connected DuckDB connections with cloud access,
// of project p or of every project when p is nil, read on the main
// thread.
func (a *App) secretReloads(p *project.Project) []secretReload {
	var out []secretReload
	for _, c := range a.conns {
		if p != nil && c.Project != p || c.Status != connection.StatusConnected || c.DB() == nil {
			continue
		}
		if g := a.cloudAccessFor(c); g != nil && g.allowed {
			out = append(out, secretReload{cn: c, name: c.Config.Name, pool: c.DB(), grant: g})
		}
	}
	return out
}

// reloadSecrets loads each connection's storage credentials again, as its
// connect did, on a connection of its DuckDB database apart from the pool
// (db.DB.Apart), so a transaction of the user's neither holds nor undoes
// them: DuckDB's temporary secrets are its database's, so the pool's
// connection has them too, once any transaction open on it ends. The
// app's secrets of credentials gone are dropped, and those a missing
// extension skipped load now. It returns each connection's audit note of
// the credentials it holds, and what failed, without secrets. The
// statements reach the audit's traffic, their secrets hidden, and never
// the history.
func (a *App) reloadSecrets(ctx context.Context, reloads []secretReload) (map[*connection.Conn]string, []string) {
	loaded := map[*connection.Conn]string{}
	var problems []string
	for _, r := range reloads {
		note, err := reloadOn(ctx, r, a.st.Secrets())
		if err != nil {
			problems = append(problems, r.name+": "+err.Error())
		}
		if note != "" {
			loaded[r.cn] = note
		}
	}
	return loaded, problems
}

// reloadOn is reloadSecrets for one connection: its audit note, and what
// failed, its secrets hidden.
func reloadOn(ctx context.Context, r secretReload, sec store.Secrets) (string, error) {
	apart, err := r.pool.Apart()
	if err != nil {
		return "", err
	}
	defer apart.Close()
	access, names := r.grant.access(sec)
	held, err := db.StorageSecrets(ctx, apart)
	if err != nil {
		return "", err
	}
	var errs []error
	for _, n := range held {
		// A credential deleted, or one the connection opened with that
		// the connection apart loaded again as it opened.
		if names[n] == "" {
			// The names are the app's own (dg_ and the ID's letters): they
			// need no quoting.
			if _, err := apart.ExecContext(ctx, "DROP TEMPORARY SECRET IF EXISTS "+n); err != nil {
				errs = append(errs, err)
			}
		}
	}
	for _, stmt := range access.Secrets {
		_, err := apart.ExecContext(ctx, stmt)
		if _, missing := db.MissingExtension(err); err != nil && !missing {
			errs = append(errs, errors.New(redact.Secrets(redact.Error(err.Error(), stmt))))
		}
	}
	return credentialsLoaded(ctx, apart, names), errors.Join(errs...)
}

// showReloadProblems says what a reload of storage credentials could not
// load.
func (a *App) showReloadProblems(problems []string) {
	if len(problems) > 0 {
		a.ShowError("Storage credentials could not be loaded", strings.Join(problems, "\n"))
	}
}

// view builds the extension question, the download, or its
// failure.
func (x *extensionAsk) view(a *App) *ui.Signal[bool] {
	ui.Watch(func() uint64 { return a.TrackConn(x.cn) }, func(_, _ uint64) {
		if x.connecting && x.cn.Status != connection.StatusConnecting {
			// Opened, the download follows; else it ends on the connect's error.
			x.connecting = false
			if x.cn.Status == connection.StatusFailed {
				x.fail(errors.New(x.cn.Err))
			}
		}
	})
	title := func() string {
		if x.stage.Get() == extensionsDownloading {
			return "Downloading DuckDB extensions"
		}
		return "Download DuckDB extensions?"
	}
	widgets.Dialog(x.open, widgets.DialogMedium, func(panel ui.Element) {
		panel.Role(ui.RoleAlertDialog).Label(title)
		ui.DynamicOn(x.stage.Get, func(stage extensionStage) {
			switch stage {
			case extensionsAsking:
				a.extensionsQuestion(x, "Download DuckDB extensions?")
			case extensionsDownloading:
				widgets.DialogBody(func() {
					widgets.DialogTitle("Downloading DuckDB extensions")
					ui.ProgressBar(-1).Style(style.Height(4)).Label("Downloading")
					ui.Text(func() string { return downloadStep(x) }).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
				})
				widgets.DialogActions(func() {
					ui.Spacer()
					ui.Button("Stop").Tooltip("Stop the download").OnClick(func() {
						x.open.Set(false)
					})
				})
			case extensionsFailed:
				widgets.DialogBody(func() {
					keymap.On(keymap.ConfirmDialog, func() {
						a.downloadExtensions(x)
					})
					ui.DynamicOn(x.errVer.Get, func(uint64) {
						if x.err == nil {
							return
						}
						r := widgets.ErrorReport{Title: "Couldn't download " + failedExtension(x), Hint: db.DescribeError(x.err).Hint,
							Detail: redact.Secrets(x.err.Error()), Actions: []widgets.ErrorAction{
								{Label: "Cancel", Run: func() { x.open.Set(false) }},
								{Label: "Retry", Run: func() { a.downloadExtensions(x) }},
							}}
						widgets.ErrorCard(r, x.details, a.WriteClipboard, nil)
					})
				})
			}
		})
	})
	return x.open
}

func (x *extensionAsk) onClose(*App) {
	if x.stop != nil {
		x.stop()
	}
	if x.declined != nil {
		x.declined()
	}
}

// extensionsQuestion is the question's body: each extension with what
// it is for and its size, where they come from, Cancel and the button
// that downloads them.
func (a *App) extensionsQuestion(x *extensionAsk, title string) {
	widgets.DialogBody(func() {
		widgets.DialogTitle(title)
		ui.Text(x.reason)
		ui.Column().Style(style.Radius(widgets.RadiusLarge), style.BorderWidth(1), style.BorderColor(style.Palette.Border)).
			Dividers(style.Rule{Width: 1, Color: style.Palette.Border}).Children(func() {
			for i, n := range x.names {
				ui.Row().Key(i).Style(style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)), style.Gap(widgets.Space(widgets.SpaceMD)), style.Align(style.Center)).Children(func() {
					ui.Text(n).Style(style.FontWeight(style.Bold), style.Width(64))
					ui.Text(extensionUses[n]).Style(style.TextColor(widgets.MutedColor()), style.Grow(1), style.Shrink(1))
					ui.Text(db.ExtensionSize(n)).Style(style.TextColor(widgets.MutedColor()))
				})
			}
		})
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Start)).Children(func() {
			ui.Icon(widgets.IconInfo).Style(style.TextColor(widgets.MutedColor()), style.FontSize(widgets.IconMedium))
			note := "Downloaded once from extensions.duckdb.org to ~/.duckdb/extensions. DuckDB checks their signatures."
			if size := total(x.names, ""); size != "" {
				note = strings.ToUpper(size[:1]) + size[1:] + ", downloaded once from extensions.duckdb.org to ~/.duckdb/extensions. DuckDB checks their signatures."
			}
			ui.Text(note).Style(style.TextColor(widgets.MutedColor()), style.Grow(1), style.Shrink(1))
		})
	})
	widgets.DialogActions(func() {
		ui.Spacer()
		ui.Button(x.cancel).OnClick(func() {
			x.open.Set(false)
		})
		widgets.OnConfirm(ui.PrimaryButton(x.button), func() {
			a.downloadExtensions(x)
		})
	})
}

// extensionsReason says what needs n extensions, by the verb of what
// follows the download.
func extensionsReason(verb string, n int) string {
	what := map[string]string{"Run": "Running this query", "Test": "Testing the credential", "List": "Listing the bucket"}[verb]
	if what == "" {
		what = "This"
	}
	if n == 1 {
		return what + " needs a DuckDB extension that isn't built into DGopher."
	}
	return fmt.Sprintf("%s needs %d DuckDB extensions that aren't built into DGopher.", what, n)
}

// total is the extensions' download size, after prefix: "" when none is
// known, "at least" when only some are.
func total(names []string, prefix string) string {
	mb, unknown := 0, false
	for _, n := range names {
		var size int
		if _, err := fmt.Sscanf(db.ExtensionSize(n), "%d MB", &size); err != nil {
			unknown = true
			continue
		}
		mb += size
	}
	switch {
	case mb == 0:
		return ""
	case unknown:
		return fmt.Sprintf("%sat least %d MB", prefix, mb)
	}
	return fmt.Sprintf("%s%d MB", prefix, mb)
}

// failedExtension names the extension whose INSTALL or LOAD failed, by
// how db.InstallExtensions says it; all of them when it does not.
func failedExtension(x *extensionAsk) string {
	msg := x.err.Error()
	for _, n := range x.names {
		if strings.HasPrefix(msg, "INSTALL "+n+":") || strings.HasPrefix(msg, "LOAD "+n+":") {
			return n
		}
	}
	return strings.Join(x.names, ", ")
}

// downloadStep says which extension is downloading, with its size, and
// which are done.
func downloadStep(x *extensionAsk) string {
	step := x.step.Get()
	n := x.names[step]
	s := "Downloading " + n
	if size := db.ExtensionSize(n); size != "" {
		s += " (" + size + ")"
	}
	if step > 0 {
		s += " · " + strings.Join(x.names[:step], ", ") + " done"
	}
	return s
}
