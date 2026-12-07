package app

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"log"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/redact"
	"dgopher/internal/storage"
	"dgopher/internal/store"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/widgets"
)

// listCap is how many objects a listing reads under a prefix: one more
// tells that there are more.
const listCap = 10_000

// bucketEntry is a folder or a file a listing found at its level: a
// folder's URL ends in "/"; size is -1 when not known.
type bucketEntry struct {
	url    string
	folder bool
	size   int64
}

// bucketPage is what a listing found under a prefix: its folders, then its
// files, each sorted by name; capped says the objects ran past listCap.
type bucketPage struct {
	entries []bucketEntry
	capped  bool
}

// bucketKey names a listing: of a project's credential, under a prefix.
type bucketKey struct{ project, cred, prefix string }

// bucketListing is a listing running or done. seen counts the objects
// read so far, from the goroutine that reads them. While it runs, an open
// navigator row (shown) and editors completing a path in it (editors)
// wait for it: once neither does, it stops.
type bucketListing struct {
	shown   bool
	editors int
	done    bool
	page    bucketPage
	err     *navError
	seen    atomic.Int64
	stop    context.CancelFunc
}

// navStorage is what the navigator's Storage heading shows besides the
// project's file: the listings, kept until Refresh, and the credentials'
// states.
type navStorage struct {
	lists  map[bucketKey]*bucketListing
	status storageStatus
	// asked are the credentials, by key, whose missing extensions were
	// asked for since they opened: once per opening.
	asked map[bucketKey]bool
}

// storageStatus is what the credentials' rows say of this computer: the
// DuckDB extensions installed (nil when not known) and the credentials
// whose secret its keychain lacks, by credKey. It is read off the main
// thread, again once a project's credentials change or on Refresh.
type storageStatus struct {
	read, reading bool
	installed     map[string]bool
	noSecret      map[string]bool
	seen          map[string]credsSeen
}

// credsSeen tells a project's credentials as the status read them: their
// slice is replaced as one is saved or deleted.
type credsSeen struct {
	first *storage.Credential
	n     int
}

func seenOf(p *project.Project) credsSeen {
	if len(p.StorageCredentials) == 0 {
		return credsSeen{}
	}
	return credsSeen{&p.StorageCredentials[0], len(p.StorageCredentials)}
}

func credKey(p *project.Project, id string) string { return p.Dir + "\x00" + id }

// installedExtensions reads the DuckDB extensions installed on this
// computer; tests replace it.
var installedExtensions = func(ctx context.Context) (map[string]bool, error) {
	d, err := db.OpenScratchDuckDB(nil)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	return extensionsIn(ctx, d)
}

// extensionsIn reads the extensions installed for DuckDB d, by name.
func extensionsIn(ctx context.Context, d *sql.DB) (map[string]bool, error) {
	rows, err := d.QueryContext(ctx, "SELECT extension_name FROM duckdb_extensions() WHERE installed")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out[n] = true
	}
	return out, rows.Err()
}

// storageState is the credentials' status, reading it again when it is
// not known or a project's credentials changed since.
func (a *App) storageState() *storageStatus {
	s := &a.nav.storage.status
	if s.reading {
		return s
	}
	stale := !s.read
	for _, p := range a.projects {
		if s.seen[p.Dir] != seenOf(p) {
			stale = true
		}
	}
	if !stale {
		return s
	}
	s.reading = true
	type creds struct {
		p     *project.Project
		creds []storage.Credential
	}
	var all []creds
	seen := map[string]credsSeen{}
	for _, p := range a.projects {
		seen[p.Dir] = seenOf(p)
		all = append(all, creds{p, slices.Clone(p.StorageCredentials)})
	}
	sec := a.st.Secrets()
	go func() {
		defer dataview.RecoverBackground(a.Post, a.ShowReport, func() { s.reading = false })
		installed, err := installedExtensions(context.Background())
		if err != nil {
			log.Println("installed DuckDB extensions:", err)
			installed = nil
		}
		noSecret := map[string]bool{}
		for _, pc := range all {
			for _, c := range pc.creds {
				noSecret[credKey(pc.p, c.ID)] = secretMissing(sec, pc.p, c)
			}
		}
		a.Post(func() {
			s.reading, s.read = false, true
			s.installed, s.noSecret, s.seen = installed, noSecret, seen
		})
	}()
	return s
}

