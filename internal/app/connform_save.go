package app

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/project"
	"dgopher/internal/redact"
	"dgopher/internal/secretcmd"
	"dgopher/internal/trust"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// checkConnForm says what keeps the form's connection from being saved.
func (f *connForm) checkConnForm(a *App, cfg *db.Config) error {
	if !cfg.Engine.IsFile() && hostHoldsURL(cfg.Host) {
		return formError{fieldHost, errHostHoldsURL}
	}
	if err := f.portsProblem(cfg.Engine); err != nil {
		return err
	}
	if err := f.optionsProblem(cfg.Engine); err != nil {
		return err
	}
	if err := f.onConnectProblem(cfg); err != nil {
		return err
	}
	if connectionFields(cfg.Engine).CertPin && f.pinChoice() == pinPinned && cfg.TLSFingerprint == "" {
		// Else saved as Verify, which a self-signed certificate fails.
		return formError{fieldFingerprint, errors.New("enter the certificate's fingerprint, or read it from the server")}
	}
	// Validated as it connects: an SSH host of ~/.ssh/config gives the
	// fields it fills, as the user.
	resolved := *cfg
	if err := resolveSSHAlias(&resolved); err != nil {
		return formError{fieldSSHHost, err}
	}
	if err := validateForm(&resolved); err != nil {
		return err
	}
	if f.project == nil && f.saveIn == "" || f.project != nil && f.project.Err != "" {
		return formError{fieldProject, errors.New("choose the project to keep the connection in")}
	}
	if why := trust.EnvAllowed(cfg); why != "" {
		return formError{fieldPassword, errors.New(why)}
	}
	// Warpgate takes a ticket, a secret, as the user name: kept in the
	// project file, which teammates share, anyone could use it.
	for _, u := range []struct {
		name  string
		field formField
	}{{cfg.User, fieldUser}, {cfg.SSH.User, fieldSSHUser}} {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(u.name)), "ticket-") {
			return formError{u.field, errors.New("this looks like a Warpgate ticket, which is a secret and would be saved in the project file: use your Warpgate user, as alice#target")}
		}
	}
	// Only the form refuses a malformed color: one from a shared file is
	// drawn as the environment's, and does not stop a connect.
	if cfg.Color != "" && !db.ValidColor(cfg.Color) {
		return formError{fieldColor, fmt.Errorf("the color %q is not #rrggbb: choose one", cfg.Color)}
	}
	if trust.PasswordSourceOf(cfg) == trust.SourceEnv && cfg.PasswordEnv == "" {
		return formError{fieldPassword, errors.New("name the environment variable holding the password")}
	}
	for _, cmd := range []struct {
		text  string
		field formField
	}{{cfg.PasswordCommand, fieldPassword}, {cfg.SSH.PasswordCommand, fieldSSHSecret}} {
		if cmd.text == "" {
			continue
		}
		if _, err := secretcmd.Split(cmd.text); err != nil {
			return formError{cmd.field, err}
		}
	}
	if trust.PasswordSourceOf(cfg) == trust.SourceCommand && cfg.PasswordCommand == "" {
		return formError{fieldPassword, errors.New("type the command that prints the password")}
	}
	if cfg.Redis.SentinelPassword != "" && !a.st.Secrets().Available() {
		return formError{fieldSentinelPassword, errors.New("no system keychain is available to keep the sentinels' password")}
	}
	if cfg.Proxy.Password != "" && !a.st.Secrets().Available() {
		return formError{fieldProxyPassword, errors.New("no system keychain is available to keep the proxy's password")}
	}
	return nil
}

