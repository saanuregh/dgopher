package app

import (
	"cmp"
	"path"
	"slices"
	"strings"
	"time"

	"dgopher/internal/cloudstorage"
	"dgopher/internal/db"
	"dgopher/internal/fileimport"
	"dgopher/internal/keymap"
	"dgopher/internal/project"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The navigator's Storage heading: a project's storage credentials, each
// opening on the folders and files of its scope (bucketlist.go).

// The notes under a credential or a bucket's folder that are not errors.
const (
	noteListing = "Listing…"
	noteCapped  = "10,000+ objects · list incomplete"
	noteEmpty   = "Empty"
)

// cappedTip says what a capped listing leaves out.
const cappedTip = "Listing stops at 10,000 objects; folders past that are missing. Open the folder or narrow the scope."

// storageMark is the two letters of a credential's badge.
func storageMark(k cloudstorage.Kind) string {
	switch k {
	case cloudstorage.R2:
		return "R2"
	case cloudstorage.GCS:
		return "GS"
	case cloudstorage.Azure:
		return "AZ"
	}
	return "S3"
}

// credentialOf is the credential of p a storage node is of.
func credentialOf(p *project.Project, n navNode) (cloudstorage.Credential, bool) {
	i := slices.IndexFunc(p.StorageCredentials, func(c cloudstorage.Credential) bool { return c.ID == n.folder })
	if i < 0 {
		return cloudstorage.Credential{}, false
	}
	return p.StorageCredentials[i], true
}

// isStorageNote tells a note under a credential or a bucket's folder.
func isStorageNote(n navNode) bool { return n.kind == nodeInfo && n.projectDir != "" && n.folder != "" }

// storageNote is a note under the listing of prefix, of credential id.
func storageNote(p *project.Project, id, prefix, text string) navNode {
	return navNode{kind: nodeInfo, projectDir: p.Dir, folder: id, under: prefix, name: text, files: true}
}

// storageHeading is the Storage heading of p, shown once p has a
// credential, as Bookmarks once there is one.
func (a *App) storageHeading(p *project.Project) []navNode {
	if len(p.StorageCredentials) == 0 {
		return nil
	}
	heading := navNode{kind: nodeStorage, projectDir: p.Dir}
	a.openHeading(heading)
	return []navNode{heading}
}

// storageChildren lists what a node of the Storage heading holds. A
// credential or a folder lists its objects while open; closed, a listing
// still running stops. Either opens, so has children, even unlisted.
func (a *App) storageChildren(p *project.Project, n navNode) []navNode {
	if n.kind == nodeStorage {
		out := make([]navNode, len(p.StorageCredentials))
		for i, c := range p.StorageCredentials {
			out[i] = navNode{kind: nodeCredential, projectDir: p.Dir, folder: c.ID}
		}
		return out
	}
	c, ok := credentialOf(p, n)
	if !ok {
		return nil
	}
	prefix := c.Scope
	if n.kind == nodeBucketFolder {
		prefix = n.name
	}
	key := bucketKey{p.Dir, c.ID, prefix, ""}
	if !a.nav.isOpen(n) {
		if l := a.nav.storage.lists[key]; l != nil {
			l.shown = false
			if l.editors == 0 {
				a.stopListing(key)
			}
		}
		if a.nav.storage.filter.text != "" {
			a.stopListing(a.matchesKey(key))
		}
		delete(a.nav.storage.asked, key)
		return []navNode{}
	}
	if n.kind == nodeCredential {
		s := a.storageState()
		switch missing := s.missingExtensions(c); {
		case !s.read:
			return []navNode{storageNote(p, c.ID, prefix, noteListing)}
		case len(missing) > 0:
			a.askListExtensions(p, key, missing)
			return []navNode{storageNote(p, c.ID, prefix, "Needs DuckDB's "+strings.Join(missing, " and ")+" "+plural("extension", len(missing)))}
		case s.noSecret[credKey(p, c.ID)]:
			return []navNode{storageNote(p, c.ID, prefix, "No secret on this computer: Edit (F4) to add it")}
		}
	}
	l := a.listing(p, c, key)
	l.shown = true
	switch {
	case !l.done:
		return []navNode{storageNote(p, c.ID, prefix, noteListing)}
	case l.err != nil:
		return a.errorNote(storageNote(p, c.ID, prefix, l.err.title), *l.err)
	}
	out := make([]navNode, 0, len(l.page.entries)+1)
	for _, e := range l.page.entries {
		kind := nodeBucketFile
		if e.folder {
			kind = nodeBucketFolder
		}
		out = append(out, navNode{kind: kind, projectDir: p.Dir, folder: c.ID, name: e.url, under: prefix})
	}
	if l.page.capped {
		out = append(out, storageNote(p, c.ID, prefix, noteCapped))
		out = append(out, a.filterMatches(p, c, key, l.page.entries)...)
	}
	if len(out) == 0 {
		out = append(out, storageNote(p, c.ID, prefix, noteEmpty))
	}
	return out
}

func plural(noun string, n int) string { return noun + widgets.Plural(n) }

// askListExtensions asks, once per opening of the credential, to download
// the extensions its listing needs, then lists. It asks after the frame:
// the tree is being listed.
func (a *App) askListExtensions(p *project.Project, key bucketKey, missing []string) {
	st := &a.nav.storage
	if st.asked[key] {
		return
	}
	if st.asked == nil {
		st.asked = map[bucketKey]bool{}
	}
	st.asked[key] = true
	a.Post(func() {
		if files := a.filesConnection(p); files != nil {
			a.askExtensions(files, missing, "List", a.forgetStatus)
		}
	})
}

// storageName is a storage node's name: a credential's, or the last part
// of a folder's or a file's URL.
func (a *App) storageName(n navNode) string {
	p := a.projectByDir(n.projectDir)
	if p == nil {
		return ""
	}
	if n.kind == nodeCredential {
		c, _ := credentialOf(p, n)
		return c.Name
	}
	return bucketName(n.name)
}

// bucketName is the last part of an object's URL; a folder's keeps its
// "/".
func bucketName(url string) string {
	if strings.HasSuffix(url, "/") {
		return path.Base(url) + "/"
	}
	return path.Base(url)
}

func (a *App) bumpStorage() {
	if a.nav.storageVer != nil {
		a.nav.storageVer.Set(a.nav.storageVer.Peek() + 1)
	}
}

// pollStorage schedules a periodic UI-thread check while a background storage
// read or listing is running, stopping once done returns true or on cleanup.
func (a *App) pollStorage(c *ui.Context, done func() bool, onTick func()) {
	if done() {
		return
	}
	var cancel func()
	var tick func()
	tick = func() {
		cancel = nil
		if onTick != nil {
			onTick()
		}
		if done() {
			a.bumpStorage()
			return
		}
		cancel = c.After(100*time.Millisecond, tick)
	}
	cancel = c.After(100*time.Millisecond, tick)
	ui.OnCleanup(func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	})
}