// secretMissing says whether c signs in with a secret this computer's
// keychain does not have, as a teammate's credential before they add it.
func secretMissing(sec store.Secrets, p *project.Project, c storage.Credential) bool {
	if !needsSecret(c) || !sec.Available() {
		return false
	}
	secret, err := loadStorageSecret(sec, p, c)
	return err == nil && secret == ""
}

// missingExtensions are the extensions c needs that are not installed;
// none while that is not known.
func (s *storageStatus) missingExtensions(c storage.Credential) []string {
	if s.installed == nil {
		return nil
	}
	return missingFrom(s.installed, c)
}

// missingFrom are the extensions c needs that installed lacks.
func missingFrom(installed map[string]bool, c storage.Credential) []string {
	var out []string
	for _, e := range c.Extensions() {
		if !installed[e] {
			out = append(out, e)
		}
	}
	return out
}

// forgetStatus has the credentials' status read again.
func (a *App) forgetStatus() { a.nav.storage.status.read = false }

// listBucket lists the objects under prefix, up to listCap and one more,
// on a DuckDB of its own that holds c's secret alone, so no query of the
// project's connections waits on it; tests replace it. seen counts the
// objects as they are read.
var listBucket = func(ctx context.Context, c storage.Credential, prefix string, seen *atomic.Int64) (bucketPage, error) {
	d, err := db.OpenScratchDuckDB(&db.CloudAccess{Allowed: true, Secrets: []string{c.SecretSQL()}})
	if err != nil {
		return bucketPage{}, err
	}
	defer d.Close()
	files, err := globObjects(ctx, d, prefix, seen)
	if err != nil {
		return bucketPage{}, err
	}
	page := groupObjects(prefix, files)
	if sizedScheme(prefix) {
		readSizes(ctx, d, &page)
	}
	return page, nil
}

