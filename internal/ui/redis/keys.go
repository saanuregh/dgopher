package redis

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo/ui"
)

// keyScanner holds the key-list scan filter, cursor, results and database size.
type keyScanner struct {
	pattern    string // applied
	patternIn  string
	typeFilter string
	keys       []string
	keySet     map[string]bool
	cursor     db.ScanPos
	scanning   bool
	scanGen    int
	scanCancel context.CancelFunc
	scanDone   bool
	scanErr    string
	dbsize     int64
	dbsizeErr  string // why dbsize is unknown
}

// keyTree holds the key outline state and its cached folder hierarchy.
type keyTree struct {
	tree         ui.OutlineState[string]
	treeRow      int
	children     map[string][]string // prefix → its children, folders ending in the separator
	folderCounts map[string]int      // folder prefix → keys with that prefix
	treeKey      int                 // len(keys) the tree was built for
	treeSep      string              // the separator it was built with
}

func (r *Tab) cancelScan() {
	r.scanGen++
	if r.scanCancel != nil {
		r.scanCancel()
		r.scanCancel = nil
	}
	r.scanning = false
}

func (r *Tab) rescan() {
	r.cancelScan()
	r.keys, r.keySet, r.cursor, r.scanDone, r.scanErr = nil, map[string]bool{}, db.ScanPos{}, false, ""
	r.children, r.folderCounts, r.treeKey = nil, nil, -1
	r.scan()
}

// scanTimeout bounds a scan's batch of keys.
var scanTimeout = 30 * time.Second

// scan reads the next keys, a thousand at a time, without blocking the
// server as KEYS would.
func (r *Tab) scan() {
	if r.closed || r.scanning || r.scanDone {
		return
	}
	kv := r.conn.KV()
	if kv == nil {
		return
	}
	r.scanning = true
	gen := r.scanGen
	cursor, pattern := r.cursor, r.pattern
	typ := typeOf(r.typeFilter, r.conn.Config.Engine)
	ctx, cancel := context.WithTimeout(context.Background(), scanTimeout)
	r.scanCancel = cancel
	host.BackgroundResetOnPanic(r.a, func() {
		if gen != r.scanGen {
			return
		}
		r.scanning, r.scanCancel = false, nil
	}, func() func() {
		defer cancel()
		var found []string
		var done bool
		var err error
		for {
			var batch []string
			batch, cursor, done, err = kv.Scan(ctx, cursor, pattern, typ, 500)
			found = append(found, batch...)
			if err != nil || done || len(found) >= 1000 {
				break
			}
		}
		// Counted apart: the scan may have used up its time.
		var size int64
		var sizeErr error
		if !errors.Is(ctx.Err(), context.Canceled) {
			sizeCtx, cancelSize := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancelSize()
			size, sizeErr = kv.DBSize(sizeCtx)
		}
		return func() {
			if gen != r.scanGen {
				return
			}
			r.scanning, r.scanCancel = false, nil
			r.dbsize, r.dbsizeErr = size, ""
			if sizeErr != nil {
				r.dbsizeErr = sizeErr.Error()
			}
			r.scanErr = ""
			if err != nil {
				r.scanErr = err.Error()
			}
			// The keys found before an error are kept, and Scan More goes
			// on from the last batch read.
			for _, k := range found {
				if !r.keySet[k] {
					r.keySet[k] = true
					r.keys = append(r.keys, k)
				}
			}
			r.cursor = cursor
			r.scanDone = done && err == nil
		}
	})
}

