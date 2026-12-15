package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
)

const (
	auditPkgPath   = "dgopher/internal/audit"
	dbPkgPath      = "dgopher/internal/db"
	sqlPkgPath     = "database/sql"
	rueidisPkgPath = "github.com/redis/rueidis"
	mongoPkgPath   = "go.mongodb.org/mongo-driver/v2/mongo"
)

// nonSendMethods lists context-taking methods on *db.Session, *db.Doc, or *db.KV
// that read catalog, schema, or server metadata rather than user data.
// Every entry is validated against dgopher/internal/db so stale names fail loud.
var nonSendMethods = map[string]string{
	"Session.CurrentSchema":   "reads the session's current schema name for UI and error context",
	"Session.SessionDatabase": "reads the session's current database name for the switcher",
	"Doc.Databases":           "lists MongoDB database names (catalog metadata)",
	"Doc.Collections":         "lists MongoDB collection names and types (catalog metadata)",
	"Doc.Indexes":             "lists MongoDB index definitions (catalog metadata)",
	"Doc.Identify":            "reads server flavor and version metadata on connect",
	"KV.Identify":             "reads server flavor and version metadata on connect",
	"KV.ServerVersion":        "reads the server version metadata",
	"KV.CommandDocs":          "reads COMMAND DOCS for console completion and help",
	"KV.Scan":                 "lists key names for the key browser (catalog metadata)",
	"KV.DBSize":               "reads the database key count for the browser header",
	"KV.CountMatching":        "counts key names matching a glob before bulk delete confirmation",
	"KV.SearchIndexes":        "lists search index names (catalog metadata)",
	"KV.SearchIndexInfo":      "reads a search index's schema and stats (catalog metadata)",
	"KV.Channels":             "lists active Pub/Sub channel names (server metadata)",
	"KV.CommandLog":           "reads SLOWLOG/COMMANDLOG entries (server activity, no user values)",
	"KV.StreamGroups":         "reads stream consumer group metadata (no entry payloads)",
	"KV.StreamConsumers":      "reads stream consumer metadata (no entry payloads)",
	"KV.PendingEntries":       "reads stream pending entry IDs and delivery stats (no entry payloads)",
}

// nonSendFuncs lists context-taking package-level functions in dgopher/internal/db
// that do not run user-data statements (context helpers, connection/file lifecycle,
// restore planning, catalog metadata, and local scratch DuckDB metadata).
// Every entry is validated against dgopher/internal/db so stale names fail loud.
var nonSendFuncs = map[string]string{
	"ConnectPrompts":        "reads a prompt callback from context.Context; makes no server call",
	"OpenStore":             "opens a database connection (connects are audited by KindConnect)",
	"CreateFile":            "creates a new empty local SQLite or DuckDB file on disk",
	"ReadServerCertificate": "performs a TLS handshake to display the server certificate chain",
	"PlanRestore":           "plans a backup restore before asking confirmation; RunPlanned executes it",
	"Search":                "searches catalog object names and DDL definitions, not user rows",
	"ReadTableDesign":       "reads table structure, columns, and constraints from the catalog",
	"EnumValues":            "reads enum type labels from the catalog",
	"ListAccounts":          "lists server user and role accounts from the catalog",
	"AccountPrivileges":     "reads an account's grants from the catalog",
	"InstalledExtensions":   "queries local DuckDB duckdb_extensions() metadata",
	"StorageSecrets":        "queries local DuckDB duckdb_secrets() names",
	"GlobObjects":           "lists cloud storage object names via local scratch DuckDB",
	"FileSizes":             "reads cloud storage object sizes via local scratch DuckDB",
	"SizeFiles":             "estimates cloud storage file sizes via local scratch DuckDB before a run",
}