// globObjects lists the objects under prefix on d, up to listCap and one
// more, so that groupObjects can tell the page is capped. seen, when
// set, counts the objects as they are read.
func globObjects(ctx context.Context, d *sql.DB, prefix string, seen *atomic.Int64) ([]string, error) {
	rows, err := d.QueryContext(ctx, "SELECT file FROM glob("+db.Literal(db.DuckDB, prefix)+" || '**') LIMIT "+strconv.Itoa(listCap+1))
	if err != nil {
		return nil, err
	}
	var files []string
	for rows.Next() {
		var f string
		if err := rows.Scan(&f); err != nil {
			rows.Close()
			return nil, err
		}
		files = append(files, f)
		if seen != nil {
			seen.Add(1)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	return files, nil
}

// sizedScheme says whether DuckDB reads the sizes of a scheme's files
// from a listing alone: on S3 and what speaks its protocol. read_blob
// downloads an HTTPS file to size it, and Azure's was not checked.
func sizedScheme(url string) bool {
	switch storage.Service(url) {
	case "s3", "gs", "r2":
		return true
	}
	return false
}

// readSizes reads the sizes of the page's files in one query; a failure
// leaves them unknown.
func readSizes(ctx context.Context, d *sql.DB, page *bucketPage) {
	var lits []string
	at := map[string]int{}
	for i, e := range page.entries {
		if !e.folder {
			lits = append(lits, db.Literal(db.DuckDB, e.url))
			at[e.url] = i
		}
	}
	if len(lits) == 0 {
		return
	}
	rows, err := d.QueryContext(ctx, "SELECT filename, size FROM read_blob(["+strings.Join(lits, ", ")+"])")
	if err != nil {
		log.Println("bucket file sizes:", err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var size int64
		if rows.Scan(&name, &size) == nil {
			if i, ok := at[name]; ok {
				page.entries[i].size = size
			}
		}
	}
}

// groupObjects groups the objects listed under prefix by the next part
// of their path: a folder for each part followed by "/", then the files
// at the prefix's own level, each sorted by name. Past listCap objects
// the page is capped.
func groupObjects(prefix string, files []string) bucketPage {
	page := bucketPage{capped: len(files) > listCap}
	if page.capped {
		files = files[:listCap]
	}
	var folders, plain []bucketEntry
	seen := map[string]bool{}
	for _, f := range files {
		rel, ok := strings.CutPrefix(f, prefix)
		if !ok || rel == "" {
			continue
		}
		if i := strings.IndexByte(rel, '/'); i >= 0 {
			if u := prefix + rel[:i+1]; !seen[u] {
				seen[u] = true
				folders = append(folders, bucketEntry{url: u, folder: true, size: -1})
			}
			continue
		}
		plain = append(plain, bucketEntry{url: f, size: -1})
	}
	byURL := func(a, b bucketEntry) int { return cmp.Compare(a.url, b.url) }
	slices.SortFunc(folders, byURL)
	slices.SortFunc(plain, byURL)
	page.entries = append(folders, plain...)
	return page
}

// listing is the listing of key, started when there is none.
func (a *App) listing(p *project.Project, c storage.Credential, key bucketKey) *bucketListing {
	st := &a.nav.storage
	if l := st.lists[key]; l != nil {
		return l
	}
	if st.lists == nil {
		st.lists = map[bucketKey]*bucketListing{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	l := &bucketListing{stop: cancel}
	st.lists[key] = l
	sec := a.st.Secrets()
	go func() {
		defer dataview.RecoverBackground(a.Post, a.ShowReport, nil)
		page, err := func() (bucketPage, error) {
			secret, err := loadStorageSecret(sec, p, c)
			if err != nil {
				return bucketPage{}, err
			}
			c.Secret = secret
			return listBucket(ctx, c, key.prefix, &l.seen)
		}()
		secretSQL := c.SecretSQL()
		a.Post(func() {
			cancel()
			if st.lists[key] != l {
				return // stopped, or refreshed
			}
			l.done, l.page = true, page
			if err != nil {
				e := listingError(err, secretSQL)
				e.refresh = func() { a.refreshListings(key.project, key.cred, key.prefix) }
				l.err = &e
			}
		})
	}()
	return l
}

// listingError is the error a listing failed with, its title the error's
// first line, without the credential's secret.
func listingError(err error, secretSQL string) navError {
	full := redact.Secrets(redact.Error(err.Error(), secretSQL))
	info := db.DescribeError(err)
	title := widgets.FirstLine(redact.Secrets(redact.Error(info.Message, secretSQL)))
	if strings.Contains(err.Error(), "(HTTP 403") {
		title = "Access denied (403)"
	}
	if info.Hint != "" {
		full += "\n\n" + info.Hint
	}
	return navError{title: title, full: full}
}

// stopListing stops the listing of key while it runs, and forgets it.
func (a *App) stopListing(key bucketKey) bool {
	l := a.nav.storage.lists[key]
	if l == nil || l.done {
		return false
	}
	l.stop()
	delete(a.nav.storage.lists, key)
	return true
}

// refreshListings forgets the listings of a project's credential under
// prefix, stopping those running, for them to be read again as they show.
func (a *App) refreshListings(project, cred, prefix string) {
	for key, l := range a.nav.storage.lists {
		if key.project == project && key.cred == cred && strings.HasPrefix(key.prefix, prefix) {
			l.stop()
			delete(a.nav.storage.lists, key)
		}
	}
}
