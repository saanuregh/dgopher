package app

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/cloudstorage"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/redact"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// storageKinds are the kinds a credential is of, as the sheet's Kind
// list names them, in its order.
var storageKinds = []struct {
	kind  cloudstorage.Kind
	label string
	// scope is the Scope field's placeholder.
	scope string
}{
	{cloudstorage.S3, "Amazon S3", "s3://bucket/prefix/"},
	{cloudstorage.S3Compatible, "S3-compatible", "s3://bucket/"},
	{cloudstorage.R2, "Cloudflare R2", "r2://bucket/"},
	{cloudstorage.GCS, "Google Cloud Storage", "gs://bucket/"},
	{cloudstorage.Azure, "Azure Blob", "az://container/"},
}

func kindLabels() []string {
	var out []string
	for _, k := range storageKinds {
		out = append(out, k.label)
	}
	return out
}

func kindByLabel(label string) cloudstorage.Kind {
	for _, k := range storageKinds {
		if k.label == label {
			return k.kind
		}
	}
	return cloudstorage.S3
}

func kindLabel(kind cloudstorage.Kind) string {
	for _, k := range storageKinds {
		if k.kind == kind {
			return k.label
		}
	}
	return storageKinds[0].label
}

// The sign-ins the sheet's segments choose between, by kind.
var (
	s3SignIns    = []cloudstorage.SignIn{cloudstorage.AWSChain, cloudstorage.Keys}
	azureSignIns = []cloudstorage.SignIn{cloudstorage.AzureCLI, cloudstorage.ManagedIdentity, cloudstorage.ConnectionString}
)

// defaultProfile is how the Profile list names the AWS chain's own
// choice, which the credential keeps as no profile.
const defaultProfile = "default"

// testTimeout bounds Test's listing: a scope that never answers fails.
const testTimeout = 20 * time.Second

// storageSheet is the storage credential sheet: a new credential of a
// project, or one of its credentials edited.
type storageSheet struct {
	open    *ui.Signal[bool]
	ver     *ui.Signal[uint64]
	bind    fieldBinder
	project *project.Project
	// id is the edited credential's, "" for a new one.
	id string
	// cred holds the typed fields; its Kind, SignIn, Env, PathStyle,
	// NoTLS and Secret are made from the controls by credential.
	cred  cloudstorage.Credential
	kind  string
	s3    int // of s3SignIns
	azure int // of azureSignIns
	// hostStyle is the URL style's Host, Path being the default.
	hostStyle int
	https     bool
	profile   string
	secret    string
	// saved is the edited credential's secret in the keychain, kept when
	// the field is left empty; missing says the keychain has none, as on
	// a teammate's computer.
	saved   string
	missing bool
	// shared holds the environment control's choice and why the keychain
	// could not be read, as the connection sheet's helpers take them.
	shared   *connForm
	profiles []string
	// err is why Save or Test refused, shown on the result strip.
	err string
	// shown is the credential as last drawn, to clear err once it changes.
	shown   cloudstorage.Credential
	test    *storageTest
	dismiss widgets.DismissGuard
}

func (s *storageSheet) verSig() *ui.Signal[uint64] {
	if s.ver == nil {
		s.ver = ui.NewSignal[uint64](0)
	}
	return s.ver
}

func (s *storageSheet) bump() {
	if s.ver != nil {
		s.ver.Set(s.ver.Peek() + 1)
	}
}

func (s *storageSheet) sync() {
	s.bind.sync()
	if s.shared != nil {
		s.shared.bind.sync()
	}
	s.bump()
}

func (s *storageSheet) onFieldChange() {
	cred := s.credential()
	if cred != s.shown {
		s.err, s.shown = "", cred // a refusal is about what was typed then
	}
	s.bump()
}

type storageTestState int

const (
	testRunning storageTestState = iota
	testListed
	testFailed
	testNeedsExtensions
)

