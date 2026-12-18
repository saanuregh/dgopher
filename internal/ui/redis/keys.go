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
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// keyScanner holds the key-list scan filter, cursor, results and database size.
type keyScanner struct {
	pattern    string // applied
	patternIn  *ui.Signal[string]
	typeFilter *ui.Signal[string]
	keys       []string
	keySet     map[string]bool
	keysVer    *ui.Signal[uint64]
	cursor     db.ScanPos
	scanning   *ui.Signal[bool]
	scanGen    int
	scanCancel context.CancelFunc
	scanDone   *ui.Signal[bool]
	scanErr    *ui.Signal[string]
	dbsize     *ui.Signal[int64]
	dbsizeErr  *ui.Signal[string] // why dbsize is unknown
}

func (k *keyScanner) ensure() {
	if k.patternIn == nil {
		k.patternIn = ui.NewSignal("")
	}
	if k.typeFilter == nil {
		k.typeFilter = ui.NewSignal(allTypes)
	}
	if k.keysVer == nil {
		k.keysVer = ui.NewSignal[uint64](0)
	}
	if k.scanning == nil {
		k.scanning = ui.NewSignal(false)
	}
	if k.scanDone == nil {
		k.scanDone = ui.NewSignal(false)
	}
	if k.scanErr == nil {
		k.scanErr = ui.NewSignal("")
	}
	if k.dbsize == nil {
		k.dbsize = ui.NewSignal[int64](0)
	}
	if k.dbsizeErr == nil {
		k.dbsizeErr = ui.NewSignal("")
	}
}

// treeNodeKind distinguishes an unselected slot, a folder prefix, and a key leaf.
type treeNodeKind uint8

const (
	nodeNone treeNodeKind = iota
	nodeFolder
	nodeKey
)

type treeNode struct {
	kind treeNodeKind
	path string
}

func folderNode(prefix string) treeNode { return treeNode{kind: nodeFolder, path: prefix} }
func keyNode(key string) treeNode       { return treeNode{kind: nodeKey, path: key} }

// keyTree holds the key tree state and its cached folder hierarchy.
type keyTree struct {
	expanded     *ui.Set[treeNode]
	treeSel      *ui.Signal[treeNode]
	children     map[string][]treeNode // folder prefix → its child folders and keys
	folderCounts map[string]int        // folder prefix → descendant keys inside that folder
	treeKey      int                   // len(keys) the tree was built for
	treeVer      uint64                // keysVer the tree was built for
	treeSep      string                // the separator it was built with
}

func (k *keyTree) ensure() {
	if k.expanded == nil {
		k.expanded = ui.NewSet[treeNode]()
	}
	if k.treeSel == nil {
		k.treeSel = ui.NewSignal(treeNode{})
	}
}

func (r *Tab) bumpKeys() {
	r.treeKey = -1
	if r.keysVer != nil {
		r.keysVer.Set(r.keysVer.Peek() + 1)
	}
}

func (r *Tab) cancelScan() {
	r.scanGen++
	if r.scanCancel != nil {
		r.scanCancel()
		r.scanCancel = nil
	}
	if r.scanning != nil {
		r.scanning.Set(false)
	}
}

func (r *Tab) rescan() {
	r.keyScanner.ensure()
	r.cancelScan()
	r.keys, r.keySet, r.cursor = nil, map[string]bool{}, db.ScanPos{}
	r.scanDone.Set(false)
	r.scanErr.Set("")
	r.children, r.folderCounts = nil, nil
	r.bumpKeys()
	r.scan()
}

// scanTimeout bounds a scan's batch of keys.
var scanTimeout = 30 * time.Second

// scan reads the next keys, a thousand at a time, without blocking the
// server as KEYS would.
func (r *Tab) scan() {
	r.keyScanner.ensure()
	if r.closed || r.scanning.Peek() || r.scanDone.Peek() {
		return
	}
	kv := r.conn.KV()
	if kv == nil {
		return
	}
	r.scanning.Set(true)
	gen := r.scanGen
	cursor, pattern := r.cursor, r.pattern
	typ := typeOf(r.typeFilter.Peek(), r.conn.Config.Engine)
	ctx, cancel := context.WithTimeout(context.Background(), scanTimeout)
	r.scanCancel = cancel
	host.BackgroundResetOnPanic(r.a, func() {
		if gen != r.scanGen {
			return
		}
		r.scanning.Set(false)
		r.scanCancel = nil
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
			r.scanning.Set(false)
			r.scanCancel = nil
			r.dbsize.Set(size)
			if sizeErr != nil {
				r.dbsizeErr.Set(sizeErr.Error())
			} else {
				r.dbsizeErr.Set("")
			}
			if err != nil {
				r.scanErr.Set(err.Error())
			} else {
				r.scanErr.Set("")
			}
			// The keys found before an error are kept, and Scan More goes
			// on from the last batch read.
			added := false
			for _, k := range found {
				if !r.keySet[k] {
					r.keySet[k] = true
					r.keys = append(r.keys, k)
					added = true
				}
			}
			r.cursor = cursor
			r.scanDone.Set(done && err == nil)
			if added {
				r.bumpKeys()
			}
		}
	})
}