// storageRow draws a credential's, a folder's or a file's row.
func (a *App) storageRow(p *project.Project, n navNode) {
	c := ui.Current()
	switch n.kind {
	case nodeCredential:
		cred, ok := credentialOf(p, n)
		if !ok {
			return
		}
		env := cmp.Or(cred.Env, db.Development)
		tip := kindLabel(cred.Kind) + " · " + cred.Scope + " · " + env.Label()
		widgets.StorageBadge(storageMark(cred.Kind), kindLabel(cred.Kind), env, widgets.SidebarColor()).
			Tooltip(tip)
		a.navNameText(cred.Name).Style(style.SingleLine(true), style.Shrink(1)).Tooltip(tip)
		ui.Spacer()
		ui.DynamicOn(func() uint64 {
			return a.nav.storageVer.Get() + a.projectsVer.Get()
		}, func(uint64) {
			cur, ok := credentialOf(p, n)
			if !ok {
				return
			}
			meta, warn, why := cur.SignsWith(), "", ""
			s := a.storageState()
			a.pollStorage(c, func() bool { return s.read && !s.reading }, nil)
			if missing := s.missingExtensions(cur); len(missing) > 0 {
				warn = "needs " + strings.Join(missing, ", ")
				why = "Needs DuckDB's " + strings.Join(missing, ", ") + " " + plural("extension", len(missing)) + ": expand to download it"
			} else if s.noSecret[credKey(p, cur.ID)] {
				// Short, for the name to keep the row's room; the rest on hover.
				warn = "no secret"
				why = "Its secret is not in this computer's keychain: edit it (F4) to enter it"
			}
			if warn != "" {
				ui.Text(warn).Style(widgets.FontSize(widgets.TextMeta), style.TextColor(style.Palette.Warning), style.SingleLine(true), style.Shrink(fileConnectionShrink)).Tooltip(why + ". Signs in with " + meta + ".")
				return
			}
			ui.Text(meta).Style(widgets.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Shrink(fileConnectionShrink))
		})
	case nodeBucketFolder:
		ui.Icon(widgets.IconFolder).Style(style.TextColor(widgets.MutedColor()), style.FontSize(widgets.IconMedium))
		a.navNameText(bucketName(n.name)).Style(style.SingleLine(true), style.Shrink(1)).Tooltip(n.name)
	case nodeBucketFile:
		ui.Icon(widgets.IconFile).Style(style.TextColor(widgets.MutedColor()), style.FontSize(widgets.IconMedium))
		a.navNameText(bucketName(n.name)).Style(style.SingleLine(true), style.Shrink(1)).Tooltip(n.name)
		ui.Spacer()
		ui.Show(func() bool {
			a.nav.storageVer.Get()
			return a.bucketSize(n) >= 0
		}, func() {
			ui.Text(func() string {
				a.nav.storageVer.Get()
				if size := a.bucketSize(n); size >= 0 {
					return widgets.HumanBytes(size)
				}
				return ""
			}).Style(widgets.FontSize(widgets.TextMeta), style.FontFeatures("tnum"), style.TextColor(widgets.MutedColor()), style.SingleLine(true))
		})
	}
}