// notAudited are the functions that send without recording, by
// "path:function" ("Type.method" for a method; the path from internal/), each
// with why that is not a hole in the audit log. An entry whose function no
// longer sends is an error too, so the list stays true.
var notAudited = map[string]string{
	"app/activity.go:activityTab.refresh": "lists the server's running statements: server activity, no user rows",
	"app/activity.go:redisActivity":       "reads INFO and CLIENT LIST: server activity, no user rows",
	"app/wake.go:App.pingAfterWake":       "pings each server after a wake (PING on Redis): liveness, no user rows",
	"connection/readsession.go:readOn":    "its callers, the AI chat's read and the dashboard's audited, record the read",
	"app/sample.go:makeSample":            "fills a new local SQLite file of sample data, which no server holds",
	"app/extensions.go:installOn":         "installs DuckDB extensions; downloadExtensions, which calls it via installApart/installScratch, records the INSTALL/LOAD statements",
	"app/extensions.go:reloadOn":          "loads a DuckDB connection's storage credentials again after an extension download or a credential's change, as its connect does: the statements hold secrets (CREATE SECRET), so their entry records only the names loaded; the traffic keeps them redacted",
	"ui/query/execute.go:Tab.execChange":  "runStatement, its only caller, records each statement it sends (recordStatement)",
	"ui/query/readrows.go:Tab.queryRows":  "runStatement, its only caller, records each statement it sends (recordStatement)",
	"ui/dataview/exportrun.go:exportRows": "reads an export's rows; exportOne, which calls it, records src.SQL as the export's entry",
	"ui/redis/bulk.go:exportTo":           "exports keys to a file; exportKeys, its only caller, records the export",
	"ui/redis/load.go:readPage":           "reads a page of a key's items; loadKey and loadMore, its only callers, record the read",
	"ui/redis/modules.go:readJSON":        "reads a JSON key's document; loadKey, its only caller, records the read",
}

type listPkg struct {
	Dir        string
	ImportPath string
	GoFiles    []string
	Export     string
	ImportMap  map[string]string
	DepOnly    bool
}

type pkgImporter struct {
	base      types.Importer
	importMap map[string]string
}

func (p pkgImporter) Import(path string) (*types.Package, error) {
	if mapped, ok := p.importMap[path]; ok {
		path = mapped
	}
	return p.base.Import(path)
}

type dbTarget struct {
	name string
	ptr  *types.Pointer
}

var (
	sendTypes = map[string]struct {
		prefix string
		types  []string
	}{
		dbPkgPath:      {"db.", []string{"Session", "Doc", "KV"}},
		sqlPkgPath:     {"sql.", []string{"DB", "Conn", "Tx", "Stmt"}},
		rueidisPkgPath: {"rueidis.", []string{"Client", "DedicatedClient", "CoreClient", "CommandClient"}},
		mongoPkgPath:   {"mongo.", []string{"Client", "Database", "Collection", "Cursor"}},
	}
	sqlSyncSends = []string{"Exec", "Query", "QueryRow", "Prepare", "Begin", "Commit", "Rollback", "Ping"}
)

type pkgChecker struct {
	info      *types.Info
	dbTargets []dbTarget
	sendVars  map[types.Object]string
}

