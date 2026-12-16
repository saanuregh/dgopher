package app

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/trust"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// connForm edits a connection.
type connForm struct {
	open     *ui.Signal[bool]
	ver      *ui.Signal[uint64]
	focusVer *ui.Signal[uint64]
	bind     fieldBinder
	editing  *connection.Conn // nil for a new connection
	cfg      db.Config
	// id is the edited connection's ID, without the project's prefix.
	id string

	engine string
	preset *connectionPreset // the one the form was filled in from, nil for none
	// foundIn names every place a found local database was read from
	// (openFoundConnection), "" for a connection not found.
	foundIn    string
	port       string
	env        int
	tls        string
	commit     string
	redisMode  int // an index of redisModes
	chProtocol int // an index of chProtocols
	proxy      int // an index of proxyKinds
	proxyPort  string
	mongo      mongoForm

	// envChosen is set once the user picks the environment in the form,
	// even the one shown; envAsked, once a save asked them to.
	envChosen, envAsked bool

	project    *project.Project // where a new connection goes
	projectSel string           // its label in the project choice
	// saveIn is the folder of the project a first connection makes, as
	// typed, while there is none to keep it in.
	saveIn   string
	source   string // where the password comes from: a passwordSources label
	identity string // the cloud identity's label, when the source is one
	// formWidth is the width the form's content has in the window, for
	// what lays itself out by it.
	formWidth float32
	dismiss   widgets.DismissGuard

	loaded db.Config // the connection as it was, secrets included

	// passwordMenu is whether the menu of the password's sources shows.
	passwordMenu bool
	// colorPicker shows the picker of a color of the user's own.
	colorPicker bool

	// showClientCert shows the client certificate's field under a TLS
	// that does not verify, where it is offered by a button.
	showClientCert bool
	// tlsPin: TLS pins the server's certificate, of an engine whose TLS
	// may (pinTLSRow); tlsAuto: a new connection's TLS follows its host
	// until the user chooses, as DuckDB's does.
	tlsPin, tlsAuto bool
	pinRead         pinRead

	// unread are why the keychain failed to give secrets, by trust.SecretNames
	// name: left empty, those are kept as they are.
	unread map[string]error

	kubectl kubectlForm
	// warpgate is the Warpgate popover of the Server heading.
	warpgate warpgateForm
	// teleport is the tsh proxy db popover of the Command's label.
	teleport teleportForm

	onConnectForm
	connFormTest
	connFormSSH
	connFormSearch
	connFormOptions
	connFormValidation
}

// connFormTest holds the route test and Save-and-Connect run state.
type connFormTest struct {
	testing    bool
	testResult string
	testOK     bool
	// testServer is the server the test found, when it is another engine
	// than the form's, for the form to switch to.
	testServer identifiedServer
	// testRun counts the tests run: a result of one stopped or replaced
	// is dropped. testCancel stops the one running.
	testRun    int
	testCancel context.CancelFunc
	// testStopped is set when the user stopped the last test; testStale,
	// when a change dropped its result.
	testStopped, testStale bool
	// testStage is the stage the running test reached, and testStarted
	// when each began.
	testStage   db.ConnectStage
	testStarted map[db.ConnectStage]time.Time
	// testEnded is when the last test or connect ended; testErr why it
	// failed, nil when it passed; testTLS whether the store it opened used
	// TLS (db.Store.TLSState).
	testEnded time.Time
	testErr   error
	// testReason is what the server said of testErr as it failed, as
	// Teleport refusing a one-time code (failureReason); "" for nothing.
	testReason  string
	testTLS     string
	testVersion string
	// testAfter is how the test's Run after command went, and
	// testAfterErr why it failed; testReused is set when the test used
	// the open connection's Run before command instead of starting one.
	testAfter    hopShown
	testAfterErr error
	testReused   bool
	// testAfterSkipped is set when Run after did not run, as the
	// connection tested is open.
	testAfterSkipped bool
	// question is what the test asks before it runs, or before it runs
	// again, on the route: the agreement, a password, a new host key.
	question *connectFlow
	// testPrompt shows what the server asks the test while it connects
	// (flowPrompt), nil when it asks nothing.
	testPrompt *connectFlow
	// connecting is the connection Save and Connect saved and connects,
	// on the route; saved is set once the form saved its connection in
	// place, which Close then leaves.
	connecting *connection.Conn
	saved      bool
}