// noteSpinner is the spinner a note of a listing still running shows.
func noteSpinner() {
	ui.Box().Style(style.Width(widgets.IconSmall), style.Height(widgets.IconSmall), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
		widgets.DelayedSpinner(true, "Loading storage", widgets.IconSmall)
	})
}

// bucketSize is the size of a file's object as its listing read it, -1
// when not known.
func (a *App) bucketSize(n navNode) int64 {
	key := bucketKey{n.projectDir, n.folder, n.under, ""}
	for _, k := range []bucketKey{key, a.matchesKey(key)} {
		if l := a.nav.storage.lists[k]; l != nil {
			for _, e := range l.page.entries {
				if e.url == n.name {
					return e.size
				}
			}
		}
	}
	return -1
}

// storageNoteRow draws a note of a listing: running, with the objects
// read so far; capped; failed, its error a click away; or another.
func (a *App) storageNoteRow(row ui.Element, n navNode) {
	c := ui.Current()
	if e, ok := a.nav.errors[n]; ok {
		ui.Icon(widgets.IconAlert).Style(style.TextColor(style.Palette.Danger), style.FontSize(widgets.IconSmall))
		a.errorNoteText(row, n, e)
		return
	}
	switch n.name {
	case noteListing:
		noteSpinner()
		key := bucketKey{n.projectDir, n.folder, n.under, ""}
		seenSig := ui.NewSignal[int64](0)
		readSeen := func() int64 {
			if l := a.nav.storage.lists[key]; l != nil {
				return l.seen.Load()
			}
			return 0
		}
		if s := readSeen(); s > 0 {
			seenSig = ui.NewSignal(s)
		}
		a.pollStorage(c, func() bool {
			if !a.nav.storage.status.read {
				return false
			}
			l := a.nav.storage.lists[key]
			return l == nil || l.done
		}, func() {
			if s := readSeen(); s != seenSig.Peek() {
				seenSig.Set(s)
			}
		})
		ui.Text(func() string {
			if seen := seenSig.Get(); seen > 0 {
				return noteListing + " " + groupedInt(int(seen)) + " objects"
			}
			return noteListing
		}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true)).Tooltip("Esc stops")
	case noteCapped:
		ui.Icon(widgets.IconInfo).Style(style.TextColor(widgets.MutedColor()), style.FontSize(widgets.IconSmall))
		ui.Text(n.name).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true)).Tooltip(cappedTip)
	default:
		if isMatchesNote(n) {
			a.matchesNoteRow(n)
			return
		}
		ui.Text(n.name).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.Italic(true), style.SingleLine(true))
	}
}

