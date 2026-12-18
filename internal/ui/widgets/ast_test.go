package widgets

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"dgopher/internal/testutil/sourcetree"
)

const (
	pkgStyle   = "github.com/egoist/mygo/style"
	pkgUI      = "github.com/egoist/mygo/ui"
	pkgWidgets = "dgopher/internal/ui/widgets"
	pkgKeymap  = "dgopher/internal/keymap"
)

type parsedFile struct {
	rel     string // slash-separated path relative to internal/
	pkgPath string // canonical Go import path for this file's package
	file    *ast.File
	aliases map[string]string // local import identifier -> canonical import path
}

type parsedTree struct {
	fset  *token.FileSet
	files []*parsedFile // sorted by rel
}

var (
	parsedOnce sync.Once
	parsedData *parsedTree
	parsedErr  error
)

// parsedInternal parses all non-test Go files under internal/app and internal/ui
// once per test binary and caches their ASTs and resolved import aliases.
func parsedInternal(t testing.TB) *parsedTree {
	t.Helper()
	parsedOnce.Do(func() {
		fset := token.NewFileSet()
		var files []*parsedFile
		sourcetree.Files(t, func(rel string, src []byte) {
			if parsedErr != nil {
				return
			}
			pf, err := parseFileBytes(fset, rel, src)
			if err != nil {
				parsedErr = err
				return
			}
			files = append(files, pf)
		}, "app", "ui")
		sort.Slice(files, func(i, j int) bool { return files[i].rel < files[j].rel })
		parsedData = &parsedTree{fset: fset, files: files}
	})
	if parsedErr != nil {
		t.Fatal(parsedErr)
	}
	return parsedData
}

func parseFileBytes(fset *token.FileSet, rel string, src []byte) (*parsedFile, error) {
	f, err := parser.ParseFile(fset, "internal/"+rel, src, 0)
	if err != nil {
		return nil, err
	}
	aliases := make(map[string]string, len(f.Imports))
	for _, imp := range f.Imports {
		importPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		if imp.Name != nil {
			if imp.Name.Name == "_" || imp.Name.Name == "." {
				continue
			}
			aliases[imp.Name.Name] = importPath
		} else {
			aliases[path.Base(importPath)] = importPath
		}
	}
	return &parsedFile{
		rel:     rel,
		pkgPath: "dgopher/internal/" + path.Dir(rel),
		file:    f,
		aliases: aliases,
	}, nil
}

// parseTestTree parses synthetic Go snippets keyed by internal/-relative paths
// so AST guards can be verified directly against known-bad and known-good code.
func parseTestTree(t testing.TB, srcs map[string]string) *parsedTree {
	t.Helper()
	fset := token.NewFileSet()
	files := make([]*parsedFile, 0, len(srcs))
	for rel, src := range srcs {
		pf, err := parseFileBytes(fset, rel, []byte(src))
		if err != nil {
			t.Fatalf("parse %s: %v", rel, err)
		}
		files = append(files, pf)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].rel < files[j].rel })
	return &parsedTree{fset: fset, files: files}
}

func unwrapGeneric(e ast.Expr) ast.Expr {
	for {
		switch x := e.(type) {
		case *ast.ParenExpr:
			e = x.X
		case *ast.IndexExpr:
			e = x.X
		case *ast.IndexListExpr:
			e = x.X
		default:
			return e
		}
	}
}

// isPkgCall reports whether call invokes one of funcNames (or any function when
// funcNames is empty) from importPath, resolving local import aliases as well
// as same-package unqualified calls inside importPath itself.
func isPkgCall(pf *parsedFile, call *ast.CallExpr, importPath string, funcNames ...string) (string, bool) {
	name, ok := isPkgIdent(pf, call.Fun, importPath)
	if !ok || (len(funcNames) > 0 && !slices.Contains(funcNames, name)) {
		return "", false
	}
	return name, true
}

// isPkgIdent reports whether expr refers to a package-level identifier from
// importPath (either alias.Name or an unqualified Name inside importPath).
func isPkgIdent(pf *parsedFile, expr ast.Expr, importPath string) (string, bool) {
	expr = unwrapGeneric(expr)
	switch x := expr.(type) {
	case *ast.SelectorExpr:
		id, ok := x.X.(*ast.Ident)
		if !ok || pf.aliases[id.Name] != importPath {
			return "", false
		}
		return x.Sel.Name, true
	case *ast.Ident:
		if pf.pkgPath == importPath {
			return x.Name, true
		}
	}
	return "", false
}