// connFormSSH holds the SSH tunnel section's form fields and menus.
type connFormSSH struct {
	sshPort   string
	sshSource string // where the SSH secret comes from: keychain or command
	// sshKey, sshPassword and sshJump are the SSH tunnel's ways to sign
	// in ticked, beside its agent (cfg.SSH.UseAgent): a key file, a
	// password and jump hosts. What a way off holds is not saved.
	sshKey, sshPassword, sshJump bool
	// aliasMenu shows the menu of the hosts of ~/.ssh/config; aliasSeen
	// is the host of it last resolved.
	aliasMenu bool
	aliasSeen aliasMemo
	// sshSecretMenu is whether the menu of the SSH secrets' sources shows.
	sshSecretMenu bool
}

// connFormSearch holds the engine list's search/URL paste state.
type connFormSearch struct {
	// query is the engine list's search box: a filter of the engines, or a
	// URL or a file's path to fill the form from; urlErr, why the last one
	// could not be, and hostURLErr, why a URL pasted in Host could not.
	query, urlErr, hostURLErr string
	// hostBeforeURL is Host as it was before a URL came into it, which a
	// URL that cannot be read gives back.
	hostBeforeURL string
	// showList shows the engine list while editing, or in a window too
	// narrow for it, once Change engine is pressed.
	showList bool
	// focusSearch puts the focus in the search box in the next frame.
	focusSearch bool
}

// connFormOptions holds the Options section's disclosure and text boxes.
type connFormOptions struct {
	// optionsOpen shows the Options section's settings.
	optionsOpen bool
	// The Options' boxes, as typed: the statement timeout and the
	// keep-alive in seconds, the idle limits in minutes or "never", each
	// empty for its default; and whether the idle limits' menus show.
	timeoutText, keepAliveText, idleText, idleConnText string
	idleTxMenu, idleConnMenu                           bool
}

// connFormValidation holds refusal, focus, input tracking, and file stat cache.
type connFormValidation struct {
	// err is why the form was refused, about the field errField, or about
	// none: errShown is set when its field is mounted on screen, which the
	// line over the buttons then does not repeat.
	err         string
	errField    formField
	errShown    bool
	shownFields map[formField]int
	// focus is the field to give the focus to in the next frame.
	focus formField
	// seenInputs are the inputs as the last frame saw them, to tell a
	// change, which drops a test's result and a refusal.
	seenInputs string
	// fileErr caches fileError()'s os.Stat result for fileStatTTL, keyed
	// by (path, engine, readOnly).
	fileErr fileErrCache
	// now overrides time.Now for fileErr TTL tests; nil uses time.Now.
	now func() time.Time
}

type fileErrCache struct {
	path      string
	engine    string
	readOnly  bool
	checkedAt time.Time
	err       string
}

var commitLabels = []string{"Default (manual on production)", "Auto-commit", "Manual commit"}
var commitModes = []db.CommitMode{db.CommitDefault, db.CommitAuto, db.CommitManual}

// redisModes are the ways a Redis connection reaches its data, as the
// form offers them, with their labels.
var redisModes = []db.RedisMode{db.RedisStandalone, db.RedisCluster, db.RedisSentinel}
var redisModeLabels = []string{"Single server", "Cluster", "Sentinel"}

// chProtocols are the protocols a ClickHouse connection may talk, as the
// form offers them, with their labels.
var chProtocols = []db.ClickHouseProtocol{db.ClickHouseNative, db.ClickHouseHTTP}
var chProtocolLabels = []string{"Native", "HTTP"}

