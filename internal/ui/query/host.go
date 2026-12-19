package query

import (
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/ui/dataview"
)

// Host is what the query tab needs of the app: the data view's
// host, for its results, and its own dialogs and files.
type Host interface {
	dataview.Host
	CloudHost
	QueryDialogs() *Dialogs
	// AskSnippet asks a name for the editor's selection, kept as a
	// snippet of its project.
	AskSnippet(q *Tab)
	SaveSQLFile(q *Tab, saveAs bool)
	// ScanQueries lists the project's query files again: now, or when
	// they last changed a while ago.
	ScanQueries(p *project.Project, now bool)
	// RemoveQueryFile deletes an untouched query file coordinated with
	// background project scans so Windows does not fail with a sharing violation.
	RemoveQueryFile(path string) error
	// SwitchConnection reopens an editor's file on the connection of its
	// project with that ID, once the user agrees to what closing the
	// editor loses.
	SwitchConnection(q *Tab, id string)
	// OpenQueryFile opens a query file of a project with the caret at a
	// byte offset of its text with \n line endings, as its editor has it.
	OpenQueryFile(path string, at int)
	// Online reports whether the system says the computer is online.
	Online() bool
	// Disconnect disconnects cn once the user agrees to what it loses.
	Disconnect(cn *connection.Conn)
	// Connections are the app's connections, as the navigator lists them,
	// which the editor's AI chat reads.
	Connections() []*connection.Conn
	// ChatDir is the private folder the editor's locked-down AI chat works in.
	ChatDir() string
	// AskExtensions asks to download the DuckDB extensions names that cn
	// needs, then runs then; verb is what follows, as "Run".
	AskExtensions(cn *connection.Conn, names []string, verb string, then func())
}

// CloudHost is what the query tab needs of the app for cloud storage files
// and DuckDB cloud access.
type CloudHost interface {
	// CloudScan is how cn sizes and signs the cloud files a statement
	// names; nil when it reads none, as off DuckDB.
	CloudScan(cn *connection.Conn) *CloudScan
	// StorageSigner names the storage credential of cn's project that
	// signs a write to url, with its environment; nil when cn reads no
	// cloud files.
	StorageSigner(cn *connection.Conn) func(url string) (name string, env db.Environment, ok bool)
	// CloudAccessFile is the file cn opens when it is a DuckDB file, whose
	// cloud access the user turns on and off, and whether it is on; ""
	// for another connection.
	CloudAccessFile(cn *connection.Conn) (path string, on bool)
	// AskCloudAccess asks to let cn's DuckDB file read cloud storage.
	AskCloudAccess(cn *connection.Conn)
	// BucketPaths are the folders, then the files, directly in folder, a
	// cloud URL ending in "/", as the credential of cn's project that
	// signs it lists them, with how far that listing is; with list, the
	// tab waits for the listing, started when it is not kept or failed.
	// Off the credentials' scopes, and for a connection that reads no
	// cloud files, nothing lists.
	BucketPaths(cn *connection.Conn, folder string, list bool) ([]BucketPath, ListingState)
	// StopBucketListing tells that a tab that listed folder for cn waits
	// for it no more: it stops unless something else waits for it.
	StopBucketListing(cn *connection.Conn, folder string)
}