// isNumericLit reports whether expr is an integer or floating-point literal
// (allowing parentheses and unary +/-) and returns its numeric value.
func isNumericLit(e ast.Expr) (float64, bool) {
	sign := 1.0
	for {
		switch x := e.(type) {
		case *ast.ParenExpr:
			e = x.X
		case *ast.UnaryExpr:
			if x.Op == token.ADD {
				e = x.X
			} else if x.Op == token.SUB {
				sign = -sign
				e = x.X
			} else {
				return 0, false
			}
		case *ast.BasicLit:
			if x.Kind != token.INT && x.Kind != token.FLOAT {
				return 0, false
			}
			v, err := strconv.ParseFloat(x.Value, 64)
			if err != nil {
				iv, ierr := strconv.ParseInt(x.Value, 0, 64)
				if ierr != nil {
					return 0, false
				}
				return sign * float64(iv), true
			}
			return sign * v, true
		default:
			return 0, false
		}
	}
}

// isRawNumericOrArithmetic reports whether expr is a numeric literal or a
// binary expression (unwrapping parentheses and unary +/-).
func isRawNumericOrArithmetic(e ast.Expr) bool {
	for {
		switch x := e.(type) {
		case *ast.ParenExpr:
			e = x.X
		case *ast.UnaryExpr:
			if x.Op == token.ADD || x.Op == token.SUB {
				e = x.X
				continue
			}
			return false
		case *ast.BasicLit:
			return x.Kind == token.INT || x.Kind == token.FLOAT
		case *ast.BinaryExpr:
			return true
		default:
			return false
		}
	}
}

// flattenStyleAttrs returns all style-attribute CallExprs passed in args,
// descending into style.Of, style.Dynamic (return statements of its FuncLit),
// and — when includePseudo is true — pseudo-state wrappers such as style.Hover.
func flattenStyleAttrs(pf *parsedFile, args []ast.Expr, includePseudo bool) []*ast.CallExpr {
	var out []*ast.CallExpr
	var visit func(ast.Expr)
	visit = func(e ast.Expr) {
		if e == nil {
			return
		}
		if p, ok := e.(*ast.ParenExpr); ok {
			visit(p.X)
			return
		}
		call, ok := e.(*ast.CallExpr)
		if !ok {
			return
		}
		if name, ok := isPkgCall(pf, call, pkgStyle); ok {
			switch name {
			case "Of":
				for _, a := range call.Args {
					visit(a)
				}
				return
			case "Dynamic":
				for _, a := range call.Args {
					lit, ok := a.(*ast.FuncLit)
					if !ok || lit.Body == nil {
						continue
					}
					inspectFuncBodyReturns(lit.Body, func(ret ast.Expr) {
						visit(ret)
					})
				}
				return
			case "Hover", "Focus", "FocusWithin", "Active", "Disabled", "Enter", "Exit", "Dark", "Light":
				if includePseudo {
					for _, a := range call.Args {
						visit(a)
					}
					return
				}
			}
		}
		out = append(out, call)
	}
	for _, a := range args {
		visit(a)
	}
	return out
}

// inspectFuncBodyReturns calls fn for the first result of every ReturnStmt in
// body without descending into nested FuncLits.
func inspectFuncBodyReturns(body *ast.BlockStmt, fn func(ast.Expr)) {
	ast.Inspect(body, func(n ast.Node) bool {
		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}
		if ret, ok := n.(*ast.ReturnStmt); ok {
			for _, res := range ret.Results {
				fn(res)
			}
			return false
		}
		return true
	})
}

// resolveChainKind determines whether expr is a fluent chain rooted at a
// constructor matched by matchCtor or a tracked local variable in lookup.
func resolveChainKind(e ast.Expr, matchCtor func(*ast.CallExpr) string, lookup func(string) string) string {
	for {
		switch x := e.(type) {
		case *ast.ParenExpr:
			e = x.X
		case *ast.Ident:
			return lookup(x.Name)
		case *ast.CallExpr:
			if kind := matchCtor(x); kind != "" {
				return kind
			}
			sel, ok := x.Fun.(*ast.SelectorExpr)
			if !ok {
				return ""
			}
			e = sel.X
		default:
			return ""
		}
	}
}

// walkScopedWidgetCalls walks all declarations in pf tracking intra-function
// local variables assigned from constructors matched by matchCtor, and invokes
// onMethod for every method call on a fluent chain or tracked local variable.
func walkScopedWidgetCalls(pf *parsedFile, matchCtor func(*ast.CallExpr) string, onMethod func(kind string, call *ast.CallExpr, method string)) {
	w := &scopedWalker{
		matchCtor: matchCtor,
		onMethod:  onMethod,
	}
	for _, decl := range pf.file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
			w.push()
			w.walkNode(fn.Body)
			w.pop()
		}
	}
}

type scopedWalker struct {
	scopes    []map[string]string
	matchCtor func(*ast.CallExpr) string
	onMethod  func(kind string, call *ast.CallExpr, method string)
}

func (w *scopedWalker) push() {
	w.scopes = append(w.scopes, map[string]string{})
}