// chProtocolOf is the chProtocols index of the protocol cfg talks.
func chProtocolOf(cfg *db.Config) int {
	if cfg.UsesHTTP() {
		return 1
	}
	return 0
}

var tlsLabels = map[db.TLSMode]string{
	db.TLSDisable:    "Off",
	db.TLSPrefer:     "Prefer (unverified)",
	db.TLSRequire:    "Require (unverified)",
	db.TLSVerifyFull: "Verify certificate and host",
}

func engineByLabel(label string) db.Engine {
	for _, e := range db.Engines() {
		if e.Label() == label {
			return e
		}
	}
	return db.Postgres
}

// openConnForm edits a connection, or makes a new one in the current
// project; without a project, in a new one, made on Save (saveIn).
func (a *App) openConnForm(cn *connection.Conn) {
	f := &connForm{
		open:     ui.NewSignal(true),
		ver:      ui.NewSignal[uint64](0),
		focusVer: ui.NewSignal[uint64](0),
		editing:  cn,
		project:  a.currentProject(),
	}
	f.bind.onSet = f.onFieldChange
	if cn != nil {
		f.project = cn.Project
		f.cfg = cn.Config
		f.id = strings.TrimPrefix(cn.Config.ID, cn.Project.Prefix)
		// The password shows only from the keychain: one from a variable
		// must not end up there if the source changes.
		loaded := cn.Config
		f.unread = a.loadSecrets(&loaded)
		f.cfg.SSH.Password, f.cfg.SSH.KeyPassphrase = loaded.SSH.Password, loaded.SSH.KeyPassphrase
		f.cfg.Redis.SentinelPassword = loaded.Redis.SentinelPassword
		f.cfg.Proxy.Password = loaded.Proxy.Password
		if trust.PasswordInKeychain(&f.cfg) {
			f.cfg.Password = loaded.Password
		}
	} else {
		f.cfg = db.Config{Engine: db.Postgres, Host: "localhost", User: "postgres", Env: db.Development, TLS: db.TLSPrefer}
	}
	if f.project != nil && f.project.Err != "" {
		f.project = nil
	}
	if f.project == nil {
		if ps := a.usableProjects(); len(ps) > 0 {
			f.project = ps[0]
		}
	}
	f.projectSel = a.projectLabel(f.project)
	if f.project == nil {
		f.saveIn = freeProjectFolder(defaultProjectsFolder())
	}
	f.timeoutText, f.keepAliveText = secondsText(f.cfg.StatementTimeout), secondsText(f.cfg.KeepAlive)
	f.idleText, f.idleConnText = idleLimitText(f.cfg.IdleTxTimeout), idleLimitText(f.cfg.IdleConnectionTimeout)
	f.source = passwordSources[trust.PasswordSourceOf(&f.cfg)]
	f.identity = db.IdentityAWS.Label()
	if f.cfg.Identity != "" {
		f.identity = f.cfg.Identity.Label()
	}
	f.redisMode = max(0, slices.Index(redisModes, f.cfg.Redis.Mode))
	f.chProtocol = chProtocolOf(&f.cfg)
	f.loadMongo(&f.cfg)
	f.sshSource = sshSources[0]
	if f.cfg.SSH.PasswordCommand != "" {
		f.sshSource = sshSources[1]
	}
	f.initSSHChips()
	f.initOnConnect()
	f.engine = f.cfg.Engine.Label()
	f.port, f.sshPort = portText(f.cfg.Port), portText(f.cfg.SSH.Port)
	f.proxy = max(0, slices.Index(proxyKinds, f.cfg.Proxy.Kind))
	f.proxyPort = portText(f.cfg.Proxy.Port)
	f.env = max(0, slices.Index(db.Environments(), f.cfg.Env))
	// A new connection's TLS, or one saved unset, follows its host where
	// the engine decides it so (pinChoice).
	f.tlsPin, f.tlsAuto = f.cfg.TLSFingerprint != "", cn == nil || f.cfg.TLS == ""
	if f.cfg.TLS == "" {
		f.cfg.TLS = db.TLSDisable
	}
	f.tls = tlsLabels[f.cfg.TLS]
	f.commit = commitLabels[max(0, slices.Index(commitModes, f.cfg.Commit))]
	if cn != nil {
		f.loaded = f.config()
		f.focus = firstField(f.cfg.Engine)
	} else {
		f.focusSearch = true
	}
	f.followInputs()
	a.dialogSlots.connForm.Set(f)
}

