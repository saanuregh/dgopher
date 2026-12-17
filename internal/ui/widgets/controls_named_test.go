package widgets

import (
	"fmt"
	"go/ast"
	"go/token"
	"strconv"
	"testing"
)

// namedControls are MyGo's controls that need a name for assistive
// technology, which they have no text of their own to give.
var namedControls = []string{"TextInput", "SearchField", "TextAreaBase", "TextArea", "Select", "Autocomplete", "NumberInput", "TokenField",
	"Segmented", "Slider", "Switch", "DateInput", "ColorPicker", "ButtonBase", "Spinner", "Meter"}

// Every control the screen reader announces has a name: its Label, or
// the Field it is the first control of.
//
// A wrapper that names its control with one of its parameters, as
// widgets.ToolButton's label, passes the name on to its callers: a call
// of it with "" there is unnamed too. Not checked: a name that is a
// variable or an expression empty at run time, or a control labelled in
// a different function.
func TestControlsAreNamed(t *testing.T) {
	tree := parsedInternal(t)
	got, details := checkControlsAreNamed(tree)
	checkRatchet(t, "TestControlsAreNamed", got, nil, details)
}

func checkControlsAreNamed(tree *parsedTree) (map[string]int, map[string][]string) {
	wrappers := map[string]int{}
	for _, pf := range tree.files {
		labelWrappers(pf, wrappers)
	}
	got := map[string]int{}
	details := map[string][]string{}
	for _, pf := range tree.files {
		labeledByVar := map[string]bool{}
		walkScopedWidgetCalls(pf, func(call *ast.CallExpr) string {
			if control(pf, call) != "" {
				return strconv.Itoa(int(call.Pos()))
			}
			return ""
		}, func(kind string, call *ast.CallExpr, method string) {
			if method == "Label" {
				labeledByVar[kind] = true
			}
		})
		var stack []ast.Node
		ast.Inspect(pf.file, func(n ast.Node) bool {
			if n == nil {
				stack = stack[:len(stack)-1]
				return true
			}
			stack = append(stack, n)
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if ctrl := control(pf, call); ctrl != "" && !named(stack) && !labeledByVar[strconv.Itoa(int(call.Pos()))] && !firstInField(pf, stack) {
				recordViolation(got, details, tree.fset, pf.rel, call.Pos(), fmt.Sprintf("ui.%s has no name: give it a Label, or put it first in a Field", ctrl))
			}
			if name, i, ok := wrapperCall(pf, call, wrappers); ok && i < len(call.Args) && emptyString(call.Args[i]) && !named(stack) && !firstInField(pf, stack) {
				recordViolation(got, details, tree.fset, pf.rel, call.Pos(), fmt.Sprintf("%s names its control with an empty label: give it one", name))
			}
			return true
		})
	}
	return got, details
}

// labelWrappers adds to wrappers the functions of pf that return a control
// named by one of their parameters, as "packagePath.Function", with that
// parameter's index.
func labelWrappers(pf *parsedFile, wrappers map[string]int) {
	for _, decl := range pf.file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Body == nil {
			continue
		}
		params := map[string]int{}
		i := 0
		for _, field := range fn.Type.Params.List {
			for _, name := range field.Names {
				params[name.Name] = i
				i++
			}
			if len(field.Names) == 0 {
				i++
			}
		}
		w := &scopedWalker{
			matchCtor: func(call *ast.CallExpr) string {
				if control(pf, call) != "" {
					return "ctrl"
				}
				return ""
			},
			onMethod: func(_ string, call *ast.CallExpr, method string) {
				if method != "Label" || len(call.Args) != 1 {
					return
				}
				if id, ok := call.Args[0].(*ast.Ident); ok {
					if at, ok := params[id.Name]; ok {
						wrappers[pf.pkgPath+"."+fn.Name.Name] = at
					}
				}
			},
		}
		w.push()
		for _, stmt := range fn.Body.List {
			w.walkNode(stmt)
		}
		w.pop()
	}
}

