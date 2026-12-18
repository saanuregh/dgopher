package widgets

import (
	"fmt"
	"go/ast"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// Text with no size of its own is the body's on every system, in the light
// look and the dark one: the toolkit's own differs from one system to the
// next.
func TestUnsizedTextIsThirteen(t *testing.T) {
	ui.TakeTurn(t)
	for _, dark := range []bool{false, true} {
		tt := ui.NewTester(func() {
			ApplyTheme("")
			ui.Column().Children(func() {
				ui.Text("unsized")
				ui.Text("sized").Style(FontSize(TextBody))
				ui.Button("pressed")
			})
		}, 300, 200)
		tt.SetDark(dark)
		tt.Frame()
		unsized, okU := tt.Find("unsized")
		sized, okS := tt.Find("sized")
		if !okU || !okS || unsized.H != sized.H {
			t.Errorf("dark %v: unsized text is %v high, text of the body's size %v", dark, unsized.H, sized.H)
		}
		tt.Close()
	}
}

// A size written as a number is one the scale does not know: text, icons,
// corners and spacing take theirs by name (sizes.go), so that the same kind
// of thing is the same size everywhere.
func TestSizesAreNamed(t *testing.T) {
	tree := parsedInternal(t)

	t.Run("FontSize", func(t *testing.T) {
		got, details := checkRawFontSizes(tree)
		want := map[string]int{
			"ui/query/urlcomplete.go": 2,
		}
		checkRatchet(t, "FontSize", got, want, details)
	})

	t.Run("CrossCategory", func(t *testing.T) {
		got, details := checkCrossCategorySizes(tree)
		checkRatchet(t, "CrossCategory", got, nil, details)
	})

	t.Run("Radius", func(t *testing.T) {
		got, details := checkRawRadii(tree)
		checkRatchet(t, "Radius", got, nil, details)
	})

	t.Run("Padding", func(t *testing.T) {
		got, details := checkRawPadding(tree)
		checkRatchet(t, "Padding", got, nil, details)
	})

	t.Run("Gap", func(t *testing.T) {
		got, details := checkRawGap(tree)
		checkRatchet(t, "Gap", got, nil, details)
	})
}

func checkRawFontSizes(tree *parsedTree) (map[string]int, map[string][]string) {
	got := map[string]int{}
	details := map[string][]string{}
	for _, pf := range tree.files {
		if pf.rel == "ui/widgets/sizes.go" {
			continue
		}
		ast.Inspect(pf.file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			if !strings.HasPrefix(pf.rel, "ui/widgets/") {
				if id, ok := call.Fun.(*ast.Ident); ok && (id.Name == "float32" || id.Name == "float64") && len(call.Args) == 1 {
					if tok := findSizeToken(pf, call.Args[0], "Text"); tok != "" {
						recordViolation(got, details, tree.fset, pf.rel, call.Pos(), fmt.Sprintf("%s(widgets.%s) bypasses TextSize scaling; use widgets.FontSize or widgets.FontIn", id.Name, tok))
						return true
					}
				}
			}
			fn, matched := isPkgCall(pf, call, pkgStyle, "FontSize")
			if !matched {
				fn, matched = isPkgCall(pf, call, pkgWidgets, "FontSize", "ScaledFont")
			}
			if !matched {
				return true
			}
			arg := call.Args[0]
			if isRawNumericOrArithmetic(arg) {
				recordViolation(got, details, tree.fset, pf.rel, call.Pos(), fmt.Sprintf("%s takes raw number or arithmetic", fn))
				return true
			}
			if lit, ok := arg.(*ast.FuncLit); ok && lit.Body != nil {
				flagged := false
				inspectFuncBodyReturns(lit.Body, func(ret ast.Expr) {
					if !flagged && isRawNumericOrArithmetic(ret) {
						flagged = true
						recordViolation(got, details, tree.fset, pf.rel, call.Pos(), fmt.Sprintf("%s closure returns raw number or arithmetic", fn))
					}
				})
			}
			return true
		})
	}
	return got, details
}