// firstField is the first field of an engine's form.
func firstField(e db.Engine) formField {
	if e.IsFile() || connectionFields(e).NoHost {
		return fieldDatabase
	}
	return fieldHost
}

// textField is a labeled text input with a placeholder.
func (f *connForm) textField(label string, value *string, placeholder string) *ui.FieldElement {
	return ui.Field(label, func() { ui.TextInput(bindValue(&f.bind, value, nil)).Placeholder(placeholder).Label(label) })
}

// portText shows a port in the form, empty when unset.
func portText(port int) string {
	if port > 0 {
		return strconv.Itoa(port)
	}
	return ""
}

// tlsMode is the TLS mode chosen, "" for none.
func (f *connForm) tlsMode() db.TLSMode {
	for mode, label := range tlsLabels {
		if label == f.tls {
			return mode
		}
	}
	return ""
}

// config returns the connection the form describes.
func (f *connForm) config() db.Config {
	cfg := f.cfg
	cfg.Engine = engineByLabel(f.engine)
	cfg.Port, _ = strconv.Atoi(strings.TrimSpace(f.port))
	cfg.SSH.Port, _ = strconv.Atoi(strings.TrimSpace(f.sshPort))
	cfg.Env = db.Environments()[f.env]
	if mode := f.tlsMode(); mode != "" {
		cfg.TLS = mode
	}
	cfg.Commit = commitModes[max(0, slices.Index(commitLabels, f.commit))]
	cfg.Name = strings.TrimSpace(cfg.Name)
	cfg.Host = strings.TrimSpace(cfg.Host)
	// A box that holds no value saves its default; Save refuses it first.
	cfg.StatementTimeout, _ = secondsValue(f.timeoutText)
	cfg.KeepAlive, _ = secondsValue(f.keepAliveText)
	if connectionFields(cfg.Engine).KeepsAlive {
		cfg.KeepAlive = 0 // the protocol's own heartbeat keeps it
	}
	cfg.IdleTxTimeout, _ = idleLimitValue(f.idleText)
	cfg.IdleConnectionTimeout, _ = idleLimitValue(f.idleConnText)
	// Only the chosen source is kept: a password typed, then a switch to
	// a command, is not saved.
	cfg.AskPassword = false
	source := f.passwordSource()
	if source != trust.SourceIdentity {
		cfg.Identity, cfg.IdentityRegion, cfg.IdentityProfile = "", "", ""
	}
	if !cfg.Engine.ClearTextPassword() {
		cfg.ClearTextPassword = false
	}
	if !cfg.Engine.OffersCancelChoice() {
		cfg.CancelWith = db.CancelByRequest
	}
	switch source {
	case trust.SourceKeychain:
		cfg.PasswordEnv, cfg.PasswordCommand = "", ""
	case trust.SourceEnv:
		cfg.Password, cfg.PasswordCommand = "", ""
		cfg.PasswordEnv = strings.TrimSpace(cfg.PasswordEnv)
	case trust.SourceCommand:
		cfg.Password, cfg.PasswordEnv = "", ""
		cfg.PasswordCommand = strings.TrimSpace(cfg.PasswordCommand)
	case trust.SourceAsk:
		cfg.Password, cfg.PasswordEnv, cfg.PasswordCommand = "", "", ""
		cfg.AskPassword = true
	case trust.SourceIdentity:
		cfg.Password, cfg.PasswordEnv, cfg.PasswordCommand, cfg.ClearTextPassword = "", "", "", false
		ids := cfg.Engine.CloudIdentities()
		cfg.Identity = ids[max(0, slices.IndexFunc(ids, func(i db.Identity) bool { return i.Label() == f.identity }))]
		cfg.IdentityRegion, cfg.IdentityProfile = strings.TrimSpace(cfg.IdentityRegion), strings.TrimSpace(cfg.IdentityProfile)
		if cfg.Identity != db.IdentityAWS {
			cfg.IdentityRegion, cfg.IdentityProfile = "", ""
		}
	}
	if f.sshSource == sshSources[1] {
		cfg.SSH.Password, cfg.SSH.KeyPassphrase = "", ""
		cfg.SSH.PasswordCommand = strings.TrimSpace(cfg.SSH.PasswordCommand)
	} else {
		cfg.SSH.PasswordCommand = ""
	}
	// Only the ways to sign in ticked are kept: nothing is saved that the
	// form does not show.
	if !f.sshKey {
		cfg.SSH.KeyPath, cfg.SSH.KeyPassphrase = "", ""
	}
	if !f.sshPassword {
		cfg.SSH.Password = ""
	}
	if !f.sshKey && !f.sshPassword {
		cfg.SSH.PasswordCommand = "" // prints neither
	}
	if !f.sshJump {
		cfg.SSH.Jump = ""
	}
	noHost := connectionFields(cfg.Engine).NoHost
	if cfg.Name == "" {
		switch {
		case cfg.Engine.IsFile():
			cfg.Name = baseName(cfg.Database)
		case noHost:
			cfg.Name = cmp.Or(strings.TrimSpace(cfg.Database), cfg.Engine.Label())
		case cfg.Host != "" && !hostHoldsURL(cfg.Host):
			cfg.Name = cfg.Host
		}
	}
	if cfg.Engine.IsFile() {
		cfg.Host, cfg.Port, cfg.User, cfg.SSH.Enabled, cfg.TLS = "", 0, "", false, db.TLSDisable
		cfg.Password, cfg.PasswordEnv, cfg.PasswordCommand, cfg.AskPassword = "", "", "", false
	}
	if noHost {
		// The service is reached by its name, over its own TLS.
		cfg.Host, cfg.Port, cfg.User, cfg.SSH, cfg.TLS = "", 0, "", db.SSHConfig{}, ""
		cfg.CAFile, cfg.CertFile, cfg.KeyFile, cfg.TLSFingerprint = "", "", "", ""
		cfg.Database = strings.TrimSpace(cfg.Database)
	}
	// Only what the chosen topology uses is kept.
	cfg.Proxy.Kind = proxyKinds[f.proxy]
	cfg.Proxy.Host = strings.TrimSpace(cfg.Proxy.Host)
	cfg.Proxy.Port, _ = strconv.Atoi(strings.TrimSpace(f.proxyPort))
	if cfg.Proxy.Kind == "" || cfg.Engine.IsFile() || noHost {
		cfg.Proxy = db.ProxyConfig{}
	}
	f.pinConfig(&cfg)
	if label, _ := cfg.Engine.DatabaseField(); label == "" && !cfg.Engine.IsFile() {
		cfg.Database = "" // the server's own, as a DuckDB server's
	}
	fields := connectionFields(cfg.Engine)
	cfg.Oracle.Wallet = strings.TrimSpace(cfg.Oracle.Wallet)
	if !fields.SID {
		cfg.Oracle.SID = false
	}
	if !fields.Wallet || cfg.TLS == "" || cfg.TLS == db.TLSDisable {
		cfg.Oracle.Wallet = ""
	}
	cfg.ClickHouseProtocol = ""
	if cfg.Engine == db.ClickHouse {
		cfg.ClickHouseProtocol = chProtocols[f.chProtocol]
	}
	cfg.Redis.Mode = redisModes[f.redisMode]
	cfg.Redis.Nodes, cfg.Redis.Master = strings.TrimSpace(cfg.Redis.Nodes), strings.TrimSpace(cfg.Redis.Master)
	if keyValue, ok := db.KeyValue(cfg.Engine); !ok || cfg.KeySeparator == keyValue.DefaultKeySeparator() {
		cfg.KeySeparator = ""
	}
	switch {
	case !cfg.Engine.IsKeyValue():
		cfg.Redis = db.RedisConfig{}
	case cfg.Redis.Mode == db.RedisStandalone:
		cfg.Redis = db.RedisConfig{}
	case cfg.Redis.Mode == db.RedisCluster:
		cfg.Redis.Master, cfg.Redis.SentinelUser, cfg.Redis.SentinelPassword = "", "", ""
		if kv, ok := db.KeyValue(cfg.Engine); !ok || !kv.ClusterDatabases() {
			cfg.Database = ""
		}
	}
	f.mongoConfig(&cfg)
	f.onConnectConfig(&cfg)
	return cfg
}