func (f *connForm) saveConnForm(a *App, connect bool) {
	cfg := f.config()
	f.seenInputs = fmt.Sprint(f.inputs())
	if err := f.checkConnForm(a, &cfg); err != nil {
		f.refuse(err)
		return
	}
	if cn := f.editing; cn != nil {
		if id, old := strings.TrimSpace(f.id), strings.TrimPrefix(cn.Config.ID, cn.Project.Prefix); id != old {
			if why := a.connIDProblem(cn, id); why != "" {
				f.refuse(formError{fieldID, errors.New(why)})
				return
			}
			a.askRenameConn(cn, old, id, func() {
				// The secrets the form read, under the old ID, moved too.
				f.cfg.ID, f.loaded.ID, f.id = cn.Config.ID, cn.Config.ID, id
				f.saveConnForm(a, connect)
			})
			return
		}
	}
	if f.confirmStatements(a, cfg, func() { f.saveConnForm(a, connect) }) {
		return
	}
	if f.environmentUnchosen(&cfg) {
		f.envAsked = true
		f.refuse(formError{fieldEnvironment, errors.New("Choose the environment of " + destination(cfg) + ".")})
		return
	}
	if f.project == nil {
		if err := f.makeSaveIn(a); err != nil {
			f.refuse(formError{fieldSaveIn, err})
			return
		}
		// The project made changed the form's inputs: a refusal after it,
		// as the keychain's, stays shown.
		f.seenInputs = fmt.Sprint(f.inputs())
	}
	if !a.st.Secrets().Available() && !cfg.Engine.IsFile() && cfg.Password != "" {
		cfg.AskPassword = true
	}
	cn := f.editing
	if cn != nil && cn.Status != connection.StatusIdle && reconnectNeeded(f.loaded, cfg) {
		// The open connection no longer matches: it closes, its tabs wait.
		a.requestDisconnect("Apply the changes to "+cn.Config.Name+"?", "Apply", []*connection.Conn{cn}, func() {
			closed := a.disconnect(cn)
			if file, _ := duckDBFile(cn); file == "" {
				closed = nil // only a DuckDB file hands its old pool back
			}
			f.finishConnForm(a, cfg, connect, closed)
		})
		return
	}
	f.finishConnForm(a, cfg, connect, nil)
}

// destination is where a connection goes: its host and port, and a Redis
// connection's other nodes, through its SSH server if it tunnels; or the
// hosted service and database it names.
func destination(cfg db.Config) string {
	if connectionFields(cfg.Engine).NoHost {
		return hostedSummary(&cfg)
	}
	at := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	if cfg.Engine.IsKeyValue() && strings.TrimSpace(cfg.Redis.Nodes) != "" {
		at += ", " + strings.TrimSpace(cfg.Redis.Nodes)
	}
	at = mongoDestination(&cfg, at)
	if cfg.SSH.Enabled {
		at += " through " + net.JoinHostPort(cfg.SSH.Host, strconv.Itoa(cfg.SSH.Port))
	}
	return at
}

// remote reports whether a connection goes to another machine than this
// one: not a file, a socket or the loopback, nor another node elsewhere.
func remote(cfg *db.Config) bool {
	if cfg.Engine.IsFile() {
		return false
	}
	if connectionFields(cfg.Engine).NoHost {
		return true // a hosted service
	}
	hosts := []string{cfg.Host}
	if cfg.SSH.Enabled {
		hosts = append(hosts, cfg.SSH.Host)
	}
	if cfg.Engine.IsKeyValue() {
		hosts = append(hosts, strings.Split(cfg.Redis.Nodes, ",")...)
	}
	hosts = append(hosts, mongoMoreHosts(cfg)...)
	return slices.ContainsFunc(hosts, func(h string) bool { return !db.IsLocalHost(h) })
}

// reconnectNeeded reports whether an edit changes how the app reaches the
// database, rather than only its ID, name, color or safety prompts.
func reconnectNeeded(old, cfg db.Config) bool {
	strip := func(c db.Config) db.Config {
		c.ID, c.Name, c.Folder, c.Color, c.Env, c.Commit = "", "", "", "", "", ""
		c.StatementTimeout, c.IdleTxTimeout, c.IdleConnectionTimeout, c.KeepAlive = 0, 0, 0, 0
		c.KeySeparator, c.Catalog, c.Cloud = "", nil, nil
		return c
	}
	return !reflect.DeepEqual(strip(old), strip(cfg))
}