// storageTest is Test's listing of the scope and how it went.
type storageTest struct {
	state   storageTestState
	scope   string
	took    time.Duration
	listed  scopeSummary
	missing []string
	// title and hint say why it failed; raw is the error's text, without
	// the credential's secrets.
	title, hint, raw string
	stop             context.CancelFunc
}

// openStorageSheet opens the credential sheet on p's credential id, or on
// a new one for id "".
func (a *App) openStorageSheet(p *project.Project, id string) {
	ver := ui.NewSignal[uint64](0)
	s := &storageSheet{open: ui.NewSignal(true), ver: ver, project: p, https: true, shared: &connForm{ver: ver}, profiles: awsProfiles(),
		cred: cloudstorage.Credential{Kind: cloudstorage.S3, SignIn: cloudstorage.AWSChain}}
	s.bind.onSet = s.onFieldChange
	s.shared.bind.onSet = s.onFieldChange
	if i := slices.IndexFunc(p.StorageCredentials, func(c cloudstorage.Credential) bool { return c.ID == id }); id != "" && i >= 0 {
		c := p.StorageCredentials[i]
		s.id, s.cred = id, c
		s.s3 = max(0, slices.Index(s3SignIns, c.SignIn))
		s.azure = max(0, slices.Index(azureSignIns, c.SignIn))
		s.https, s.profile = !c.NoTLS, c.Profile
		if !c.PathStyle {
			s.hostStyle = 1
		}
		secret, err := loadStorageSecret(a.st.Secrets(), p, c)
		switch {
		case err != nil:
			s.shared.unread = map[string]error{"secret": err}
		case needsSecret(c) && secret == "" && a.st.Secrets().Available():
			s.missing = true
		}
		s.saved = secret
	}
	s.profile = cmp.Or(s.profile, defaultProfile)
	s.kind = kindLabel(s.cred.Kind)
	s.shared.env = max(0, slices.Index(db.Environments(), cmp.Or(s.cred.Env, db.Development)))
	s.shared.envChosen = true
	s.shown = s.credential()
	a.dialogSlots.storageSheet.Set(s)
}

// openNewStorageSheet opens the sheet on a new credential of kind for
// scope, as Open URL offers for a URL none signs.
func (a *App) openNewStorageSheet(p *project.Project, kind cloudstorage.Kind, scope string) {
	a.openStorageSheet(p, "")
	s := a.dialogSlots.storageSheet.Peek()
	s.kind, s.cred.Kind, s.cred.Scope = kindLabel(kind), kind, scope
	s.shown = s.credential()
	s.sync()
}

// credential is the credential as the sheet has it: only the fields its
// kind and sign-in use, and the saved secret when none is typed.
func (s *storageSheet) credential() cloudstorage.Credential {
	in := s.cred
	c := cloudstorage.Credential{ID: s.id, Name: strings.TrimSpace(in.Name), Kind: kindByLabel(s.kind), Scope: strings.TrimSpace(in.Scope),
		Env: db.Environments()[s.shared.env], Region: strings.TrimSpace(in.Region)}
	switch c.Kind {
	case cloudstorage.S3:
		c.SignIn = s3SignIns[s.s3]
		if c.SignIn == cloudstorage.AWSChain && s.profile != defaultProfile && s.profile != "" {
			c.Profile = s.profile
		}
	case cloudstorage.Azure:
		c.SignIn, c.Region = azureSignIns[s.azure], ""
		c.Account = strings.TrimSpace(in.Account)
	default:
		c.SignIn = cloudstorage.Keys
	}
	switch c.Kind {
	case cloudstorage.S3Compatible:
		c.Endpoint, c.PathStyle, c.NoTLS = strings.TrimSpace(in.Endpoint), s.hostStyle == 0, !s.https
	case cloudstorage.R2:
		c.Account, c.Region = strings.TrimSpace(in.Account), ""
	case cloudstorage.GCS:
		c.Region = ""
	}
	if c.SignIn == cloudstorage.Keys {
		c.KeyID = strings.TrimSpace(in.KeyID)
	}
	if needsSecret(c) {
		c.Secret = cmp.Or(s.secret, s.saved)
	}
	return c
}