func checkCrossCategorySizes(tree *parsedTree) (map[string]int, map[string][]string) {
	got := map[string]int{}
	details := map[string][]string{}
	for _, pf := range tree.files {
		matchWidget := func(call *ast.CallExpr) string {
			name, ok := isPkgCall(pf, call, pkgUI, "Icon", "Spinner", "Text", "Textf", "TextInput", "TextInputBase", "SearchField")
			if !ok {
				return ""
			}
			switch name {
			case "Icon":
				return "icon"
			case "Spinner":
				return "spinner"
			default:
				return "text"
			}
		}
		walkScopedWidgetCalls(pf, matchWidget, func(kind string, call *ast.CallExpr, method string) {
			if method != "Style" && method != "BaseStyle" {
				return
			}
			for _, attr := range flattenStyleAttrs(pf, call.Args, true) {
				_, isStyleFont := isPkgCall(pf, attr, pkgStyle, "FontSize")
				_, isWidgetsFont := isPkgCall(pf, attr, pkgWidgets, "FontSize")
				if (!isStyleFont && !isWidgetsFont) || len(attr.Args) == 0 {
					continue
				}
				switch kind {
				case "spinner":
					recordViolation(got, details, tree.fset, pf.rel, attr.Pos(), "style.FontSize on ui.Spinner (Spinner ignores FontSize; use widgets.Spinner or Width/Height)")
				case "icon":
					if tok := findSizeToken(pf, attr.Args[0], "Text"); tok != "" {
						recordViolation(got, details, tree.fset, pf.rel, attr.Pos(), fmt.Sprintf("widgets.%s used in FontSize on ui.Icon", tok))
					}
				case "text":
					if tok := findSizeToken(pf, attr.Args[0], "Icon"); tok != "" {
						recordViolation(got, details, tree.fset, pf.rel, attr.Pos(), fmt.Sprintf("widgets.%s used in FontSize on text control", tok))
					}
				}
			}
		})
	}
	return got, details
}

func findSizeToken(pf *parsedFile, arg ast.Expr, prefix string) string {
	for {
		p, ok := arg.(*ast.ParenExpr)
		if !ok {
			break
		}
		arg = p.X
	}
	if name, ok := isPkgIdent(pf, arg, pkgWidgets); ok && strings.HasPrefix(name, prefix) {
		return name
	}
	if call, ok := arg.(*ast.CallExpr); ok {
		if _, ok := isPkgCall(pf, call, pkgWidgets, "ScaledFont"); ok && len(call.Args) >= 1 {
			return findSizeToken(pf, call.Args[0], prefix)
		}
	}
	if lit, ok := arg.(*ast.FuncLit); ok && lit.Body != nil {
		var found string
		inspectFuncBodyReturns(lit.Body, func(ret ast.Expr) {
			if found == "" {
				found = findSizeToken(pf, ret, prefix)
			}
		})
		return found
	}
	return ""
}

func checkRawRadii(tree *parsedTree) (map[string]int, map[string][]string) {
	got := map[string]int{}
	details := map[string][]string{}
	for _, pf := range tree.files {
		if strings.HasPrefix(pf.rel, "ui/widgets/") {
			continue
		}
		ast.Inspect(pf.file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			if _, ok := isPkgCall(pf, call, pkgStyle, "Radius"); !ok {
				return true
			}
			for _, arg := range call.Args {
				if v, ok := isNumericLit(arg); ok && v != 0 {
					recordViolation(got, details, tree.fset, pf.rel, call.Pos(), fmt.Sprintf("style.Radius(%g) uses raw number; use widgets.Radius* or Theme.Radius", v))
					return true
				}
				if lit, ok := arg.(*ast.FuncLit); ok && lit.Body != nil {
					flagged := false
					inspectFuncBodyReturns(lit.Body, func(ret ast.Expr) {
						if !flagged {
							if v, ok := isNumericLit(ret); ok && v != 0 {
								flagged = true
								recordViolation(got, details, tree.fset, pf.rel, call.Pos(), fmt.Sprintf("style.Radius closure returns raw number %g", v))
							}
						}
					})
					if flagged {
						return true
					}
				}
			}
			return true
		})
	}
	return got, details
}

var paddingStyleFns = []string{
	"Padding", "PaddingTop", "PaddingRight", "PaddingBottom", "PaddingLeft",
	"PaddingStart", "PaddingEnd", "PaddingX", "PaddingY",
}

func checkRawPadding(tree *parsedTree) (map[string]int, map[string][]string) {
	return checkRawStyleNumericCall(tree,
		paddingStyleFns,
		"style.Padding* uses raw non-zero numbers; use widgets.Pad/Space/Pad*/DialogPad",
	)
}

func checkRawGap(tree *parsedTree) (map[string]int, map[string][]string) {
	return checkRawStyleNumericCall(tree,
		[]string{"Gap", "GapX", "GapY"},
		"style.Gap* uses raw non-zero number; use widgets.Space",
	)
}

func checkRawStyleNumericCall(tree *parsedTree, fnNames []string, msg string) (map[string]int, map[string][]string) {
	got := map[string]int{}
	details := map[string][]string{}
	for _, pf := range tree.files {
		if strings.HasPrefix(pf.rel, "ui/widgets/") {
			continue
		}
		ast.Inspect(pf.file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			if _, ok := isPkgCall(pf, call, pkgStyle, fnNames...); !ok {
				return true
			}
			if hasNonZeroNumericArg(call.Args) {
				recordViolation(got, details, tree.fset, pf.rel, call.Pos(), msg)
			}
			return true
		})
	}
	return got, details
}

func hasNonZeroNumericArg(args []ast.Expr) bool {
	for _, arg := range args {
		if v, ok := isNumericLit(arg); ok && v != 0 {
			return true
		}
	}
	return false
}
