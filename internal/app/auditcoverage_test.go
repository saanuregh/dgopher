package app

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// sendMethods are the methods that send a statement or command to a server.
var sendMethods = []string{"Exec", "ExecContext", "ExecTransactionControl", "Query", "QueryContext", "QueryRowContext",
	"Do", "DoMulti", "Apply", "ApplyEdits", "CopyFrom"}

// recordCalls are the calls that audit what was sent. RecordBlocked is not
// one: it says a statement was refused, which is no record of one sent.
var recordCalls = []string{"Record", "record", "RecordRun", "RecordTyped", "audited"}

// notAudited are the functions that send without recording, by
// "path:function" ("Type.method" for a method; the path from internal/), each
// with why that is not a hole in the audit log. An entry whose function no
// longer sends is an error too, so the list stays true.
var notAudited = map[string]string{
	"app/activity.go:activityTab.refresh": "lists the server's running statements: server activity, no user rows",
	"app/activity.go:redisActivity":       "reads INFO and CLIENT LIST: server activity, no user rows",
	"app/jobs.go:App.startJobWaiting":     "sync.Once.Do, not a server call",
	"app/run.go:showWhenDrawn":            "sync.Once.Do showing a window, not a server call",
	"app/wake.go:App.pingAfterWake":       "pings each server after a wake (PING on Redis): liveness, no user rows",
	"connection/readsession.go:readOn":    "its callers, the AI chat's read and the dashboard's audited, record the read",
	"app/sample.go:makeSample":            "fills a new local SQLite file of sample data, which no server holds",
	"app/cloudaccess.go:appSecrets":       "lists the names of a DuckDB connection's own secrets, which its connect or reload entry then records",
	"app/bucketlist.go:readSizes":         "the navigator's bucket listing reads its files' sizes through a throwaway in-memory DuckDB of its own, no connection's: nothing of a server's is changed",
	"app/bucketlist.go:extensionsIn":      "reads which extensions are installed, from a throwaway in-memory DuckDB its callers open: no server call",
	"app/bucketlist.go:globFiles":         "the navigator's bucket listing and the storage credential sheet's Test list a bucket through a throwaway in-memory DuckDB of their own, no connection's: nothing of a server's is changed, and its secret statement must not be logged",
	"app/extensions.go:reloadOn":          "loads a DuckDB connection's storage credentials again after an extension download or a credential's change, as its connect does: the statements hold secrets (CREATE SECRET), so their entry records only the names loaded; the traffic keeps them redacted",
	"ui/chat/chat.go:Chat.apply":          "agent.Transcript.Apply folds a chat's event into its transcript: no server call",
	"ui/query/execute.go:Tab.execChange":  "runStatement, its only caller, records each statement it sends (recordStatement)",
	"ui/query/readrows.go:Tab.queryRows":  "runStatement, its only caller, records each statement it sends (recordStatement)",
	"ui/dataview/exportrun.go:exportRows": "reads an export's rows; exportOne, which calls it, records src.SQL as the export's entry",
}

// TestEverySendIsAudited fails when a function of the app or its views sends a
// statement or command, by a call to one of sendMethods, and calls none of
// recordCalls: a new way to reach a server must say in the audit log what it
// sent, or be listed in notAudited with why not. It is a heuristic by name:
// function literals count as part of the function that holds them, and a
// call whose receiver text says it is the app's own state ("state", "st.",
// "Local") or a catalog read is not a send.
func TestEverySendIsAudited(t *testing.T) {
	fset := token.NewFileSet()
	var unrecorded []string
	found := map[string]bool{}
	for _, root := range []string{".", "../ui", "../connection"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				name := pathFromInternal(path) + ":" + funcName(fn)
				var sends, records bool
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					var callee string
					switch f := call.Fun.(type) {
					case *ast.SelectorExpr:
						callee = f.Sel.Name
						if slices.Contains(sendMethods, callee) && !isOwnState(f.X) {
							sends = true
						}
					case *ast.Ident:
						callee = f.Name
					}
					if slices.Contains(recordCalls, callee) {
						records = true
					}
					return true
				})
				if !sends {
					continue
				}
				found[name] = true
				if _, ok := notAudited[name]; !records && !ok {
					unrecorded = append(unrecorded, name)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range unrecorded {
		t.Errorf("%s sends a statement or command and records none: audit it, or list it in notAudited with why not", name)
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

// pathFromInternal is a file's path from internal/, as notAudited writes it:
// the walk starts in internal/app and goes to ../ui and ../connection.
func pathFromInternal(path string) string {
	path = filepath.ToSlash(path)
	if rest, ok := strings.CutPrefix(path, "../"); ok {
		return rest
	}
	return "app/" + path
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
	if idx, ok := typ.(*ast.IndexExpr); ok {
		typ = idx.X
	}
	if id, ok := typ.(*ast.Ident); ok {
		return id.Name + "." + fn.Name.Name
	}
	return fmt.Sprint(typ) + "." + fn.Name.Name
}

// isOwnState reports whether a call's receiver reads as the app's own
// store, or a catalog read, not a server's statement: by a whole name in
// it, such as p.Local or d.Catalog().
func isOwnState(x ast.Expr) bool {
	own := false
	ast.Inspect(x, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok {
			switch id.Name {
			case "st", "state", "Local", "Catalog":
				own = true
			}
		}
		return !own
	})
	return own
}