func (w *scopedWalker) pop() {
	w.scopes = w.scopes[:len(w.scopes)-1]
}

func (w *scopedWalker) define(name, kind string) {
	if len(w.scopes) == 0 || name == "_" {
		return
	}
	w.scopes[len(w.scopes)-1][name] = kind
}

func (w *scopedWalker) assign(name, kind string) {
	if name == "_" {
		return
	}
	for i := len(w.scopes) - 1; i >= 0; i-- {
		if _, ok := w.scopes[i][name]; ok {
			w.scopes[i][name] = kind
			return
		}
	}
	w.define(name, kind)
}

func (w *scopedWalker) lookup(name string) string {
	for i := len(w.scopes) - 1; i >= 0; i-- {
		if kind, ok := w.scopes[i][name]; ok {
			return kind
		}
	}
	return ""
}

func (w *scopedWalker) walkChildren(n ast.Node) {
	ast.Inspect(n, func(child ast.Node) bool {
		if child == nil || child == n {
			return true
		}
		w.walkNode(child)
		return false
	})
}

func (w *scopedWalker) walkNode(n ast.Node) {
	if n == nil {
		return
	}
	switch x := n.(type) {
	case *ast.BlockStmt, *ast.FuncLit, *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt,
		*ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.CaseClause, *ast.CommClause:
		w.push()
		w.walkChildren(x)
		w.pop()
	case *ast.AssignStmt:
		for _, rhs := range x.Rhs {
			w.walkNode(rhs)
		}
		for i, lhs := range x.Lhs {
			id, ok := lhs.(*ast.Ident)
			if !ok {
				w.walkNode(lhs)
				continue
			}
			var kind string
			if i < len(x.Rhs) {
				kind = resolveChainKind(x.Rhs[i], w.matchCtor, w.lookup)
			}
			if x.Tok == token.DEFINE {
				w.define(id.Name, kind)
			} else if x.Tok == token.ASSIGN {
				w.assign(id.Name, kind)
			}
		}
	case *ast.ValueSpec:
		for _, v := range x.Values {
			w.walkNode(v)
		}
		for i, name := range x.Names {
			var kind string
			if i < len(x.Values) {
				kind = resolveChainKind(x.Values[i], w.matchCtor, w.lookup)
			}
			w.define(name.Name, kind)
		}
	case *ast.CallExpr:
		if sel, ok := x.Fun.(*ast.SelectorExpr); ok {
			if kind := resolveChainKind(sel.X, w.matchCtor, w.lookup); kind != "" {
				w.onMethod(kind, x, sel.Sel.Name)
			}
		}
		w.walkNode(x.Fun)
		for _, a := range x.Args {
			w.walkNode(a)
		}
	default:
		w.walkChildren(n)
	}
}

func recordViolation(got map[string]int, details map[string][]string, fset *token.FileSet, rel string, pos token.Pos, msg string) {
	got[rel]++
	p := fset.Position(pos)
	details[rel] = append(details[rel], fmt.Sprintf("%s:%d: %s", rel, p.Line, msg))
}

// checkRatchet enforces a strict downward per-file ratchet. Any new violation
// fails with file:line details; any file whose count dropped below want fails
// so the ratchet is permanently lowered or removed. Pass want = nil for
// zero-tolerance rules.
func checkRatchet(t *testing.T, rule string, got, want map[string]int, details map[string][]string) {
	t.Helper()
	gotKeys := make([]string, 0, len(got))
	for rel, n := range got {
		if n > 0 {
			gotKeys = append(gotKeys, rel)
		}
	}
	sort.Strings(gotKeys)
	for _, rel := range gotKeys {
		n := got[rel]
		w := want[rel]
		if n > w {
			if len(details[rel]) > 0 {
				t.Errorf("%s: %s has %d violation(s), ratchet allows %d:\n  %s", rule, rel, n, w, strings.Join(details[rel], "\n  "))
			} else {
				t.Errorf("%s: %s has %d violation(s), ratchet allows %d", rule, rel, n, w)
			}
		} else if n < w {
			t.Errorf("%s: %s has %d violation(s), ratchet expects %d — lower or remove the ratchet entry", rule, rel, n, w)
		}
	}
	wantKeys := make([]string, 0, len(want))
	for rel := range want {
		wantKeys = append(wantKeys, rel)
	}
	sort.Strings(wantKeys)
	for _, rel := range wantKeys {
		w := want[rel]
		if w <= 0 {
			t.Errorf("%s: %s has non-positive ratchet %d: drop it", rule, rel, w)
			continue
		}
		if got[rel] == 0 {
			t.Errorf("%s: %s is in ratchet (%d) but has 0 violations: drop it", rule, rel, w)
		}
	}
}