// finishConnForm saves the connection and, when connect is set, connects
// it once closed, from disconnect, has closed; at once when it is nil.
func (f *connForm) finishConnForm(a *App, cfg db.Config, connect bool, closed <-chan struct{}) {
	if err := f.project.Writable(); err != nil {
		f.refuse(fmt.Errorf("Could not save %s: %w", project.File, err))
		return
	}
	cn := f.editing
	if cn == nil {
		cfg.ID = a.uniqueConnID(f.project, cfg.Name)
	}
	// A secret the keychain could not read stays as it is, unless its way
	// to sign in is turned off: then it goes, as one read would.
	dropped := map[string]bool{"ssh-password": !f.sshPassword, "ssh-passphrase": !f.sshKey}
	keep := map[string]error{}
	for what, why := range f.unread {
		if !dropped[what] {
			keep[what] = why
		}
	}
	if err := a.saveSecrets(&cfg, !cfg.AskPassword, keep); err != nil {
		f.refuse(fmt.Errorf("Could not save the password in the keychain: %w", err))
		return
	}
	// Secrets are kept for the host they were given for: those of the
	// old destination go, once the new ones are safe.
	if f.editing != nil {
		for _, what := range trust.SecretNames {
			// One the keychain could not read was never moved to the new key.
			if keep[what] != nil && secretValue(&cfg, what) == "" {
				continue
			}
			if trust.KeychainKey(&f.loaded, what) != trust.KeychainKey(&cfg, what) {
				_ = deleteSecretKeys(a.st.Secrets(), &f.loaded, what, trust.KeychainKey(&cfg, what))
			}
		}
	}
	password := cfg.Password
	cfg = withoutSecrets(cfg)
	if cn == nil {
		cn = &connection.Conn{Project: f.project}
		cn.Reset()
		a.conns = append(a.conns, cn)
		a.ensureConnSig(cn)
	}
	untrusted := f.editing != nil && !a.trusted(f.editing)
	cn.Config = cfg
	relabel(cn)
	cn.Changed()
	a.bumpConns()
	// Typed here: the user chose where it goes and what it runs. A
	// connection from the file that is only renamed is not.
	if !untrusted || reconnectNeeded(f.loaded, cfg) {
		a.trust(cn)
	}
	a.saveProject(cn.Project)
	verb := "changed"
	if f.editing == nil {
		verb = "added"
	}
	a.Record(&cfg, audit.Event{Kind: audit.KindConfig, Detail: "connection " + verb + ": " + cfg.Env.Label() + ", " + connectionSummary(&cfg)})
	if !connect {
		f.dismiss.AllowClose()
		f.open.Set(false)
		return
	}
	typed := ""
	if cfg.AskPassword {
		typed = password // typed just now: used once, not kept
	}
	if closed == nil {
		f.connectSaved(a, cn, typed)
		return
	}
	gen := cn.Generation
	a.afterClosed([]<-chan struct{}{closed}, func() {
		if cn.Generation == gen { // not deleted or closed meanwhile
			f.connectSaved(a, cn, typed)
		}
	})
}

// fillFromURL fills the form from the URL or the path in the search box,
// then forgets it, as it may hold a password; one that cannot be read
// stays, with the reason.
func (f *connForm) fillFromURL() {
	if why := f.fillPasted(f.query); why != "" {
		f.urlErr = why
		f.bump()
		return
	}
	f.urlErr, f.query = "", ""
	f.sync()
}

// fillPasted fills the form from text, a URL or a database file's path
// pasted or entered in the search box or in Host. It says why it could
// not, in words that hold none of text, which may hold a password.
func (f *connForm) fillPasted(text string) string {
	err := f.fillFromText(text)
	if err == nil {
		return ""
	}
	why := err.Error()
	if t := strings.TrimSpace(text); t != "" {
		why = strings.ReplaceAll(why, t, "the URL")
	}
	if pw := urlPassword(text); pw != "" {
		why = strings.ReplaceAll(why, pw, "•••")
	}
	return redact.Secrets(why)
}

// urlPassword is the password of a URL's user information, "" for none.
func urlPassword(text string) string {
	_, rest, ok := strings.Cut(text, "://")
	if !ok {
		return ""
	}
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	at := strings.LastIndex(rest, "@")
	if at < 0 {
		return ""
	}
	_, pw, _ := strings.Cut(rest[:at], ":")
	return pw
}

