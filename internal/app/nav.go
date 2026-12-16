package app

import (
	"slices"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

type nodeKind uint8

const (
	nodeProject     nodeKind = iota
	nodeConnections          // the connections of a project
	nodeQueries              // the query files of a project
	nodeQueryFile            // named by its path in the section, as a dashboard and a model
	nodeDashboards           // the dashboards of a project
	nodeDashboard
	nodeModels // the data models of a project
	nodeModel
	nodeFileFolder // a folder of a section of a project's files (filesections.go)
	nodeBookmarks  // the bookmarks of a project (bookmarks.go)
	nodeBookmark   // named by its project.Bookmark's Target
	nodeConnFolder // a folder of a project's connections, named by its path
	nodeConn
	nodeDatabase
	nodeSchema
	nodeFolder // the tables, views or items of a kind of a schema, or a table's partitions
	nodeObject
	nodeColumn
	nodeItem // a routine, trigger, sequence, type and the like
	nodeInfo // loading, an error, or nothing there
	// A document engine's: a database, its Collections or Views folder
	// (folder docCollections or docViews), a collection or view (name),
	// and an index of a collection (name: the collection, \x00, the
	// index).
	nodeDocDatabase
	nodeDocFolder
	nodeDocCollection
	nodeDocIndex
	// A project's storage credentials (navstorage.go): their heading, a
	// credential (folder: its ID), and a folder or a file of what it
	// signs (name: its URL; folder: the credential's ID; under: the URL
	// of the folder listed it).
	nodeStorage
	nodeCredential
	nodeBucketFolder
	nodeBucketFile
)

// The folders of a schema besides those of its items, by their kind;
// partitions are a table's.
const (
	folderTables     = ""
	folderViews      = "views"
	folderPartitions = string(db.ItemPartition)
)

// navNode is an item of the navigator's tree.
type navNode struct {
	kind nodeKind
	// projectDir is the folder of a project's own nodes: the project, its
	// sections, their files, and their notes. The nodes of a connection
	// are named by its ID alone, unique across projects.
	projectDir string
	conn       string
	database   string
	schema     string
	// name is an object's, a table's for its partitions' folder, or, for
	// an item, its kind and label (itemName).
	name   string
	folder string // a folder's: folderTables, folderViews, or an item kind
	// section is a nodeFileFolder's: the kind of its section's heading.
	section nodeKind
	// files is set for a project's node in the pane of the projects'
	// files, which holds its query files, dashboards and data models;
	// the one of the database tree holds its connections.
	files bool
	// under is a note's: the node it is under, which tells it from the
	// same note elsewhere, as Loading… under two databases (noteUnder).
	under string
}

// flatNavRow is one visible row of a navigator pane, with its depth in the
// tree.
type flatNavRow struct {
	node  navNode
	depth int
}

// navPane is one of the navigator's two trees with its expanded set, chosen
// node, and last flattened rows.
type navPane struct {
	open *ui.Set[navNode]
	sel  *ui.Signal[navNode]
	// rows are the visible rows in tree order as last computed; rowsVer
	// increments whenever rows changes.
	rows    []flatNavRow
	rowsVer *ui.Signal[uint64]
	// chose is the node chosen when skipNotes last ran, which a choice moved
	// from.
	chose navNode
	// tree is the currently mounted ui.TreeElement when the sidebar is shown.
	tree *ui.TreeElement[navNode, navNode]
}

func (p *navPane) init() {
	p.open = ui.NewSet[navNode]()
	p.sel = ui.NewSignal(navNode{})
	p.rowsVer = ui.NewSignal[uint64](0)
}

// Rows returns the number of visible rows in the pane.
func (p *navPane) Rows() int { return len(p.rows) }

// Item returns the node at row index i.
func (p *navPane) Item(i int) navNode { return p.rows[i].node }

// Depth returns the tree depth of row index i.
func (p *navPane) Depth(i int) int { return p.rows[i].depth }

// indexOf returns the row index of target in the pane's current rows, or -1.
func (p *navPane) indexOf(target navNode) int {
	for i, r := range p.rows {
		if r.node == target {
			return i
		}
	}
	return -1
}

// chosen is the pane's chosen node, if it is currently visible.
func (p *navPane) chosen() (navNode, bool) {
	if p.rowsVer != nil {
		p.rowsVer.Get()
	}
	if p.sel == nil {
		return navNode{}, false
	}
	n := p.sel.Get()
	if n == (navNode{}) || p.indexOf(n) < 0 {
		return navNode{}, false
	}
	return n, true
}

// selectNode selects target and scrolls it into view if present in the pane's
// current rows, returning true when found.
func (p *navPane) selectNode(target navNode) bool {
	i := p.indexOf(target)
	if i < 0 {
		return false
	}
	p.sel.Set(target)
	if p.tree != nil {
		p.tree.ScrollTo(i, 0)
	}
	return true
}

// selectIndex selects row i (or clears selection when i < 0) and scrolls it
// into view.
func (p *navPane) selectIndex(i int) {
	if i < 0 || i >= len(p.rows) {
		p.sel.Set(navNode{})
		return
	}
	p.sel.Set(p.rows[i].node)
	if p.tree != nil {
		p.tree.ScrollTo(i, 0)
	}
}

// setRows updates the pane's flattened rows and bumps rowsVer when changed.
func (p *navPane) setRows(rows []flatNavRow) bool {
	if slices.Equal(p.rows, rows) {
		return false
	}
	p.rows = rows
	p.rowsVer.Set(p.rowsVer.Peek() + 1)
	return true
}

// navState is the navigator: the tree of the connections and what their
// databases hold (tree), and above it the pane of the projects' files (files).
// A node is in one of the two by its kind.
type navState struct {
	tree  navPane
	files navPane
	// inFiles is whether the files pane, not the database tree, had the keys
	// last; inFilesSig mirrors it for reactive styling.
	inFiles    bool
	inFilesSig *ui.Signal[bool]
	// sideH is the height the two panes share as last laid out, and above is
	// the files pane's reactive height passed to SplitVertical.
	sideH *ui.Signal[float32]
	above *ui.Signal[float32]
	// notes are where the notes of the database tree start, read from
	// its rows once when rows change (noteStart).
	notes     map[noteAt]rowStart
	notesRead bool
	// shown is the tab in front the navigator last followed; reveal is
	// its node, until the tree shows it, and opened the nodes opened to
	// show it.
	shown  widgets.Tab
	reveal *navNode
	opened map[navNode]bool
	// openRevealed is the node to open once revealed, as a bookmark's.
	openRevealed *navNode
	// filter is the text typed in the navigator's box, and needle what
	// the tree last took of it, in lower case; openBefore are the nodes
	// open before the filter, which clearing it opens again, and
	// pickMatch asks for the first match to be chosen once the tree
	// shows the filter's rows (navfilter.go).
	filter     *ui.Signal[string]
	needle     string
	needleSig  *ui.Signal[string]
	openBefore []navNode
	pickMatch  bool
	// holds says, during a pass, whether a node holds a match (navHolds).
	holds map[navNode]bool
	// hasKeys is whether either tree currently has focus.
	hasKeys      bool
	treeFocused  bool
	filesFocused bool
	// memory is the memory the app uses, as the sidebar's foot shows it.
	memory memoryUse
	// databasesKept are the databases last kept of each connection, by
	// its ID, a line each (keepKnownDatabases).
	databasesKept map[string]string
	// listed are the headings opened as they first showed: a project's
	// Connections, Queries, Bookmarks, and Storage; inSync is true while
	// syncHeadings runs outside an owned scope.
	listed map[navNode]bool
	inSync bool
	// schemas are, by project, the schemas chosen to show of each
	// connection's databases (navschemas.go).
	schemas    map[*project.Project]map[string][]string
	schemasVer *ui.Signal[uint64]
	// openConns are the IDs of the connections currently open in the tree:
	// one added since connects automatically.
	openConns map[string]bool
	// errors are the errors of the notes that say one, by note, refreshed as
	// the tree's rows recompute: a note's text is a line of its error, so one
	// whose error changes is a new note.
	errors map[navNode]navError
	// raised are the whole errors of the notes raised already, kept
	// until the note's error is gone or changes.
	raised map[navNode]string
	// docs are the catalogs of the document connections, by ID
	// (navmongo.go).
	docs    map[string]*docCatalog
	docsVer *ui.Signal[uint64]
	// storage is what the Storage heading shows: the buckets' listings and
	// the credentials' states (bucketlist.go).
	storage    navStorage
	storageVer *ui.Signal[uint64]
}

// navSpacing is the unit of the room the navigator's rows leave around
// their text (ui.Theme's Spacing), which makes a row about 24 high.
const navSpacing = 3

func (n *navState) init() {
	n.tree.init()
	n.files.init()
	n.inFilesSig = ui.NewSignal(false)
	n.sideH = ui.NewSignal[float32](0)
	n.above = ui.NewSignal[float32](navFilesMinHeight)
	n.filter = ui.NewSignal("")
	n.needleSig = ui.NewSignal("")
	n.openConns = map[string]bool{}
	n.schemasVer = ui.NewSignal[uint64](0)
	n.docsVer = ui.NewSignal[uint64](0)
	n.storageVer = ui.NewSignal[uint64](0)
	n.memory.init()
}

// panes are the database tree and the pane of the projects' files, in
// that order.
func (n *navState) panes() [2]*navPane {
	return [2]*navPane{&n.tree, &n.files}
}

func (n *navState) setInFiles(v bool) {
	n.inFiles = v
	if n.inFilesSig != nil {
		n.inFilesSig.Set(v)
	}
}

// filesOpenNodes returns the currently expanded nodes in the files pane.
func (n *navState) filesOpenNodes() []navNode {
	return n.files.open.PeekKeys()
}

// inFilesPane reports whether a node shows in the pane of the projects'
// files: a section of them, a file, or a project's node there.
func inFilesPane(n navNode) bool {
	switch n.kind {
	case nodeQueries, nodeQueryFile, nodeDashboards, nodeDashboard, nodeModels, nodeModel, nodeFileFolder, nodeBookmarks, nodeBookmark,
		nodeStorage, nodeCredential, nodeBucketFolder, nodeBucketFile:
		return true
	}
	return n.files
}

// paneOf is the pane a node shows in.
func (n *navState) paneOf(node navNode) *navPane {
	if inFilesPane(node) {
		return &n.files
	}
	return &n.tree
}

// isOpen reports whether a node shows its children, in its pane.
func (n *navState) isOpen(node navNode) bool { return n.paneOf(node).open.Has(node) }

// skipNotes keeps the choice off a note, as "Loading…" or "No tables",
// which nothing is done with: it goes on to the next row the way it moved,
// else back where it was. A note of an error is chosen, as Enter raises it.
func (a *App) skipNotes(pane *navPane) {
	rows := pane.Rows()
	cur := pane.sel.Peek()
	r := pane.indexOf(cur)
	was := pane.indexOf(pane.chose)
	skipped := func(i int) bool {
		n := pane.Item(i)
		_, isError := a.nav.errors[n]
		return n.kind == nodeInfo && !isError
	}
	if r >= 0 && r < rows && skipped(r) {
		step := 1
		if was >= 0 && r < was {
			step = -1
		}
		to := -1
		if was >= 0 && was < rows && !skipped(was) {
			to = was
		}
		for i := r; i >= 0 && i < rows; i += step {
			if !skipped(i) {
				to = i
				break
			}
		}
		pane.selectIndex(to)
		cur = pane.sel.Peek()
	}
	pane.chose = cur
}

// expand opens a node, in its pane; collapse closes it.
func (n *navState) expand(node navNode)   { n.paneOf(node).open.Add(node) }
func (n *navState) collapse(node navNode) { n.paneOf(node).open.Delete(node) }

// paneRoots are a pane's roots: what the one project holds there, the
// heading of its connections or its sections of files, or the projects
// when there are several.
func (a *App) paneRoots(files bool) []navNode {
	if len(a.projects) == 1 {
		p := a.projects[0]
		if !files {
			// One heading over the connections closes them all, which
			// brings the files up to it. It costs the tables no level: a
			// heading does not indent what it holds (isHead).
			conns := navNode{kind: nodeConnections, projectDir: p.Dir}
			a.openHeading(conns)
			return []navNode{conns}
		}
		return a.projectChildren(navNode{kind: nodeProject, projectDir: p.Dir, files: files})
	}
	roots := make([]navNode, len(a.projects))
	for i, p := range a.projects {
		roots[i] = navNode{kind: nodeProject, projectDir: p.Dir, files: files}
	}
	return roots
}

// activate does what a double click on a node does.
func (a *App) activate(n navNode) {
	if e, ok := a.nav.errors[n]; ok {
		a.showNavError(e)
		return
	}
	if cn := a.failedConn(n); cn != nil {
		a.showConnError(cn)
		return
	}
	switch n.kind {
	case nodeProject, nodeConnections, nodeConnFolder, nodeQueries, nodeDashboards, nodeModels, nodeFileFolder, nodeBookmarks:
		if a.nav.isOpen(n) {
			a.nav.collapse(n)
		} else {
			a.nav.expand(n)
		}
		return
	case nodeStorage, nodeCredential, nodeBucketFolder, nodeBucketFile:
		a.activateStorage(n)
		return
	case nodeBookmark:
		if p := a.projectByDir(n.projectDir); p != nil {
			if b, ok := a.bookmark(p, n); ok {
				a.openBookmark(p, b)
			}
		}
		return
	case nodeQueryFile, nodeDashboard, nodeModel:
		p := a.projectByDir(n.projectDir)
		switch {
		case p == nil:
		case n.kind == nodeQueryFile:
			a.openQueryFile(p, n.name, nil)
		case n.kind == nodeDashboard:
			a.openDashboard(p, filePath(p, n))
		default:
			a.openModel(p, filePath(p, n))
		}
		return
	}
	cn := a.connByID(n.conn)
	if cn == nil {
		return
	}
	switch n.kind {
	case nodeConn:
		a.activateConnection(cn, n)
	case nodeObject:
		if cn, obj, ok := a.object(n); ok {
			a.OpenTable(cn, n.database, obj, dataview.PageData)
		}
	case nodeItem:
		if cn, it, ok := a.item(n); ok {
			a.openItem(cn, n.database, it)
		}
	case nodeDocCollection:
		a.openMongoCollection(cn, n.database, n.name)
	case nodeDatabase, nodeSchema, nodeFolder, nodeDocDatabase, nodeDocFolder:
		if a.nav.isOpen(n) {
			a.nav.collapse(n)
		} else {
			a.nav.expand(n)
		}
	}
}

// activateConnection opens a connection's node: the key browser for a
// key-value engine, which has no tree of schemas, the console for a
// document engine, and otherwise connects and expands the node.
func (a *App) activateConnection(cn *connection.Conn, n navNode) {
	switch {
	case cn.Config.Engine.IsKeyValue():
		a.openRedis(cn)
		return
	case cn.Config.Engine.IsDocument():
		a.openMongoConsole(cn, "")
		return
	}
	a.connectNode(cn, n)
}

// connectNode connects cn, opening its node n and then where it starts.
func (a *App) connectNode(cn *connection.Conn, n navNode) {
	if a.nav.openConns == nil {
		a.nav.openConns = map[string]bool{}
	}
	a.nav.openConns[cn.Config.ID] = true
	a.nav.expand(n)
	a.Connect(cn, func() { a.expandDefaults(cn) })
}

// expandDefaults opens the database and schema the connection starts in.
func (a *App) expandDefaults(cn *connection.Conn) {
	a.nav.expand(navNode{kind: nodeConn, conn: cn.Config.ID})
	if cn.DefaultSchema == "" && cn.Schemas[""] == nil {
		cn.ExpandWhenLoaded = true // once the schemas arrive
		return
	}
	if cn.DefaultSchema != "" {
		a.nav.expand(navNode{kind: nodeSchema, conn: cn.Config.ID, schema: cn.DefaultSchema})
		a.nav.expand(navNode{kind: nodeFolder, conn: cn.Config.ID, schema: cn.DefaultSchema})
	}
}