// others are the project's credentials but the edited one.
func (s *storageSheet) others() []cloudstorage.Credential {
	return slices.DeleteFunc(slices.Clone(s.project.StorageCredentials), func(c cloudstorage.Credential) bool { return c.ID == s.id })
}

// uniqueStorageID is the ID a new credential named name gets: its slug,
// numbered when another credential of p has it.
func uniqueStorageID(p *project.Project, name string) string {
	base := cmp.Or(project.Slug(name), "credential")
	id := base
	for n := 2; slices.ContainsFunc(p.StorageCredentials, func(c cloudstorage.Credential) bool { return c.ID == id }); n++ {
		id = fmt.Sprintf("%s-%d", base, n)
	}
	return id
}

// saveStorageSheet saves the sheet's credential into its project's file,
// its secret into the keychain, and loads it into the project's connected
// DuckDB connections that have cloud access.
func (a *App) saveStorageSheet(s *storageSheet) {
	c := s.credential()
	if err := c.Validate(); err != nil {
		s.err = sentence(err.Error())
		s.bump()
		return
	}
	p := s.project
	if err := p.Writable(); err != nil {
		s.err = "Could not save " + project.File + ": " + err.Error()
		s.bump()
		return
	}
	if c.ID == "" {
		c.ID = uniqueStorageID(p, c.Name)
	}
	was := p.StorageCredentials
	kept := c
	kept.Secret = ""
	creds := slices.Clone(was)
	if i := slices.IndexFunc(creds, func(x cloudstorage.Credential) bool { return x.ID == c.ID }); i >= 0 {
		creds[i] = kept
	} else {
		creds = append(creds, kept)
	}
	p.StorageCredentials = creds
	if err := p.Save(a.ProjectConfigs(p)); err != nil {
		p.StorageCredentials = was
		s.err = "Could not save " + project.File + ": " + err.Error()
		s.bump()
		return
	}
	if err := a.saveStorageSecret(p, c); err != nil {
		s.err = "Saved, but the secret could not be kept in the keychain: " + err.Error()
		s.id = c.ID
		s.bump()
		return
	}
	s.dismiss.AllowClose()
	s.open.Set(false)
	a.bumpProjects()
	a.refreshCloudAccess(p, c.ID, "storage credential "+c.Name+" saved")
	a.askSavedExtensions(p, c)
}

// askSavedExtensions asks, once the save is done, to download the
// extensions saved credential c needs that are not installed. Later
// leaves its row's state, whose expansion asks again.
func (a *App) askSavedExtensions(p *project.Project, c cloudstorage.Credential) {
	go func() {
		defer host.RecoverBackground(a.Post, a.ShowReport, nil)
		installed, err := installedExtensions(context.Background())
		if err != nil {
			log.Println("installed DuckDB extensions:", err)
			return // the row's state says what is missing, and asks on expand
		}
		missing := missingFrom(installed, c)
		if len(missing) == 0 {
			return
		}
		a.Post(func() {
			files := a.filesConnection(p)
			if files == nil {
				return
			}
			reason := fmt.Sprintf("%s needs DuckDB's %s %s.", c.Name, andList(missing), plural("extension", len(missing)))
			a.askExtensionsAs(files, missing, reason, "Download Now", "Later", a.forgetStatus)
		})
	}()
}