// TestASTGuardsCatchViolations verifies against synthetic snippets (including
// non-default import aliases) that each AST guard catches bad code and allows
// valid code.
func TestASTGuardsCatchViolations(t *testing.T) {
	t.Run("FontSize", func(t *testing.T) {
		tree := parseTestTree(t, map[string]string{
			"app/bad.go": `package app
import (
	sty "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	w "dgopher/internal/ui/widgets"
)
func f(sz float32) {
	ui.Text("a").Style(sty.FontSize(12))
	ui.Text("b").Style(sty.FontSize(sz - 1))
	ui.Text("c").Style(sty.FontSize(func() float32 { return 11.5 }))
	ui.Text("d").Style(sty.FontSize(w.ScaledFont(14)))
	ui.Text("e").Style(w.FontSize(12))
	ui.Text("f").Style(sty.FontSize(float32(w.TextSmall)))
	// Valid:
	ui.Text("ok1").Style(w.FontSize(w.TextSmall))
	ui.Text("ok2").Style(sty.FontSize(w.ScaledFont(w.TextSmall)))
	ui.Text("ok3").Style(sty.FontSize(w.FontIn(nil, w.TextSmall)))
	ui.Text("ok4").Style(sty.FontSize(sz))
}
`,
			"ui/widgets/sizes.go": `package widgets
import s "github.com/egoist/mygo/style"
func exempt() { _ = s.FontSize(13) }
`,
		})
		got, _ := checkRawFontSizes(tree)
		if got["app/bad.go"] != 6 {
			t.Fatalf("FontSize got %d for app/bad.go, want 6", got["app/bad.go"])
		}
		if got["ui/widgets/sizes.go"] != 0 {
			t.Fatalf("FontSize should exempt sizes.go, got %d", got["ui/widgets/sizes.go"])
		}
	})

	t.Run("CrossCategory", func(t *testing.T) {
		tree := parseTestTree(t, map[string]string{
			"app/bad.go": `package app
import (
	sty "github.com/egoist/mygo/style"
	u "github.com/egoist/mygo/ui"
	w "dgopher/internal/ui/widgets"
)
func f(ic *u.SVG) {
	u.Icon(ic).Style(w.FontSize(w.TextMeta))
	i := u.Icon(ic)
	i.Style(sty.FontSize(w.ScaledFont(w.TextSmall)))
	u.Spinner().Style(w.FontSize(w.TextMeta))
	sp := u.Spinner()
	sp.BaseStyle(sty.FontSize(w.IconSmall))
	u.Text("hi").Style(sty.FontSize(w.IconMedium))
	u.TextInput(nil).Style(sty.FontSize(w.ScaledFont(w.IconSmall)))
	// Valid:
	u.Icon(ic).Style(sty.FontSize(w.IconSmall))
	u.Spinner().BaseStyle(sty.Width(w.IconSmall), sty.Height(w.IconSmall))
	u.Text("ok").Style(w.FontSize(w.TextSmall))
}
`,
		})
		got, details := checkCrossCategorySizes(tree)
		if got["app/bad.go"] != 6 {
			t.Fatalf("CrossCategory got %d, want 6: %v", got["app/bad.go"], details["app/bad.go"])
		}
	})

	t.Run("RadiusPaddingGap", func(t *testing.T) {
		tree := parseTestTree(t, map[string]string{
			"app/bad.go": `package app
import (
	sty "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	w "dgopher/internal/ui/widgets"
)
func f() {
	ui.Row().Style(sty.Radius(2), sty.Padding(4, 8), sty.PaddingEnd(8), sty.Gap(6), sty.GapX(12))
	// Valid:
	ui.Row().Style(sty.Radius(0), sty.Radius(w.RadiusSmall), sty.Padding(0), sty.Padding(w.Pad(w.SpaceSM)), sty.PaddingEnd(w.Space(w.SpaceSM)), sty.Gap(0), sty.Gap(w.Space(w.SpaceSM)), sty.GapX(w.Space(w.SpaceMD)))
}
`,
			"ui/widgets/internal.go": `package widgets
import s "github.com/egoist/mygo/style"
import "github.com/egoist/mygo/ui"
func f() { ui.Row().Style(s.Radius(2), s.Padding(4, 8), s.Gap(6)) }
`,
		})
		if got, _ := checkRawRadii(tree); got["app/bad.go"] != 1 || got["ui/widgets/internal.go"] != 0 {
			t.Fatalf("Radius got %v, want app/bad.go=1 only", got)
		}
		if got, _ := checkRawPadding(tree); got["app/bad.go"] != 2 || got["ui/widgets/internal.go"] != 0 {
			t.Fatalf("Padding got %v, want app/bad.go=2 only", got)
		}
		if got, _ := checkRawGap(tree); got["app/bad.go"] != 2 || got["ui/widgets/internal.go"] != 0 {
			t.Fatalf("Gap got %v, want app/bad.go=2 only", got)
		}
	})
}