// buildTree groups the keys by their separator.
func (r *Tab) buildTree() {
	sep := r.conn.Config.Separator()
	var ver uint64
	if r.keysVer != nil {
		ver = r.keysVer.Peek()
	}
	if r.treeKey == len(r.keys) && r.treeVer == ver && r.treeSep == sep && r.children != nil {
		return
	}
	r.treeKey, r.treeVer, r.treeSep = len(r.keys), ver, sep
	r.children = map[string][]treeNode{}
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
					r.children[parent] = append(r.children[parent], folderNode(folder))
				}
				parent, rest = folder, rest[i+len(sep):]
			}
		}
		r.children[parent] = append(r.children[parent], keyNode(k))
	}
}

func (r *Tab) countUnder(prefix string) int {
	return r.folderCounts[prefix]
}

func (r *Tab) keysView(a Host) {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		var tree *ui.TreeElement[treeNode, treeNode]
		ui.Column().Style(s.Padding(widgets.PadBarY, widgets.PadBarX), s.Gap(widgets.Space(widgets.SpaceSM)), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Center)).Children(func() {
				widgets.EnvBadgeForSafety(host.ConnConfig(a, r.conn))
				search := widgets.SearchBox(r.patternIn, "Pattern, e.g. user:*", 0)
				search.OnSubmit(func() {
					r.pattern = r.patternIn.Peek()
					r.rescan()
				})
				keymap.InterceptPending(search.Element)
				host.OnFocusTarget(a, host.FocusFilter, func() bool {
					if !a.KeysTo(r) {
						return false
					}
					search.Focus()
					return search.Focused()
				})
				r.typeButton()
				widgets.IconButton(widgets.IconRefresh, "Refresh the keys").Tooltip(keymap.HintFn("Refresh the keys", keymap.Refresh)).OnClick(func() {
					r.pattern = r.patternIn.Peek()
					r.rescan()
				})
				widgets.IconButton(widgets.IconPlus, "New key").OnClick(func() {
					r.newKey.Set(newNewKeyForm())
				})
				widgets.IconButton(widgets.IconMore, "More").Menu(func(m *ui.Menu) {
					ro := widgets.When(r.isReadOnly(), "The connection is read-only")
					widgets.MenuItem(m.Item("Delete Keys Matching…"), ro).OnClick(func() {
						r.openBulk(bulkDelete)
					})
					m.Separator()
					m.Item("Export Keys…").OnClick(func() {
						r.openBulk(bulkExport)
					})
					widgets.MenuItem(m.Item("Import Keys…"), ro).OnClick(func() {
						r.openBulk(bulkImport)
					})
					m.Separator()
					widgets.MenuItem(m.Item("Run Commands File…"), widgets.When(r.file.Peek() != nil, "A commands file is already running")).OnClick(r.chooseCommandFile)
				})
			})
		})
		ui.Show(func() bool { return r.scanErr.Get() != "" }, func() {
			widgets.FormError(r.scanErr).Style(s.Padding(widgets.Pad(widgets.SpaceSM)))
		})
		widgets.ChosenRows(func() {
			roots := func() []treeNode {
				_ = r.keysVer.Get()
				_ = a.TrackConn(r.conn)
				r.buildTree()
				return r.children[""]
			}
			tree = ui.Tree(roots, func(n treeNode) treeNode { return n }, func(n treeNode) []treeNode {
				if n.kind == nodeFolder {
					return r.children[n.path]
				}
				return nil
			}, func(n treeNode, _ ui.TreeRow) {
				ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Grow(1)).Children(func() {
					sep := r.treeSep
					if n.kind == nodeFolder {
						parent := strings.TrimSuffix(n.path, sep)
						if sep != "" {
							if i := strings.LastIndex(parent, sep); i >= 0 {
								parent = parent[i+len(sep):]
							}
						}
						ui.Icon(widgets.IconSchema).Style(s.TextColor(widgets.MutedColor()), s.FontSize(widgets.IconSmall))
						ui.Text(parent).Style(s.SingleLine(true), s.Grow(1), s.Shrink(1))
						ui.Text(func() string {
							_ = r.keysVer.Get()
							_ = a.TrackConn(r.conn)
							r.buildTree()
							return strconv.Itoa(r.countUnder(n.path))
						}).Style(widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()))
						return
					}
					name := n.path
					if sep != "" {
						if i := strings.LastIndex(strings.TrimSuffix(n.path, sep), sep); i >= 0 {
							name = n.path[i+len(sep):]
						}
					}
					ui.Icon(widgets.IconKey).Style(s.TextColor(widgets.MutedColor()), s.FontSize(widgets.IconSmall))
					ui.Text(name).Style(s.SingleLine(true), s.Grow(1), s.Shrink(1)).Tooltip(n.path)
				})
			}).Expanded(r.expanded).Select(r.treeSel).Style(s.Grow(1)).Label("Keys")
		})
		tree.OnChange(func() {
			if n := r.treeSel.Peek(); n.kind == nodeKey {
				r.open(n.path)
			}
		})
		host.OnFocusTarget(a, host.FocusEditor, func() bool {
			if !a.KeysTo(r) {
				return false
			}
			tree.Focus()
			return tree.Focused()
		})
		keymap.OnElement(tree.Element, keymap.Refresh, func() {
			r.pattern = r.patternIn.Peek()
			r.rescan()
		})
		keymap.OnElementWhen(tree.Element, keymap.DeleteRows, func() bool {
			sel := r.selected.Peek()
			return !r.isReadOnly() && sel != "" && r.treeSel.Peek() == keyNode(sel)
		}, func() {
			r.askDelete(r.selected.Peek())
		})
		// How many keys show, of how many, with the way to read more.
		ui.Row().Style(s.Padding(widgets.PadBarY, widgets.PadBarX), s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Center), s.BorderColor(s.Palette.Border), s.BorderWidth(1, 0, 0, 0)).Children(func() {
			done := func() bool { return r.scanDone.Get() && !r.scanning.Get() }
			ui.Show(done, func() {
				widgets.Appear(ui.Text("Scan complete").Key("scan-complete").Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor())))
			}, func() {
				// One button, so its label eases from Scan More to Scanning….
				label := func() string {
					if r.scanning.Get() {
						return "Scanning…"
					}
					return "Scan More"
				}
				why := func() string {
					return widgets.When(r.scanning.Get(), "The scan is running")
				}
				widgets.OnClick(widgets.MorphButton(label).Key("scan-more"), why, r.scan)
			})
			ui.Spacer()
			ui.Text(func() string {
				_ = r.keysVer.Get()
				if errText := r.dbsizeErr.Get(); errText != "" {
					return fmt.Sprintf("%d keys; total unknown: %s", len(r.keys), widgets.OneLine(errText, 80))
				}
				return fmt.Sprintf("%d of %d keys", len(r.keys), r.dbsize.Get())
			}).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
		})
	})
	ui.DynamicOn(r.newKey.Get, func(f *newKeyForm) {
		if f != nil {
			r.newKeyView(f)
		}
	})
	ui.DynamicOn(r.bulk.Get, func(b *bulkDialog) {
		if b != nil {
			r.bulkView(b)
		}
	})
}

// typeButton lists the keys of one type: beside the pattern, as both say
// which keys to list. It is an icon while every type shows, and names
// the type once one is chosen, so that the pattern keeps its room.
func (r *Tab) typeButton() {
	ui.DynamicOn(r.typeFilter.Get, func(tf string) {
		var b ui.Element
		if tf == allTypes {
			b = widgets.IconButton(widgets.IconListFilter, "Type").Key("type").Tooltip("List the keys of one type")
		} else {
			b = widgets.IconPill(widgets.IconDropdown, tf, true).Key("type").Label("Type").Tooltip("Only " + tf + " keys are listed")
		}
		b.Menu(func(m *ui.Menu) {
			has := func(string) bool { return false }
			if kv := r.conn.KV(); kv != nil {
				has = kv.HasCommand
			}
			for _, t := range typeChoices(has) {
				t := t
				m.Item(t).Radio(t == r.typeFilter.Peek()).OnClick(func() {
					r.typeFilter.Set(t)
					r.rescan()
				})
			}
		})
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
			r.bumpKeys()
			r.selected.Set("")
		})
	})
}