// hostHoldsURL reports whether a host as typed holds a URL, or a user's
// name and password before an @: what the form never keeps as a host.
func hostHoldsURL(host string) bool {
	if strings.Contains(host, "://") {
		return true
	}
	at := strings.Index(host, "@")
	if at < 0 {
		return false
	}
	if slash := strings.Index(host, "/"); slash >= 0 && slash < at {
		return false
	}
	return strings.Contains(host[:at], ":")
}

// errHostHoldsURL refuses a host that holds a URL, without repeating it.
var errHostHoldsURL = errors.New("Host holds a URL: paste it into the search box, or type the host's name.")

// fillFromText fills the form from a URL or a database file's path.
func (f *connForm) fillFromText(text string) error {
	cfg, err := db.ParseURL(text)
	if err != nil {
		return err
	}
	f.fill(&cfg)
	return nil
}

// fill fills the form with where cfg goes and its login, as a URL gives
// them, keeping a name the form has.
func (f *connForm) fill(cfg *db.Config) {
	keepName := f.cfg.Name != ""
	name := f.cfg.Name
	f.cfg.Engine, f.cfg.Host, f.cfg.User, f.cfg.Database = cfg.Engine, cfg.Host, cfg.User, cfg.Database
	if cfg.Password != "" {
		f.cfg.Password = cfg.Password
	}
	if keepName {
		f.cfg.Name = name
	} else {
		f.cfg.Name = cfg.Name
	}
	f.engine, f.preset = cfg.Engine.Label(), nil
	f.port = portText(cfg.Port)
	if cfg.TLS != "" {
		f.tls = tlsLabels[cfg.TLS]
	}
	f.chProtocol = chProtocolOf(cfg)
	f.fillMongo(cfg)
	f.sync()
}

// usableProjects are the projects a connection may be added to.
func (a *App) usableProjects() []*project.Project {
	var out []*project.Project
	for _, p := range a.projects {
		if p.Err == "" {
			out = append(out, p)
		}
	}
	return out
}

// projectLabel names a project in a choice; folders of the same name
// show where they are.
func (a *App) projectLabel(p *project.Project) string {
	if p == nil {
		return ""
	}
	for _, q := range a.projects {
		if q != p && q.Name == p.Name {
			return p.Name + " (" + filepath.Dir(p.Dir) + ")"
		}
	}
	return p.Name
}

func (a *App) projectLabels() []string {
	return lists.Map(a.usableProjects(), a.projectLabel)
}

func (a *App) projectByLabel(label string) *project.Project {
	for _, p := range a.usableProjects() {
		if a.projectLabel(p) == label {
			return p
		}
	}
	return nil
}

// freeProjectFolder is the folder in parent, written with ~ for the home
// folder, of a first project: main, or the first of main-2, main-3… that
// does not exist.
func freeProjectFolder(parent string) string {
	if parent == "" {
		return ""
	}
	for n := 1; ; n++ {
		name := "main"
		if n > 1 {
			name = fmt.Sprintf("main-%d", n)
		}
		if _, err := os.Stat(filepath.Join(parent, name)); err != nil {
			return homeRelative(filepath.Join(parent, name))
		}
	}
}

// homeRelative writes a path under the home folder from ~, as ExpandPath
// reads it back.
func homeRelative(path string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if rel, err := filepath.Rel(home, path); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		return filepath.Join("~", rel)
	}
	return path
}

// saveInDir is the folder Save in names, in full.
func (f *connForm) saveInDir() string {
	dir, _, _ := saveInTarget(f.saveIn)
	return dir
}

// saveInTarget is the folder a Save in path names, in full, and the
// folder it is made in and its name; all "" for none. A separator at its
// end names the same folder.
func saveInTarget(saveIn string) (dir, parent, name string) {
	in := strings.TrimSpace(saveIn)
	if in == "" {
		return "", "", ""
	}
	dir = filepath.Clean(db.ExpandPath(in))
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	return dir, filepath.Dir(dir), filepath.Base(dir)
}

