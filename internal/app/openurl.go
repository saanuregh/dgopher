package app

import (
	"path/filepath"
	"slices"
	"strings"

	"dgopher/internal/cloudstorage"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/fileimport"
	"dgopher/internal/project"
	"dgopher/internal/ui/widgets"
)

// The messages of Open URL for what it cannot open.
const (
	urlNotSupported = "Not a URL DGopher can open. Use s3://, gs://, r2://, az:// or https://."
	urlNotReadable  = "DGopher reads CSV, JSON and Parquet files from a URL."
	urlNoneYet      = "No URL opened yet."
)

// openURLPalette opens the palette as Open URL: a URL typed or pasted
// opens in an editor on Files (DuckDB), or is imported.
func (a *App) openURLPalette() {
	a.dialogSlots.palette = &paletteState{open: true, urls: true, shownQ: "\x00"}
}

// urlRows are Open URL's rows for what is typed in p, the current
// project's: the recent URLs when nothing is, else Open and Import, or a
// message saying why the URL cannot be opened.
func (a *App) urlRows(p *project.Project, typed string) (rows []paletteItem, heading, message string) {
	var creds []cloudstorage.Credential
	if p != nil {
		creds = p.StorageCredentials
	}
	if typed == "" {
		for _, u := range loadRecentURLs(p) {
			signer, _ := urlSigner(creds, u)
			rows = append(rows, paletteItem{title: u, detail: signer, group: "Command", icon: widgets.IconTable, run: func() { a.openURL(p, u) }})
		}
		if len(rows) == 0 {
			return nil, "", urlNoneYet
		}
		return rows, "RECENT", ""
	}
	format, why := urlFormat(typed)
	if why != "" {
		return nil, "", why
	}
	_, signs := urlSigner(creds, typed)
	rows = []paletteItem{
		{title: "Open", detail: format.Label() + " · " + signs, keys: "↵", group: "Command", icon: widgets.IconTable, run: func() { a.openURL(p, typed) }},
		{title: "Import into a Connection…", keys: "⌥↵", group: "Command", icon: widgets.IconDownload, run: func() { a.importURL(p, typed) }},
	}
	if kind, scope, ok := uncoveredBucket(creds, typed); ok && p != nil {
		rows = append(rows, paletteItem{title: "New Storage Credential for " + scope + "…", group: "Command", icon: widgets.IconKey,
			run: func() { a.openNewStorageSheet(p, kind, scope) }})
	}
	return rows, "", ""
}

// uncoveredBucket is the kind and bucket of a cloud URL no credential
// signs, for a new credential's Kind and Scope.
func uncoveredBucket(creds []cloudstorage.Credential, url string) (cloudstorage.Kind, string, bool) {
	if _, ok := cloudstorage.Signer(creds, url); ok {
		return "", "", false
	}
	scheme := cloudstorage.Scheme(url)
	kind, ok := map[string]cloudstorage.Kind{"s3": cloudstorage.S3, "gs": cloudstorage.GCS, "r2": cloudstorage.R2,
		"az": cloudstorage.Azure, "azure": cloudstorage.Azure, "abfss": cloudstorage.Azure}[cloudstorage.Service(url)]
	if !ok {
		return "", "", false
	}
	bucket, _, _ := strings.Cut(url[len(scheme)+3:], "/")
	if bucket == "" {
		return "", "", false
	}
	return kind, scheme + "://" + bucket + "/", true
}

// urlFormat is the format of the file a URL names, or why it cannot be
// read from there: DuckDB reads CSV, JSON and Parquet remotely; Excel
// and XML are read in Go, from local files only.
func urlFormat(url string) (fileimport.Format, string) {
	if !cloudstorage.IsURL(url) {
		return "", urlNotSupported
	}
	format, ok := fileimport.FormatOf(url)
	switch {
	case !ok:
		return "", urlNotReadable
	case format == fileimport.Excel:
		return "", "Excel files can't be read from a URL yet. Download it, then drop the file."
	case format == fileimport.XML:
		return "", "XML files can't be read from a URL yet. Download it, then drop the file."
	}
	return format, ""
}