// buildTree groups the keys by their separator.
func (r *Tab) buildTree() {
	sep := r.conn.Config.Separator()
	if r.treeKey == len(r.keys) && r.treeSep == sep && r.children != nil {
		return
	}
	r.treeKey, r.treeSep = len(r.keys), sep
	r.children = map[string][]string{}
	r.folderCounts = map[string]int{"": len(r.keys)}
	seen := map[string]bool{}
	for _, k := range slices.Sorted(slices.Values(r.keys)) {
		parent := ""
		if sep != "" {
			rest := k
			for {
				i := strings.Index(rest, sep)
				if i < 0 || i == len(rest)-len(sep) {
					break
				}
				folder := parent + rest[:i+len(sep)]
				r.folderCounts[folder]++
				if !seen[folder] {
					seen[folder] = true
					r.children[parent] = append(r.children[parent], folder)
				}
				parent, rest = folder, rest[i+len(sep):]
			}
			if strings.HasSuffix(k, sep) {
				r.folderCounts[k]++
			}
		}
		r.children[parent] = append(r.children[parent], k)
	}
}

func isFolder(node string, r *Tab) bool {
	return strings.HasSuffix(node, r.treeSep) && !r.keySet[node]
}

func (r *Tab) countUnder(prefix string) int {
	return r.folderCounts[prefix]
}

func (r *Tab) keysView(c *ui.Context, a Host) {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	ui.Column(c).Fill().Children(func() {
		ui.Column(c).Padding(widgets.PadBarY, widgets.PadBarX).Gap(6).BorderWidth(0, 0, 1, 0).BorderColor(th.Border).Children(func() {
			ui.Row(c).Gap(6).Children(func() {
				search := widgets.SearchBox(c, &r.patternIn, "Pattern, e.g. user:*", 0)
				if search.Submitted() {
					r.pattern = r.patternIn
					r.rescan()
				}
				if want := a.FocusWant(); *want == host.FocusFilter && a.KeysTo(r) && search.Focus().Focused() {
					*want = host.FocusNone
				}
				r.typeButton(c)
				if widgets.IconButton(c, widgets.IconRefresh, keymap.Hint("Refresh the keys", keymap.Refresh)).Clicked() || keymap.ListPressed(c, &r.tree.List, keymap.Refresh) {
					r.pattern = r.patternIn
					r.rescan()
				}
				if widgets.IconButton(c, widgets.IconPlus, "New key").Clicked() {
					r.newKey = &newKeyForm{open: true, typ: "string"}
				}
				widgets.IconButton(c, widgets.IconMore, "More").Menu(func(m *ui.Menu) {
					ro := widgets.When(r.conn.Config.ReadOnly, "The connection is read-only")
					if widgets.MenuItem(m.Item("Delete Keys Matching…"), ro).Chosen() {
						r.openBulk(bulkDelete)
					}
					m.Separator()
					if m.Item("Export Keys…").Chosen() {
						r.openBulk(bulkExport)
					}
					if widgets.MenuItem(m.Item("Import Keys…"), ro).Chosen() {
						r.openBulk(bulkImport)
					}
					m.Separator()
					if widgets.MenuItem(m.Item("Run Commands File…"), widgets.When(r.file != nil, "A commands file is already running")).Chosen() {
						r.chooseCommandFile()
					}
				})
			})
		})
		if r.scanErr != "" {
			ui.Text(c, r.scanErr).TextColor(th.Danger).Padding(8)
		}
		r.buildTree()
		var tree ui.Element
		widgets.ChosenRows(c, func() {
			tree = ui.Outline(c, &r.tree, r.children[""], func(n string) []string {
				if isFolder(n, r) {
					return r.children[n]
				}
				return nil
			}, func(n string) {
				ui.Row(c).Gap(6).Grow(1).Children(func() {
					sep := r.treeSep
					if isFolder(n, r) {
						parent := strings.TrimSuffix(n, sep)
						if i := strings.LastIndex(parent, sep); i >= 0 {
							parent = parent[i+len(sep):]
						}
						ui.Icon(c, widgets.IconSchema).TextColor(pal.Muted).FontSize(widgets.IconSmall)
						ui.Text(c, parent).SingleLine().Grow(1).Shrink(1)
						ui.Text(c, strconv.Itoa(r.countUnder(n))).FontSize(widgets.TextMeta).TextColor(pal.Muted)
						return
					}
					name := n
					if i := strings.LastIndex(strings.TrimSuffix(n, sep), sep); i >= 0 {
						name = n[i+len(sep):]
					}
					ui.Icon(c, widgets.IconKey).TextColor(pal.Muted).FontSize(widgets.IconSmall)
					ui.Text(c, name).SingleLine().Grow(1).Shrink(1).Tooltip(n)
				})
			}).Grow(1).Label("Keys")
		})
		if want := a.FocusWant(); *want == host.FocusEditor && a.KeysTo(r) && r.tree.List.Focus(c) {
			*want = host.FocusNone // the tab chosen by its key takes the keys
		}
		if keymap.ListPressed(c, &r.tree.List, keymap.DeleteRows) && !r.conn.Config.ReadOnly && r.selected != "" && r.treeRow >= 0 && r.treeRow < r.tree.Rows() && r.tree.Item(r.treeRow) == r.selected {
			r.askDelete(r.selected)
		}
		if tree.Changed() && r.treeRow >= 0 && r.treeRow < r.tree.Rows() {
			if n := r.tree.Item(r.treeRow); !isFolder(n, r) {
				r.open(n)
			}
		}
		// How many keys show, of how many, with the way to read more.
		ui.Row(c).Padding(widgets.PadBarY, widgets.PadBarX).Gap(6).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(th.Border).Children(func() {
			count := func() {
				ui.Spacer(c)
				text := fmt.Sprintf("%d of %d keys", len(r.keys), r.dbsize)
				if r.dbsizeErr != "" {
					text = fmt.Sprintf("%d keys; total unknown: %s", len(r.keys), widgets.OneLine(r.dbsizeErr, 80))
				}
				ui.Text(c, text).FontSize(widgets.TextSmall).TextColor(pal.Muted)
			}
			if r.scanDone && !r.scanning {
				widgets.Appear(ui.Text(c.Key("scan-complete"), "Scan complete").FontSize(widgets.TextSmall).TextColor(pal.Muted))
				count()
				return
			}
			// One button, so its label eases from Scan More to Scanning….
			label := "Scan More"
			if r.scanning {
				label = "Scanning…"
			}
			if widgets.Clicked(widgets.MorphButton(c.Key("scan-more"), label), widgets.When(r.scanning, "The scan is running")) {
				r.scan()
			}
			count()
		})
	})
	r.newKeyView(c)
	r.bulkView(c)
}