// wrapperCall reports whether call is of a wrapper, from its package or
// another, with its display name and the index of its label parameter.
func wrapperCall(pf *parsedFile, call *ast.CallExpr, wrappers map[string]int) (string, int, bool) {
	var key, display string
	switch fun := unwrapGeneric(call.Fun).(type) {
	case *ast.Ident:
		key = pf.pkgPath + "." + fun.Name
		display = pf.file.Name.Name + "." + fun.Name
	case *ast.SelectorExpr:
		pkg, ok := fun.X.(*ast.Ident)
		if !ok {
			return "", 0, false
		}
		importPath, ok := pf.aliases[pkg.Name]
		if !ok {
			return "", 0, false
		}
		key = importPath + "." + fun.Sel.Name
		display = pkg.Name + "." + fun.Sel.Name
	default:
		return "", 0, false
	}
	i, ok := wrappers[key]
	return display, i, ok
}

// emptyString reports whether e is the literal "".
func emptyString(e ast.Expr) bool {
	lit, ok := e.(*ast.BasicLit)
	return ok && lit.Kind == token.STRING && (lit.Value == `""` || lit.Value == "``")
}

// control is the name of the control a call makes, "" for another call.
func control(pf *parsedFile, call *ast.CallExpr) string {
	name, ok := isPkgCall(pf, call, pkgUI, namedControls...)
	if !ok {
		return ""
	}
	return name
}

// named reports whether the control at the top of the stack has a Label
// set in the chain of calls on it.
func named(stack []ast.Node) bool {
	// Up the chain: control(...).Font(...).Label(...) nests the control's
	// call in selectors and calls of its own.
	for i := len(stack) - 2; i >= 0; i-- {
		switch n := stack[i].(type) {
		case *ast.SelectorExpr:
			if n.Sel.Name == "Label" {
				return true
			}
		case *ast.CallExpr:
			if _, ok := n.Fun.(*ast.SelectorExpr); !ok || stack[i+1] != n.Fun {
				return false
			}
		default:
			return false
		}
	}
	return false
}

// firstInField reports whether the control at the top of the stack is the
// first control the function of a ui.Field builds, in it or in rows and
// columns within it, which the field's text names.
func firstInField(pf *parsedFile, stack []ast.Node) bool {
	call := stack[len(stack)-1].(*ast.CallExpr)
	for i := len(stack) - 2; i > 0; i-- {
		fn, ok := stack[i].(*ast.FuncLit)
		if !ok {
			continue
		}
		// A function of a row or a column within the field's: further up.
		field, ok := stack[i-1].(*ast.CallExpr)
		if !ok {
			continue
		}
		if _, ok := isPkgCall(pf, field, pkgUI, "Field"); !ok || len(field.Args) != 2 || field.Args[1] != fn {
			continue
		}
		var first *ast.CallExpr
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok && first == nil && control(pf, c) != "" {
				first = c
			}
			return first == nil
		})
		return first == call
	}
	return false
}

func TestControlsAreNamedGuard(t *testing.T) {
	tree := parseTestTree(t, map[string]string{
		"ui/widgets/progress.go": `package widgets
import "github.com/egoist/mygo/ui"
func Spinner(label string) ui.Element { return ui.Spinner().Label(label) }
func SearchBox(q *ui.Signal[string], placeholder string) *ui.TextInputElement {
	in := ui.SearchField(q).Placeholder(placeholder)
	in.Label(placeholder)
	return in
}
`,
		"app/bad.go": `package app
import (
	u "github.com/egoist/mygo/ui"
	w "dgopher/internal/ui/widgets"
)
func f(q *u.Signal[string]) {
	u.Spinner()
	w.Spinner("")
	u.SearchField(q)
	w.SearchBox(q, "")
	// Valid:
	u.Spinner().Label("Working")
	w.Spinner("Working")
	u.SearchField(q).Label("Filter")
	w.SearchBox(q, "Filter")
}
`,
	})
	if got, details := checkControlsAreNamed(tree); got["app/bad.go"] != 4 {
		t.Fatalf("ControlsAreNamed got %d, want 4: %v", got["app/bad.go"], details["app/bad.go"])
	}
}