// andList joins names as "a, b and c".
func andList(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// deleteStorageCredential asks, then removes p's credential id from the
// project's file, its secret from the keychain, and its secret from the
// project's connected DuckDB connections.
func (a *App) deleteStorageCredential(p *project.Project, id string) {
	i := slices.IndexFunc(p.StorageCredentials, func(c cloudstorage.Credential) bool { return c.ID == id })
	if i < 0 {
		return
	}
	c := p.StorageCredentials[i]
	then := "will then fail."
	if c.Kind == cloudstorage.S3 {
		then = "will then use your AWS chain, or fail."
	}
	reason := "Its secret is removed from the keychain. Queries that read " + c.Scope + " " + then
	a.closing.Set(&closeRequest{open: ui.NewSignal(true), title: "Delete storage credential " + c.Name + "?", reason: reason, action: "Delete", onClose: func() {
		if err := p.Writable(); err != nil {
			a.ShowReport(widgets.ErrorReportOf("Could not delete "+c.Name, err))
			return
		}
		was := p.StorageCredentials
		p.StorageCredentials = slices.DeleteFunc(slices.Clone(was), func(x cloudstorage.Credential) bool { return x.ID == id })
		if err := p.Save(a.ProjectConfigs(p)); err != nil {
			p.StorageCredentials = was
			a.ShowReport(widgets.ErrorReportOf("Could not delete "+c.Name, err))
			return
		}
		if err := a.deleteStorageSecret(p, id); err != nil {
			a.ShowError("Deleted "+c.Name+", but its secret stays in the keychain", err.Error())
		}
		a.bumpProjects()
		a.refreshCloudAccess(p, id, "storage credential "+c.Name+" deleted")
	}})
}

// refreshCloudAccess loads p's credentials again into its connected
// DuckDB connections with cloud access, as an extension download does,
// dropping the secrets of those deleted; each gets an audit entry, and
// what failed is shown. The listings and states of credential id, as
// read with what it was, are read again.
func (a *App) refreshCloudAccess(p *project.Project, id, what string) {
	a.refreshListings(p.Dir, id, "")
	a.forgetStatus()
	reloads := a.secretReloads(p)
	if len(reloads) == 0 {
		return
	}
	go func() {
		defer host.RecoverBackground(a.Post, a.ShowReport, nil)
		ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
		defer cancel()
		loaded, problems := a.reloadSecrets(ctx, reloads)
		a.Post(func() {
			for _, r := range reloads {
				a.Record(&r.cn.Config, audit.Event{Kind: audit.KindConfig, Detail: what + loaded[r.cn]})
			}
			a.showReloadProblems(problems)
		})
	}()
}

// testStorageSheet lists the scope with the credential as typed, unsaved,
// through a DuckDB of its own; while it runs, it stops it.
func (a *App) testStorageSheet(s *storageSheet) {
	if t := s.test; t != nil && t.state == testRunning {
		t.stop()
		s.test = nil
		s.bump()
		return
	}
	c := s.credential()
	if err := c.Validate(); err != nil {
		s.err = sentence(err.Error())
		s.bump()
		return
	}
	s.err = ""
	c.ID = cmp.Or(c.ID, "test")
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	t := &storageTest{state: testRunning, scope: c.Scope, stop: cancel}
	s.test = t
	s.bump()
	go func() {
		defer cancel()
		defer host.RecoverBackground(a.Post, a.ShowReport, func() {
			if s.test == t {
				t.state, t.title, t.hint, t.raw = testFailed, "Couldn't list "+c.Scope, "Stopped on an internal error.", "Stopped on an internal error."
				s.bump()
			}
		})
		started := time.Now()
		listed, missing, err := listScope(ctx, c)
		took := time.Since(started)
		timedOut := errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded)
		a.Post(func() {
			if s.test != t {
				return // stopped, or tested again
			}
			t.took, t.listed, t.missing = took, listed, missing
			switch {
			case len(missing) > 0:
				t.state = testNeedsExtensions
			case err != nil:
				t.state = testFailed
				t.raw = redact.Secrets(redact.Error(err.Error(), c.SecretSQL()))
				if timedOut {
					t.title = "No answer listing " + c.Scope + " in " + testTimeout.String()
					break
				}
				t.title = "Couldn't list " + c.Scope
				if strings.Contains(err.Error(), "(HTTP 403") {
					t.title = "Access denied listing " + c.Scope + " (403)"
				}
				t.hint = db.DescribeError(err).Hint
			default:
				t.state = testListed
			}
			s.bump()
		})
	}()
}