// TestEverySendIsAudited type-checks internal/app, internal/ui/..., and
// internal/connection/... and fails when any function sends a statement or
// command to a server without recording an audit event or being listed in
// notAudited with why not.
func TestEverySendIsAudited(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	pkgs := listPackages(t, root, "./internal/app", "./internal/ui/...", "./internal/connection/...")
	exports := make(map[string]string, len(pkgs))
	var targets []listPkg
	for _, p := range pkgs {
		if p.Export != "" {
			exports[p.ImportPath] = p.Export
		}
		if !p.DepOnly {
			targets = append(targets, p)
		}
	}

	fset := token.NewFileSet()
	baseImp := importer.ForCompiler(fset, runtime.Compiler, func(path string) (io.ReadCloser, error) {
		exp := exports[path]
		if exp == "" {
			return nil, fmt.Errorf("no export file for %s", path)
		}
		return os.Open(exp)
	})

	dbTargets := loadDBTargetsAndValidate(t, baseImp)

	internalDir := filepath.Join(root, "internal")
	unrecorded := map[string][]string{}
	found := map[string]bool{}

	for _, p := range targets {
		files := make([]*ast.File, 0, len(p.GoFiles))
		rels := make([]string, 0, len(p.GoFiles))
		for _, name := range p.GoFiles {
			full := filepath.Join(p.Dir, name)
			f, err := parser.ParseFile(fset, full, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", full, err)
			}
			rel, err := filepath.Rel(internalDir, full)
			if err != nil {
				t.Fatalf("rel %s: %v", full, err)
			}
			files = append(files, f)
			rels = append(rels, filepath.ToSlash(rel))
		}
		info := &types.Info{
			Defs:       map[*ast.Ident]types.Object{},
			Uses:       map[*ast.Ident]types.Object{},
			Selections: map[*ast.SelectorExpr]*types.Selection{},
		}
		cfg := types.Config{Importer: pkgImporter{base: baseImp, importMap: p.ImportMap}}
		if _, err := cfg.Check(p.ImportPath, fset, files, info); err != nil {
			t.Fatalf("typecheck %s: %v", p.ImportPath, err)
		}

		c := &pkgChecker{info: info, dbTargets: dbTargets}
		c.sendVars = c.collectSendVars(files)

		type pendingSend struct {
			name  string
			sends []string
			calls []types.Object
		}
		recordHelpers := map[types.Object]bool{}
		var pending []pendingSend
		for i, file := range files {
			rel := rels[i]
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				sends, records, calls := c.inspectBody(fn.Body)
				if len(sends) == 0 {
					if records {
						if obj := info.Defs[fn.Name]; obj != nil {
							recordHelpers[obj] = true
						}
					}
					continue
				}
				name := rel + ":" + funcName(fn)
				found[name] = true
				if !records {
					if _, ok := notAudited[name]; !ok {
						pending = append(pending, pendingSend{name: name, sends: sends, calls: calls})
					}
				}
			}
		}
		for _, ps := range pending {
			if !slices.ContainsFunc(ps.calls, func(obj types.Object) bool { return recordHelpers[obj] }) {
				unrecorded[ps.name] = ps.sends
			}
		}
	}

	for _, name := range slices.Sorted(maps.Keys(unrecorded)) {
		t.Errorf("%s sends via %s and records none: audit it, or list it in notAudited with why not", name, strings.Join(unrecorded[name], ", "))
	}
	for name, why := range notAudited {
		switch {
		case why == "":
			t.Errorf("notAudited %s has no reason", name)
		case !found[name]:
			t.Errorf("notAudited %s no longer sends: remove it", name)
		}
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("no go.mod above %s", dir)
		}
		dir = parent
	}
}

func listPackages(t *testing.T, root string, patterns ...string) []listPkg {
	t.Helper()
	args := []string{"list", "-export", "-deps", "-json"}
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			switch s.Key {
			case "-race":
				if s.Value == "true" {
					args = append(args, "-race")
				}
			case "-tags":
				if s.Value != "" {
					args = append(args, "-tags="+s.Value)
				}
			}
		}
	}
	args = append(args, patterns...)
	cmd := exec.Command("go", args...)
	cmd.Dir = root
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}
	dec := json.NewDecoder(&stdout)
	var pkgs []listPkg
	for {
		var p listPkg
		if err := dec.Decode(&p); errors.Is(err, io.EOF) {
			return pkgs
		} else if err != nil {
			t.Fatalf("decode go list json: %v", err)
		}
		pkgs = append(pkgs, p)
	}
}

func loadDBTargetsAndValidate(t *testing.T, imp types.Importer) []dbTarget {
	t.Helper()
	dbPkg, err := imp.Import(dbPkgPath)
	if err != nil {
		t.Fatalf("import %s: %v", dbPkgPath, err)
	}
	byName := map[string]*types.Pointer{}
	var targets []dbTarget
	for _, name := range sendTypes[dbPkgPath].types {
		tn, ok := dbPkg.Scope().Lookup(name).(*types.TypeName)
		if !ok {
			t.Fatalf("type %s not found in %s", name, dbPkgPath)
		}
		ptr := types.NewPointer(tn.Type())
		byName[name] = ptr
		targets = append(targets, dbTarget{name: name, ptr: ptr})
	}
	checkNonSend := func(list, key, why string, obj types.Object, missing string) {
		if why == "" {
			t.Errorf("%s %s has no reason", list, key)
		}
		if fn, ok := obj.(*types.Func); !ok {
			t.Errorf("%s %s: %s", list, key, missing)
		} else if sig, ok := fn.Type().(*types.Signature); !ok || !takesContext(sig) {
			t.Errorf("%s %s: does not take context.Context", list, key)
		}
	}
	for key, why := range nonSendMethods {
		typeName, methodName, ok := strings.Cut(key, ".")
		ptr := byName[typeName]
		if !ok || ptr == nil {
			if why == "" {
				t.Errorf("nonSendMethods %s has no reason", key)
			}
			t.Errorf("nonSendMethods %q must be Session|Doc|KV.Method", key)
			continue
		}
		mObj, _, _ := types.LookupFieldOrMethod(ptr, true, nil, methodName)
		checkNonSend("nonSendMethods", key, why, mObj, fmt.Sprintf("method %s not found on *%s", methodName, typeName))
	}
	for name, why := range nonSendFuncs {
		checkNonSend("nonSendFuncs", name, why, dbPkg.Scope().Lookup(name), fmt.Sprintf("function not found in %s", dbPkgPath))
	}
	return targets
}