// activateStorage does what Enter does on a storage node: a heading or a
// credential opens or closes, a folder opens its Parquet files, a file
// opens in an editor.
func (a *App) activateStorage(n navNode) {
	p := a.projectByDir(n.projectDir)
	if p == nil {
		return
	}
	switch n.kind {
	case nodeBucketFolder:
		a.openURL(p, parquetGlob(n.name))
	case nodeBucketFile:
		a.openURL(p, n.name)
	default:
		if a.nav.isOpen(n) {
			a.nav.collapse(n)
		} else {
			a.nav.expand(n)
		}
	}
}

// parquetGlob reads every Parquet file in a folder, at any depth: DuckDB's
// ** matches no folder as well as several.
func parquetGlob(folder string) string { return folder + "**/*.parquet" }

// bucketRead is the DuckDB call reading a bucket's file in place, or a
// folder's Parquet files; "" for a file DuckDB does not read. A URL is
// not glob-escaped, as Open URL reads it.
func bucketRead(n navNode) string {
	url, reader := parquetGlob(n.name), "read_parquet"
	if n.kind != nodeBucketFolder {
		format, _ := fileimport.FormatOf(n.name)
		url, reader = n.name, format.Reader()
	}
	if reader == "" {
		return ""
	}
	return reader + "(" + db.Literal(db.DuckDB, url) + ")"
}

// insertBucketRead writes the read of a bucket's file or folder at the
// caret of the editor in front, when it reads cloud storage.
func (a *App) insertBucketRead(n navNode) {
	text := bucketRead(n)
	if text == "" {
		return
	}
	q, ok := a.ActiveTab().(*query.Tab)
	if !ok || q.Connection() == nil || a.CloudScan(q.Connection()) == nil {
		a.toast("Open an editor on Files (DuckDB) first", "", nil)
		return
	}
	q.InsertSQL(text)
}

