package app

import (
	"strings"

	"dgopher/internal/cloudstorage"
	"dgopher/internal/connection"
	"dgopher/internal/ui/query"
)

// BucketPaths are the folders, then the files, directly in folder, as the
// navigator lists them for the credential of cn's project whose scope
// holds folder, and how far that listing is: an editor completes a
// path with them. It reads the listings the navigator keeps; with list,
// the editor waits for the listing, started when there is none, until it
// ends or StopBucketListing. A failed listing no open row shows is not
// listed, so that a later list tries again. A connection without cloud
// access, as any but DuckDB, and a folder outside every credential's
// scope, list nothing: the AWS chain a bare s3:// URL could use is not
// tried.
func (a *App) BucketPaths(cn *connection.Conn, folder string, list bool) ([]query.BucketPath, query.ListingState) {
	g, c, key, ok := a.folderListing(cn, folder)
	if !ok {
		return nil, query.ListingNone
	}
	st := &a.nav.storage
	l := st.lists[key]
	if l != nil && l.done && l.err != nil && !l.shown {
		if !list {
			return nil, query.ListingNotStarted
		}
		delete(st.lists, key)
		l = nil
	}
	if l == nil {
		s := a.storageState()
		switch {
		case s.read && (len(s.missingExtensions(c)) > 0 || s.noSecret[credKey(g.project, c.ID)]):
			return nil, query.ListingNone
		case !s.read || !list:
			return nil, query.ListingNotStarted
		}
		l = a.listing(g.project, c, key)
		l.editors = 1
	} else if list && !l.done {
		l.editors++
	}
	switch {
	case !l.done:
		return nil, query.ListingRunning
	case l.err != nil:
		return nil, query.ListingNone
	}
	out := make([]query.BucketPath, len(l.page.entries))
	for i, e := range l.page.entries {
		out[i] = query.BucketPath{Name: strings.TrimPrefix(e.url, folder), Size: e.size}
	}
	return out, query.ListingDone
}

// StopBucketListing tells that an editor that asked BucketPaths to list
// folder for cn waits for it no more: it stops while it runs, unless
// another editor or an open navigator row waits for it.
func (a *App) StopBucketListing(cn *connection.Conn, folder string) {
	_, _, key, ok := a.folderListing(cn, folder)
	if !ok {
		return
	}
	l := a.nav.storage.lists[key]
	if l == nil || l.done {
		return
	}
	l.editors = max(0, l.editors-1)
	if l.editors == 0 && !l.shown {
		a.stopListing(key)
	}
}

// folderListing is the cloud access of cn, the credential that signs
// folder in it, and the key of folder's listing; false when cn reads no
// cloud files or no credential's scope holds folder.
func (a *App) folderListing(cn *connection.Conn, folder string) (*cloudGrant, cloudstorage.Credential, bucketKey, bool) {
	g := a.cloudAccessFor(cn)
	if g == nil || !g.allowed || g.project == nil {
		return nil, cloudstorage.Credential{}, bucketKey{}, false
	}
	c, ok := cloudstorage.Signer(g.creds, folder)
	if !ok {
		return nil, cloudstorage.Credential{}, bucketKey{}, false
	}
	return g, *c, bucketKey{g.project.Dir, c.ID, folder, ""}, true
}