// typeButton lists the keys of one type: beside the pattern, as both say
// which keys to list. It is an icon while every type shows, and names
// the type once one is chosen, so that the pattern keeps its room.
func (r *Tab) typeButton(c *ui.Context) {
	var b ui.Element
	if r.typeFilter == allTypes {
		b = widgets.IconButton(c.Key("type"), widgets.IconListFilter, "Type").Tooltip("List the keys of one type")
	} else {
		b = widgets.IconPill(c.Key("type"), widgets.IconDropdown, r.typeFilter, true).Label("Type").Tooltip("Only " + r.typeFilter + " keys are listed")
	}
	b.Menu(func(m *ui.Menu) {
		for _, t := range typeChoices(r.conn.KV().HasCommand) {
			if m.Item(t).Radio(t == r.typeFilter).Chosen() {
				r.typeFilter = t
				r.rescan()
			}
		}
	})
}

// askDelete deletes a key once the user agrees.
func (r *Tab) askDelete(key string) {
	r.a.AskDiscard("Delete "+key+"?", "The key and its value are removed from "+r.conn.Config.Name+".", "Delete", func() {
		// UNLINK frees the value's memory aside; servers before 4 lack it.
		// A server before Redis 4 knows DEL alone.
		r.review([]string{"UNLINK", key}, []string{"DEL", key}, "", func() {
			delete(r.keySet, key)
			if i := slices.Index(r.keys, key); i >= 0 {
				r.keys = slices.Delete(r.keys, i, i+1)
			}
			r.treeKey = -1
			r.selected = ""
		})
	})
}