// urlSigner names what signs a read of url among creds: short, as a
// recent URL's detail, and as the Open row says it. A credential's
// environment is named when it is not Development.
func urlSigner(creds []cloudstorage.Credential, url string) (short, signs string) {
	if c, ok := cloudstorage.Signer(creds, url); ok {
		env := ""
		if c.Env != "" && c.Env != db.Development {
			env = " · " + c.Env.Label()
		}
		return c.Name + env, c.Name + " signs" + env
	}
	switch cloudstorage.Service(url) {
	case "s3":
		return "AWS chain", "signed by your AWS chain (no storage credential)"
	case "http", "https":
		return "public", "public"
	}
	return "no storage credential", "no storage credential"
}

// openURL opens an editor on Files (DuckDB) reading url in place.
func (a *App) openURL(p *project.Project, url string) {
	format, why := urlFormat(url)
	if why != "" {
		a.ShowError("Could not open "+fileimport.Name(url), why)
		return
	}
	open := func(p *project.Project) {
		a.recordRecentURL(p, url)
		a.queryDataFileIn(p, url, format)
	}
	if p != nil && p.Err == "" {
		open(p)
		return
	}
	a.withProject(open)
}

// importURL imports url's file into a new table of a connection of p's
// picked first, the one chosen in the navigator first and picked, as an
// Excel file dropped on the window is imported. With one connection that
// can take it, it goes there at once, as New SQL Editor opens.
func (a *App) importURL(p *project.Project, url string) {
	name := fileimport.Name(url)
	if _, why := urlFormat(url); why != "" {
		a.ShowError("Could not import "+name, why)
		return
	}
	conns := a.importTargets(p)
	if len(conns) == 0 {
		a.ShowError("No connection to import into", "Add a SQL connection, then import "+name+" again: it is imported into a new table there.")
		return
	}
	into := func(cn *connection.Conn) {
		a.recordRecentURL(p, url)
		a.Connect(cn, func() { a.openImportOf(cn, "", cn.DefaultSchema, nil, url) })
	}
	if len(conns) == 1 {
		into(conns[0])
		return
	}
	picker := &paletteState{open: true, shownQ: "\x00", label: "Import " + name, hint: "Import " + name + " into…"}
	for _, cn := range conns {
		detail, group := cn.Config.Database, cn.Config.Engine.Label()
		if cn.Config.Engine.IsFile() {
			detail = filepath.Base(detail)
		}
		if cn == a.activeConn() {
			group = "where you are"
		}
		picker.items = append(picker.items, paletteItem{title: cn.Config.Name, detail: detail, group: group, conn: cn,
			run: func() { into(cn) }})
	}
	a.dialogSlots.palette = picker
}

// importTargets are p's connections an import can go into, the SQL ones,
// with the one at hand first.
func (a *App) importTargets(p *project.Project) []*connection.Conn {
	var out []*connection.Conn
	for _, cn := range a.conns {
		if cn.Config.Engine.IsSQL() && (p == nil || cn.Project == p) {
			out = append(out, cn)
		}
	}
	if at := slices.Index(out, a.activeConn()); at > 0 {
		out = slices.Insert(slices.Delete(out, at, at+1), 0, a.activeConn())
	}
	return out
}

// urlGrant is the cloud access a read of a URL for p has: the Files
// connection's, an in-memory DuckDB of p's, so the rule stays
// cloudAccessFor's.
func (a *App) urlGrant(p *project.Project) *cloudGrant {
	if p == nil {
		return nil
	}
	return a.cloudAccessFor(&connection.Conn{Config: db.Config{Engine: db.DuckDB, Database: ":memory:"}, Project: p})
}