// collectSendVars finds package-level variables initialized to a send method
// expression (such as (*db.KV).Subscribe), a send function (such as
// db.InstallExtensions), or a function literal that sends without recording.
func (c *pkgChecker) collectSendVars(files []*ast.File) map[types.Object]string {
	out := map[types.Object]string{}
	for _, f := range files {
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.VAR {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok || len(vs.Values) != len(vs.Names) {
					continue
				}
				for i, id := range vs.Names {
					obj := c.info.Defs[id]
					if obj == nil {
						continue
					}
					if why := c.exprSend(vs.Values[i]); why != "" {
						out[obj] = why
					}
				}
			}
		}
	}
	return out
}

func (c *pkgChecker) inspectBody(body *ast.BlockStmt) ([]string, bool, []types.Object) {
	var sends []string
	var calls []types.Object
	var records bool
	addSend := func(why string) {
		if why != "" && !slices.Contains(sends, why) {
			sends = append(sends, why)
		}
	}
	ast.Inspect(body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.SelectorExpr:
			addSend(c.selectorSend(node))
		case *ast.Ident:
			if c.sendVars != nil {
				if obj := c.info.Uses[node]; obj != nil {
					addSend(c.sendVars[obj])
				}
			}
		case *ast.CallExpr:
			if obj := callTarget(node.Fun, c.info); obj != nil {
				calls = append(calls, obj)
				if isRecordCall(obj) {
					records = true
				}
			}
		}
		return true
	})
	return sends, records, calls
}

// exprSend inspects a package-level var initializer (including composite
// literals, wrapper calls, method expressions, and function literals) and
// returns the first unaudited server send it contains.
func (c *pkgChecker) exprSend(expr ast.Expr) string {
	var found string
	ast.Inspect(expr, func(n ast.Node) bool {
		if found != "" || n == nil {
			return false
		}
		switch node := n.(type) {
		case *ast.FuncLit:
			sends, records, _ := c.inspectBody(node.Body)
			if len(sends) > 0 && !records {
				found = sends[0]
			}
			return false
		case *ast.SelectorExpr:
			if why := c.selectorSend(node); why != "" {
				found = why
				return false
			}
		}
		return true
	})
	return found
}