// makeSaveIn makes the project Save in names, as New Project does, and
// keeps the form's connection in it.
func (f *connForm) makeSaveIn(a *App) error {
	_, parent, name := saveInTarget(f.saveIn)
	dir, err := newProjectFolder(parent, name)
	if err != nil {
		return err
	}
	p, err := a.addProject(dir)
	if err != nil {
		return err
	}
	f.project, f.projectSel, f.saveIn = p, a.projectLabel(p), ""
	return nil
}

// adoptAddedProject has a form waiting on Save in keep its connection in
// the project added meanwhile, as by Add Existing Folder.
func (f *connForm) adoptAddedProject(a *App) bool {
	if f.project != nil || f.saveIn == "" {
		return false
	}
	ps := a.usableProjects()
	if len(ps) == 0 {
		return false
	}
	f.project = ps[0]
	if p := a.currentProject(); p != nil && p.Err == "" {
		f.project = p
	}
	f.projectSel, f.saveIn = a.projectLabel(f.project), ""
	return true
}

// saveInField is where a first connection's project goes: a folder made
// on Save, chosen elsewhere, or one that exists, added instead.
func (f *connForm) saveInField(a *App) {
	fullFn := func() string {
		_ = f.verSig().Get()
		return f.saveInDir()
	}
	sheetFieldFor("Save in", "The folder of a new project, made when you save: "+f.saveInDir(), nil, func(bind func(ui.Element)) {
		ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
			in := ui.TextInput(bindValue(&f.bind, &f.saveIn, nil)).Label("Save in").Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody), s.Grow(1)).Tooltip(fullFn)
			bind(f.focusIf(fieldSaveIn, in))
			ui.Button("Choose…").Tooltip("Choose the folder to make the project in").OnClick(func() {
				name := filepath.Base(strings.TrimSpace(f.saveIn))
				opts := mygo.OpenDialogOptions{Title: "Create the Project In", Directory: true, CreateDirectories: true}
				widgets.ChoosePath(host.FileDialog(a), opts, func(path string) {
					if a.dialogSlots.connForm.Peek() == f {
						f.saveIn = homeRelative(filepath.Join(path, name))
						f.sync()
					}
				})
			})
			ui.Button("Add Existing Folder…").Tooltip("List a folder as the project instead, as a Git repository").OnClick(func() {
				a.addExistingProject()
			})
		})
	}).Error(f.fieldErrorFn(fieldSaveIn))
	ui.Text("A new project folder, to keep in Git: connections without passwords, and your .sql files.").
		Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor())).Tooltip(fullFn)
}

// topLevel is the folder choice of the top level: no folder's path
// starts with a /, so none is labeled alike.
const topLevel = "/ (top level)"

// folderField chooses the navigator folder of the form's connection, as
// DBeaver's General page does; shown when its project has folders. A new
// connection moved to another project leaves a folder of the one before.
func folderField(f *connForm) {
	if f.project == nil {
		return
	}
	if f.cfg.Folder != "" && !slices.Contains(f.project.Folders, f.cfg.Folder) {
		f.cfg.Folder = ""
	}
	if len(f.project.Folders) == 0 {
		return
	}
	selFor := func(folder string) string {
		if folder == "" {
			return topLevel
		}
		return folder
	}
	selSig := ui.NewSignal(selFor(f.cfg.Folder))
	ui.Watch(selSig.Get, func(sel, _ string) {
		folder := sel
		if folder == topLevel {
			folder = ""
		}
		if f.cfg.Folder != folder {
			f.cfg.Folder = folder
			f.onFieldChange()
		}
	})
	ui.Watch(f.verSig().Get, func(_, _ uint64) {
		if want := selFor(f.cfg.Folder); selSig.Peek() != want {
			selSig.Set(want)
		}
	})
	ui.Field("Folder", func() {
		ui.Select(selSig, slices.Concat([]string{topLevel}, f.project.Folders)).Label("Folder")
	}).Tooltip("Where it shows in the navigator.")
}
