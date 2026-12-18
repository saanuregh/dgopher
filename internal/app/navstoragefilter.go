package app

import (
	"strings"
	"time"

	"dgopher/internal/cloudstorage"
	"dgopher/internal/project"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The navigator's filter in a folder listed past the cap: the names
// there that start with the text typed are listed again once typing
// pauses, and show under the capped list, marked as the filter's.

// filterListDelay is how long typing in the filter pauses before a
// capped folder is listed for it.
const filterListDelay = 300 * time.Millisecond

// storageFilter is the filter's text as capped folders list it: due
// once typing paused on it.
type storageFilter struct {
	text  string
	due   bool
	timer *time.Timer
	gen   int
}

// The notes of a capped folder's filter listing begin with these.
const (
	noteMatchesFor     = "Matches for “"
	noteListingMatches = "Listing matches for “"
	noteNoMatches      = "No names start with “"
)

// isMatchesNote tells a note of a capped folder's filter listing, which
// the filter shows though no name of it matches.
func isMatchesNote(n navNode) bool {
	return isStorageNote(n) && (strings.HasPrefix(n.name, noteMatchesFor) ||
		strings.HasPrefix(n.name, noteListingMatches) || strings.HasPrefix(n.name, noteNoMatches))
}

// storageFilterSync takes up the filter's text, each frame: once it
// changes, the listings for the text before stop and are forgotten, and
// the pause starts again when the text is listable.
func (a *App) storageFilterSync(text string) {
	f := &a.nav.storage.filter
	if text == f.text {
		return
	}
	if f.timer != nil {
		f.timer.Stop()
		f.timer = nil
	}
	f.text, f.due = text, false
	f.gen++
	for key, l := range a.nav.storage.lists {
		if key.match != "" {
			l.stop()
			delete(a.nav.storage.lists, key)
		}
	}
	if !f.listable() {
		return
	}
	gen := f.gen
	f.timer = time.AfterFunc(filterListDelay, func() {
		a.Post(func() {
			if f.gen == gen {
				f.timer, f.due = nil, true
				a.bumpStorage()
			}
		})
	})
}

// listable says whether the text is listed: a text with "/" names no
// object at the folder's level.
func (f storageFilter) listable() bool {
	return f.text != "" && !strings.Contains(f.text, "/")
}

// matchesKey is the key of the filter's listing of key's folder.
func (a *App) matchesKey(key bucketKey) bucketKey {
	key.match = globEscape(a.nav.storage.filter.text)
	return key
}

// filterMatches are the rows the filter adds under a capped folder: a
// note, then the folders and files starting with its text that loaded,
// the capped list, lacks. The filter's listing has its own key, so it
// stops no other; the open row waits for it.
func (a *App) filterMatches(p *project.Project, c cloudstorage.Credential, key bucketKey, loaded []bucketEntry) []navNode {
	f := a.nav.storage.filter
	if !f.listable() {
		return nil
	}
	note := func(text string) navNode { return storageNote(p, c.ID, key.prefix, text) }
	quoted := f.text + "”"
	if !f.due {
		return []navNode{note(noteListingMatches + quoted + "…")}
	}
	l := a.listing(p, c, a.matchesKey(key))
	l.shown = true
	switch {
	case !l.done:
		return []navNode{note(noteListingMatches + quoted + "…")}
	case l.err != nil:
		return a.errorNote(note(noteMatchesFor+quoted+": "+l.err.title), *l.err)
	}
	have := make(map[string]bool, len(loaded))
	for _, e := range loaded {
		have[e.url] = true
	}
	out := []navNode{}
	for _, e := range l.page.entries {
		if have[e.url] {
			continue
		}
		kind := nodeBucketFile
		if e.folder {
			kind = nodeBucketFolder
		}
		out = append(out, navNode{kind: kind, projectDir: p.Dir, folder: c.ID, name: e.url, under: key.prefix})
	}
	head := noteMatchesFor + quoted
	switch {
	case len(l.page.entries) == 0:
		head = noteNoMatches + quoted
	case l.page.capped:
		head += " · list incomplete"
	}
	return append([]navNode{note(head)}, out...)
}

// matchesNoteRow draws a note of a capped folder's filter listing.
func (a *App) matchesNoteRow(n navNode) {
	c := ui.Current()
	tip := "Names in this folder starting with “" + a.nav.storage.filter.text + "”, listed again past the 10,000-object cap. Case-sensitive."
	if strings.HasPrefix(n.name, noteListingMatches) {
		noteSpinner()
		key := a.matchesKey(bucketKey{n.projectDir, n.folder, n.under, ""})
		a.pollStorage(c, func() bool {
			if !a.nav.storage.filter.due {
				return false
			}
			l := a.nav.storage.lists[key]
			return l == nil || l.done
		}, nil)
	} else {
		ui.Icon(widgets.IconSearch).Style(s.TextColor(widgets.MutedColor()), s.FontSize(widgets.IconSmall))
	}
	ui.Text(n.name).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.SingleLine(true)).Tooltip(tip)
}