func (c *pkgChecker) selectorSend(s *ast.SelectorExpr) string {
	if sel := c.info.Selections[s]; sel != nil {
		fn, ok := sel.Obj().(*types.Func)
		if !ok {
			return ""
		}
		sig, ok := fn.Type().(*types.Signature)
		if !ok || sig.Recv() == nil {
			return ""
		}
		// Check the declaring receiver first (catches embedded struct promotions),
		// then the call-site receiver (catches embedded interface methods such as
		// rueidis.Client embedding CommandClient, and local session interfaces).
		if why := receiverSend(sig.Recv().Type(), fn.Name(), sig, c.dbTargets); why != "" {
			return why
		}
		return receiverSend(sel.Recv(), fn.Name(), sig, c.dbTargets)
	}
	fn, ok := c.info.Uses[s.Sel].(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Pkg().Path() != dbPkgPath {
		return ""
	}
	sig, ok := fn.Type().(*types.Signature)
	if !ok || sig.Recv() != nil || !takesContext(sig) {
		return ""
	}
	if _, skip := nonSendFuncs[fn.Name()]; skip {
		return ""
	}
	return "db." + fn.Name()
}

func receiverSend(recv types.Type, name string, sig *types.Signature, dbTargets []dbTarget) string {
	base, pkgPath, typeName := unwrapNamed(recv)
	if st, ok := sendTypes[pkgPath]; ok && slices.Contains(st.types, typeName) {
		if takesContext(sig) || (pkgPath == sqlPkgPath && slices.Contains(sqlSyncSends, name)) {
			key := typeName + "." + name
			if pkgPath == dbPkgPath {
				if _, skip := nonSendMethods[key]; skip {
					return ""
				}
			}
			return st.prefix + key
		}
	}
	if iface, ok := base.Underlying().(*types.Interface); ok && iface.NumMethods() > 0 && takesContext(sig) {
		for _, target := range dbTargets {
			if !types.Implements(target.ptr, iface) {
				continue
			}
			key := target.name + "." + name
			if _, skip := nonSendMethods[key]; skip {
				continue
			}
			return "db." + key
		}
	}
	return ""
}

func takesContext(sig *types.Signature) bool {
	return hasParamType(sig, "context", "Context")
}

func unwrapNamed(t types.Type) (base types.Type, pkgPath, name string) {
	base = types.Unalias(t)
	if ptr, ok := base.(*types.Pointer); ok {
		base = types.Unalias(ptr.Elem())
	}
	if named, ok := base.(*types.Named); ok && named.Obj() != nil && named.Obj().Pkg() != nil {
		return base, named.Obj().Pkg().Path(), named.Obj().Name()
	}
	return base, "", ""
}

func isNamedType(t types.Type, pkgPath, name string) bool {
	_, p, n := unwrapNamed(t)
	return p == pkgPath && n == name
}

func callTarget(fun ast.Expr, info *types.Info) types.Object {
	switch f := ast.Unparen(fun).(type) {
	case *ast.SelectorExpr:
		if sel := info.Selections[f]; sel != nil {
			return sel.Obj()
		}
		return info.Uses[f.Sel]
	case *ast.Ident:
		return info.Uses[f]
	}
	return nil
}

// isRecordCall reports whether obj is a direct audit recorder (Record, record,
// RecordRun, or RecordTyped taking audit/db types — never RecordBlocked) or an
// audit-recording callback parameter.
func isRecordCall(obj types.Object) bool {
	if v, ok := obj.(*types.Var); ok && v.Name() == "record" {
		if sig, ok := types.Unalias(v.Type()).(*types.Signature); ok && isAuditCallback(sig) {
			return true
		}
	}
	fn, ok := obj.(*types.Func)
	if !ok {
		return false
	}
	sig, ok := fn.Type().(*types.Signature)
	if !ok {
		return false
	}
	switch fn.Name() {
	case "Record", "record":
		return hasParamType(sig, auditPkgPath, "Event")
	case "RecordTyped":
		return hasParamType(sig, auditPkgPath, "TypedRun")
	case "RecordRun":
		return hasParamType(sig, dbPkgPath, "Config") && isAuditCallback(sig)
	default:
		return false
	}
}

func hasParamType(sig *types.Signature, pkgPath, name string) bool {
	params := sig.Params()
	for i := range params.Len() {
		if isNamedType(params.At(i).Type(), pkgPath, name) {
			return true
		}
	}
	return false
}

var errorType = types.Universe.Lookup("error").Type()

// isAuditCallback reports whether sig is an audit-recording callback parameter
// (taking time.Duration and error, as readFillColumns and changeguard helpers do).
func isAuditCallback(sig *types.Signature) bool {
	var hasDuration, hasError bool
	for i := range sig.Params().Len() {
		pt := types.Unalias(sig.Params().At(i).Type())
		hasDuration = hasDuration || isNamedType(pt, "time", "Duration")
		hasError = hasError || types.Identical(pt, errorType)
	}
	return hasDuration && hasError
}

// funcName is a function's name, with its receiver's type for a method.
func funcName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	typ := fn.Recv.List[0].Type
	if star, ok := typ.(*ast.StarExpr); ok {
		typ = star.X
	}
	switch idx := typ.(type) {
	case *ast.IndexExpr:
		typ = idx.X
	case *ast.IndexListExpr:
		typ = idx.X
	}
	if id, ok := typ.(*ast.Ident); ok {
		return id.Name + "." + fn.Name.Name
	}
	return fmt.Sprint(typ) + "." + fn.Name.Name
}