// scopeShown is how many names of a scope's first level Test shows.
const scopeShown = 3

// scopeSummary is the first level of a scope as Test shows it: its first
// names, folders first as the navigator lists them, and how many more
// there are; capped says the listing stopped at listCap objects.
type scopeSummary struct {
	names  []string
	more   int
	capped bool
}

// listScope lists the first level under c's scope through a scratch
// DuckDB that holds c's secret only, or names the extensions it needs.
func listScope(ctx context.Context, c cloudstorage.Credential) (sum scopeSummary, missing []string, err error) {
	d, err := db.OpenScratchDuckDB(&db.CloudAccess{Allowed: true, Secrets: []string{c.SecretSQL()}})
	if err != nil {
		return scopeSummary{}, nil, err
	}
	defer d.Close()
	installed, err := db.InstalledExtensions(ctx, d)
	if err != nil {
		return scopeSummary{}, nil, err
	}
	for _, e := range c.Extensions() {
		if !installed[e] {
			missing = append(missing, e)
		}
	}
	if len(missing) > 0 {
		return scopeSummary{}, missing, nil
	}
	files, err := db.GlobObjects(ctx, d, c.Scope, "", listCap, nil)
	if err != nil {
		if name, ok := db.MissingExtension(err); ok {
			return scopeSummary{}, []string{name}, nil
		}
		return scopeSummary{}, nil, err
	}
	page := groupObjects(c.Scope, files)
	for i, e := range page.entries {
		if i == scopeShown {
			sum.more = len(page.entries) - scopeShown
			break
		}
		sum.names = append(sum.names, strings.TrimPrefix(e.url, c.Scope))
	}
	sum.capped = page.capped
	return sum, nil, nil
}

// downloadAndTest asks to download the extensions Test needs, on the
// project's Files connection, as DuckDB keeps them for every database of
// the computer; then tests again.
func (a *App) downloadAndTest(s *storageSheet) {
	files := a.filesConnection(s.project)
	if files == nil || s.test == nil {
		return
	}
	a.askExtensions(files, s.test.missing, "Test", func() {
		if a.dialogSlots.storageSheet.Peek() == s && s.open.Peek() {
			s.test = nil
			a.testStorageSheet(s)
		}
	})
}

// httpsWarning is the warning under an s3-compatible endpoint reached
// without HTTPS, "" when it is this computer.
func httpsWarning(endpoint string) string {
	host := strings.TrimSpace(endpoint)
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	host, _, _ = strings.Cut(host, "/")
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	switch host {
	case "", "localhost", "127.0.0.1", "::1":
		return ""
	}
	return "Keys and data cross the network unencrypted to " + host
}

// awsProfiles are the profile names of the AWS CLI's config and
// credentials files, after "default"; their sections only are read.
func awsProfiles() []string {
	home, _ := os.UserHomeDir()
	files := []string{cmp.Or(os.Getenv("AWS_CONFIG_FILE"), filepath.Join(home, ".aws", "config")),
		cmp.Or(os.Getenv("AWS_SHARED_CREDENTIALS_FILE"), filepath.Join(home, ".aws", "credentials"))}
	out := []string{defaultProfile}
	for i, path := range files {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if !strings.HasPrefix(line, "[") || !strings.HasSuffix(line, "]") {
				continue
			}
			name := strings.TrimSpace(line[1 : len(line)-1])
			if i == 0 {
				var ok bool
				if name, ok = strings.CutPrefix(name, "profile "); !ok && name != defaultProfile {
					continue // [sso-session x], [services x]
				}
				name = strings.TrimSpace(name)
			}
			if name != "" && !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
		f.Close()
	}
	return out
}