func baseName(p string) string {
	p = strings.TrimRight(p, "/\\")
	if i := strings.LastIndexAny(p, "/\\"); i >= 0 {
		return p[i+1:]
	}
	return p
}

// inputs are what the user entered in the form, which Escape or a click
// outside does not drop unasked.
func (f *connForm) inputs() any {
	return struct {
		cfg                    db.Config
		id, projectSel, saveIn string
	}{f.config(), f.id, f.projectSel, f.saveIn}
}

// followInputs notes the form's inputs as they are now: a change since
// the last note drops what was said of the inputs before, a test's result
// and a refusal.
func (f *connForm) followInputs() {
	now := fmt.Sprint(f.inputs())
	if f.seenInputs != "" && now != f.seenInputs {
		if f.testing {
			// The test was of the form as it was: what it says is dropped.
			if f.testCancel != nil {
				f.testCancel()
			}
			f.testRun++
			f.testing, f.testCancel = false, nil
			f.dropTestPrompt()
		}
		if f.testResult != "" || f.testStopped || f.testErr != nil || f.connecting != nil {
			f.testStale = true
		}
		f.testResult, f.testOK, f.testStopped, f.testServer = "", false, false, identifiedServer{}
		f.testErr, f.testReason, f.testTLS, f.testEnded, f.connecting, f.question = nil, "", "", time.Time{}, nil, nil
		f.testAfter, f.testAfterErr, f.testReused, f.testAfterSkipped = hopShown{}, nil, false, false
		if !f.testing {
			f.testStarted = nil // a test running goes on, its stages with it
		}
		f.err, f.errField = "", fieldNone
	}
	f.seenInputs = now
}

// environmentUnchosen reports whether cfg goes to another machine whose
// environment the user has not chosen, which a save refuses: a server
// elsewhere may be production, and development, the default, asks
// nothing before a write. An edit asks only when it moves the connection.
func (f *connForm) environmentUnchosen(cfg *db.Config) bool {
	return !f.envChosen && remote(cfg) && (f.editing == nil || destination(f.loaded) != destination(*cfg))
}

// refuse shows err on the form: under its field, which takes the focus,
// or over the buttons.
func (f *connForm) refuse(err error) {
	f.err, f.errField = err.Error(), fieldOf(err)
	f.focus = f.errField
	f.revealField(f.errField)
	f.updateErrShown()
	f.bump()
	f.bumpFocus()
}

// fieldError is f.err when it is about field, capitalized as the field
// shows it, and notes that it showed; "" otherwise.
func (f *connForm) fieldError(field formField) string {
	if f.err == "" || f.errField != field || field == fieldNone {
		return ""
	}
	f.errShown = true
	return sentence(f.err)
}

// sentence is s with its first letter in upper case.
func sentence(s string) string {
	if s == "" {
		return s
	}
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}