// storageMenu is the context menu of a credential, a folder or a file.
func (a *App) storageMenu(m *ui.Menu, p *project.Project, n navNode) {
	cred, ok := credentialOf(p, n)
	if !ok {
		return
	}
	switch n.kind {
	case nodeCredential:
		keymap.Item(m.Item("Open URL in "+cred.Name+"…"), keymap.OpenURL).OnClick(func() {
			a.openURLIn(cred)
		})
		keymap.Item(m.Item("Edit"), keymap.NavigatorStructure).OnClick(func() {
			a.openStorageSheet(p, cred.ID)
		})
		m.Item("Test").OnClick(func() {
			a.openStorageSheet(p, cred.ID)
			if sh := a.dialogSlots.storageSheet.Peek(); sh != nil {
				a.testStorageSheet(sh)
			}
		})
		keymap.Item(m.Item("Refresh"), keymap.NavigatorRefresh).OnClick(func() {
			a.refreshStorage(n)
		})
		m.Item("Copy Scope URL").OnClick(func() {
			a.WriteClipboard(cred.Scope)
		})
		m.Separator()
		keymap.Item(m.Item("Delete…"), keymap.NavigatorDrop).OnClick(func() {
			a.deleteStorageCredential(p, cred.ID)
		})
	case nodeBucketFolder:
		m.Item("Open All Parquet Files").Shortcut(0, ui.KeyEnter).OnClick(func() {
			a.openURL(p, parquetGlob(n.name))
		})
		m.Item("Import All into a Connection…").OnClick(func() {
			a.importURL(p, parquetGlob(n.name))
		})
		keymap.Item(m.Item("Insert into Editor"), keymap.NavigatorInsert).OnClick(func() {
			a.insertBucketRead(n)
		})
		keymap.Item(m.Item("Copy URL"), keymap.NavigatorCopyName).OnClick(func() {
			a.WriteClipboard(n.name)
		})
		keymap.Item(m.Item("Refresh"), keymap.NavigatorRefresh).OnClick(func() {
			a.refreshStorage(n)
		})
	case nodeBucketFile:
		m.Item("Open").Shortcut(0, ui.KeyEnter).OnClick(func() {
			a.openURL(p, n.name)
		})
		m.Item("Import into a Connection…").OnClick(func() {
			a.importURL(p, n.name)
		})
		if bucketRead(n) != "" {
			keymap.Item(m.Item("Insert into Editor"), keymap.NavigatorInsert).OnClick(func() {
				a.insertBucketRead(n)
			})
		}
		keymap.Item(m.Item("Copy URL"), keymap.NavigatorCopyName).OnClick(func() {
			a.WriteClipboard(n.name)
		})
	}
}

// openURLIn opens Open URL on a credential's scope, for the rest to be
// typed.
func (a *App) openURLIn(cred cloudstorage.Credential) {
	a.openURLPalette()
	if pl := a.dialogSlots.palette.Peek(); pl != nil {
		pl.query.Set(cred.Scope)
	}
}

// refreshStorage reads a credential's or a folder's objects again, and
// the credentials' status.
func (a *App) refreshStorage(n navNode) {
	prefix := n.name
	if n.kind == nodeCredential {
		p := a.projectByDir(n.projectDir)
		if p == nil {
			return
		}
		c, _ := credentialOf(p, n)
		prefix = c.Scope
		a.forgetStatus()
	}
	a.refreshListings(n.projectDir, n.folder, prefix)
	a.bumpStorage()
}

// storageStopListing stops a running listing for n on Escape and collapses n,
// returning true when a running listing was stopped.
func (a *App) storageStopListing(p *project.Project, n navNode) bool {
	cred, ok := credentialOf(p, n)
	if !ok || n.kind == nodeBucketFile {
		return false
	}
	prefix := n.name
	if n.kind == nodeCredential {
		prefix = cred.Scope
	}
	key := bucketKey{p.Dir, cred.ID, prefix, ""}
	if run := a.nav.storage.lists[key]; run != nil && !run.done {
		a.stopListing(key)
		a.nav.collapse(n)
		a.bumpStorage()
		return true
	}
	return false
}

// storageKey handles a navigator keymap command on a chosen storage node,
// returning true when handled.
func (a *App) storageKey(cmd string, p *project.Project, n navNode) bool {
	cred, ok := credentialOf(p, n)
	if !ok {
		return false
	}
	switch cmd {
	case keymap.NavigatorRefresh:
		if n.kind != nodeBucketFile {
			a.refreshStorage(n)
			return true
		}
	case keymap.NavigatorCopyName:
		if n.kind != nodeCredential {
			a.WriteClipboard(n.name)
			return true
		}
	case keymap.NavigatorInsert:
		if n.kind != nodeCredential {
			a.insertBucketRead(n)
			return true
		}
	case keymap.NavigatorStructure:
		if n.kind == nodeCredential {
			a.openStorageSheet(p, cred.ID)
			return true
		}
	case keymap.NavigatorDrop:
		if n.kind == nodeCredential {
			a.deleteStorageCredential(p, cred.ID)
			return true
		}
	}
	return false
}
