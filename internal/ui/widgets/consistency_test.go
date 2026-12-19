package widgets

import (
	"fmt"
	"go/ast"
	"strings"
	"testing"
)

// A tinted fill takes its strength by name (tints.go): a notice reads as
// strongly in one view as in another. Stronger fills, as a chart's or a
// plan's bars, are drawings, not tints. Raw colors and shadows outside
// ui/widgets/ are ratcheted so new call sites use theme tokens and shadow
// presets.
func TestTintsAreNamed(t *testing.T) {
	tree := parsedInternal(t)

	t.Run("AlphaTints", func(t *testing.T) {
		got, details := checkAlphaTints(tree)
		checkRatchet(t, "AlphaTints", got, nil, details)
	})

	t.Run("RawColorsAndShadows", func(t *testing.T) {
		got, details := checkRawColorsAndShadows(tree)
		// Explicit allowlist of genuine non-theme domain colors only:
		want := map[string]int{
			"app/connform_sections.go":  1, // user custom hex color swatch
			"app/startpage.go":          2, // brand mark gradient (#2563eb -> #7c3aed)
			"app/titlebar.go":           2, // Windows close-button red (#c42b1c) + white glyph
			"ui/chart/chart_view.go":    2, // CVD-validated categorical dataviz series palette
			"ui/dataview/gridlayout.go": 1, // user-configured conditional row hex color
		}
		checkRatchet(t, "RawColorsAndShadows", got, want, details)
	})
}

func checkAlphaTints(tree *parsedTree) (map[string]int, map[string][]string) {
	got := map[string]int{}
	details := map[string][]string{}
	for _, pf := range tree.files {
		if pf.rel == "ui/widgets/tints.go" || pf.rel == "ui/widgets/theme.go" {
			continue
		}
		ast.Inspect(pf.file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			if _, ok := isPkgCall(pf, call, pkgStyle, "Background"); !ok {
				return true
			}
			for _, arg := range call.Args {
				ast.Inspect(arg, func(inner ast.Node) bool {
					ac, ok := inner.(*ast.CallExpr)
					if !ok || len(ac.Args) != 1 {
						return true
					}
					sel, ok := ac.Fun.(*ast.SelectorExpr)
					if !ok || sel.Sel.Name != "Alpha" {
						return true
					}
					if v, ok := isNumericLit(ac.Args[0]); ok && v > 0 && v <= 0.25 {
						recordViolation(got, details, tree.fset, pf.rel, ac.Pos(), fmt.Sprintf("style.Background uses raw .Alpha(%g); use widgets.Tint*", v))
					}
					return true
				})
			}
			return true
		})
	}
	return got, details
}

func checkRawColorsAndShadows(tree *parsedTree) (map[string]int, map[string][]string) {
	got := map[string]int{}
	details := map[string][]string{}
	for _, pf := range tree.files {
		if strings.HasPrefix(pf.rel, "ui/widgets/") {
			continue
		}
		ast.Inspect(pf.file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				if fn, ok := isPkgCall(pf, x, pkgStyle, "Hex", "RGB", "RGBA"); ok {
					recordViolation(got, details, tree.fset, pf.rel, x.Pos(), fmt.Sprintf("raw color via style.%s", fn))
				}
			case *ast.CompositeLit:
				if name, ok := isPkgIdent(pf, x.Type, pkgStyle); ok && name == "BoxShadow" && len(x.Elts) > 0 {
					recordViolation(got, details, tree.fset, pf.rel, x.Pos(), "raw style.BoxShadow literal; use widgets.Shadow*")
				} else if at, ok := x.Type.(*ast.ArrayType); ok {
					if name, ok := isPkgIdent(pf, at.Elt, pkgStyle); ok && name == "BoxShadow" {
						for _, elt := range x.Elts {
							if sub, ok := elt.(*ast.CompositeLit); ok && sub.Type == nil && len(sub.Elts) > 0 {
								recordViolation(got, details, tree.fset, pf.rel, sub.Pos(), "raw style.BoxShadow literal; use widgets.Shadow*")
							}
						}
					}
				}
			}
			return true
		})
	}
	return got, details
}

// A bar, which is a row with a rule under or over it, takes its padding
// by name (sizes.go): a toolbar's, a bar's, a section's or a status
// line's. Two bars pad their sides unevenly for what they hold, and are
// named here.
func TestBarsUseNamedPaddings(t *testing.T) {
	tree := parsedInternal(t)
	got, details := checkBarPaddings(tree)
	want := map[string]int{
		"ui/chat/view.go":           1, // the chat's composer: more room under its buttons
		"ui/dashboard/panelview.go": 1, // uses PadBarY/X when bordered; Pad(...) only in the unbordered branch
		"ui/query/messages.go":      1, // the Output's headline: flush with the log under it
	}
	checkRatchet(t, "TestBarsUseNamedPaddings", got, want, details)
}

func checkBarPaddings(tree *parsedTree) (map[string]int, map[string][]string) {
	got := map[string]int{}
	details := map[string][]string{}
	for _, pf := range tree.files {
		if strings.HasPrefix(pf.rel, "ui/widgets/") {
			continue
		}
		ast.Inspect(pf.file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "Style" && sel.Sel.Name != "BaseStyle") {
				return true
			}
			attrs := flattenStyleAttrs(pf, call.Args, false)
			var hasBarBorder, hasUnnamedPad bool
			for _, attr := range attrs {
				if _, ok := isPkgCall(pf, attr, pkgStyle, "BorderWidth"); ok && isBarBorderWidth(attr.Args) {
					hasBarBorder = true
				}
				if _, ok := isPkgCall(pf, attr, pkgStyle, paddingStyleFns...); ok && isUnnamedBarPadding(pf, attr.Args) {
					hasUnnamedPad = true
				}
			}
			if hasBarBorder && hasUnnamedPad {
				recordViolation(got, details, tree.fset, pf.rel, call.Pos(), "bar with horizontal rule uses ad-hoc style.Padding*; use widgets.PadToolbar*/PadBar*/PadSection*/PadStatus*")
			}
			return true
		})
	}
	return got, details
}

func isUnnamedBarPadding(pf *parsedFile, args []ast.Expr) bool {
	if hasNonZeroNumericArg(args) {
		return true
	}
	for _, arg := range args {
		if call, ok := arg.(*ast.CallExpr); ok {
			if _, ok := isPkgCall(pf, call, pkgWidgets, "Pad", "Space"); ok {
				return true
			}
		}
	}
	return false
}

func isBarBorderWidth(args []ast.Expr) bool {
	if len(args) != 4 {
		return false
	}
	var vals [4]float64
	for i, arg := range args {
		v, ok := isNumericLit(arg)
		if !ok {
			return false
		}
		vals[i] = v
	}
	return vals == [4]float64{0, 0, 1, 0} || vals == [4]float64{1, 0, 0, 0}
}

// A button drawn by hand is one the shared widgets do not cover, as a
// tab, a card or a chart's bar: each file's are counted here, so that a
// new one is either built from a widget (IconButton, RowButton, Pill,
// StatusButton, SmallIconButton) or added on purpose.
func TestHandBuiltButtonsAreCounted(t *testing.T) {
	tree := parsedInternal(t)
	want := map[string]int{
		"app/connform_options.go":   1, // the Options heading, which opens its section
		"app/connform_sections.go":  1, // the swatch of a color of the user's own, which opens a picker
		"app/startpage.go":          2, // a start page's cards
		"app/statusbar.go":          2, // the status bar's chips
		"app/tabbar.go":             1, // a tab's close button (tabs use ui.TabsBase)
		"app/navfoot.go":            1, // the sidebar's foot's chip of the memory used, an icon before its figure
		"app/titlebar.go":           1, // a window button
		"app/txsafety.go":           1, // the title bar's chip of open transactions
		"ui/chat/input.go":          2, // a reply's buttons, Send
		"ui/chat/view.go":           4, // a suggestion, a reply's parts
		"ui/dataview/jsontree.go":   2, // a JSON tree's fold and key
		"ui/query/notebook_view.go": 1, // a Markdown cell, pressed to edit it
		"ui/query/plan.go":          3, // a plan's advice, step and flame bar
	}
	got, details := checkHandBuiltButtons(tree)
	checkRatchet(t, "TestHandBuiltButtonsAreCounted", got, want, details)
}

func checkHandBuiltButtons(tree *parsedTree) (map[string]int, map[string][]string) {
	got := map[string]int{}
	details := map[string][]string{}
	for _, pf := range tree.files {
		if strings.HasPrefix(pf.rel, "ui/widgets/") {
			continue
		}
		ast.Inspect(pf.file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if _, ok := isPkgCall(pf, call, pkgUI, "ButtonBase"); ok {
				recordViolation(got, details, tree.fset, pf.rel, call.Pos(), "hand-built ui.ButtonBase")
			}
			return true
		})
	}
	return got, details
}

// MyGo toggle/radio/checkbox controls install their own click handler, so
// chaining OnClick overwrites it; tooltips that read keymap.Hint/First/Label
// must subscribe to keymap.Version() (or use HintFn/HintDynamic/FirstFn) so
// keymap reloads update them.
func TestNoMyGoHandlerOverwrites(t *testing.T) {
	tree := parsedInternal(t)

	t.Run("ToggleOnClick", func(t *testing.T) {
		got, details := checkToggleOnClick(tree)
		checkRatchet(t, "ToggleOnClick", got, nil, details)
	})

	t.Run("TextInputDraw", func(t *testing.T) {
		got, details := checkTextInputDraw(tree)
		checkRatchet(t, "TextInputDraw", got, nil, details)
	})

	t.Run("UnsubscribedKeymapTooltips", func(t *testing.T) {
		got, details := checkUnsubscribedKeymapTooltips(tree)
		checkRatchet(t, "UnsubscribedKeymapTooltips", got, nil, details)
	})
}

var toggleConstructors = []string{
	"RadioBase", "Radio",
	"CheckboxBase", "CheckboxStateBase", "Checkbox",
	"SwitchBase", "Switch",
}

var drawnTextConstructors = []string{
	"TextInput", "TextInputBase", "TextInputBuffer", "TextInputBufferBase",
	"TextArea", "TextAreaBase", "TextAreaBuffer", "TextAreaBufferBase",
	"OneTimeCodeInput",
	"SearchField", "Autocomplete", "Combobox",
}

func checkToggleOnClick(tree *parsedTree) (map[string]int, map[string][]string) {
	return checkForbiddenWidgetMethod(tree, map[string][]string{pkgUI: toggleConstructors}, "OnClick", "overwrites MyGo's internal toggle handler")
}

func checkTextInputDraw(tree *parsedTree) (map[string]int, map[string][]string) {
	return checkForbiddenWidgetMethod(tree, map[string][]string{
		pkgUI:      drawnTextConstructors,
		pkgWidgets: {"SearchBox"},
	}, "Draw", "overwrites MyGo's internal textEdit.draw and blanks the field; wrap in a ui.Box instead")
}

func checkForbiddenWidgetMethod(tree *parsedTree, constructors map[string][]string, forbidden, reason string) (map[string]int, map[string][]string) {
	got := map[string]int{}
	details := map[string][]string{}
	for _, pf := range tree.files {
		match := func(call *ast.CallExpr) string {
			for pkg, names := range constructors {
				if name, ok := isPkgCall(pf, call, pkg, names...); ok {
					return name
				}
			}
			return ""
		}
		walkScopedWidgetCalls(pf, match, func(kind string, call *ast.CallExpr, method string) {
			if method == forbidden {
				recordViolation(got, details, tree.fset, pf.rel, call.Pos(), fmt.Sprintf("%s.%s %s", kind, forbidden, reason))
			}
		})
	}
	return got, details
}

func checkUnsubscribedKeymapTooltips(tree *parsedTree) (map[string]int, map[string][]string) {
	got := map[string]int{}
	details := map[string][]string{}
	for _, pf := range tree.files {
		ast.Inspect(pf.file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			tipArg := tooltipArg(pf, call)
			if tipArg == nil {
				return true
			}
			if lit, ok := tipArg.(*ast.FuncLit); ok {
				if lit.Body != nil && funcLitHasUnsubscribedKeymap(pf, lit.Body) {
					recordViolation(got, details, tree.fset, pf.rel, call.Pos(), "tooltip closure calls keymap.Hint/First/Label without keymap.Version()")
				}
				return true
			}
			if exprHasStaticKeymapRead(pf, tipArg) {
				recordViolation(got, details, tree.fset, pf.rel, call.Pos(), "static keymap.Hint/First/Label in tooltip; use keymap.HintFn/HintDynamic/FirstFn")
			}
			return true
		})
	}
	return got, details
}

func tooltipArg(pf *parsedFile, call *ast.CallExpr) ast.Expr {
	if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Tooltip" && len(call.Args) >= 1 {
		return call.Args[0]
	}
	if fn, ok := isPkgCall(pf, call, pkgWidgets, "ToolButton", "LeadToolButton", "MorphToolButton", "ToggleIconButtonTip", "OnClickTip", "UnavailableTip"); ok {
		switch fn {
		case "MorphToolButton", "OnClickTip", "UnavailableTip":
			if len(call.Args) > 1 {
				return call.Args[1]
			}
		default:
			if len(call.Args) > 2 {
				return call.Args[2]
			}
		}
	}
	return nil
}

func exprHasStaticKeymapRead(pf *parsedFile, expr ast.Expr) bool {
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		if found {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if _, ok := isPkgCall(pf, call, pkgKeymap, "HintFn", "HintDynamic", "FirstFn"); ok {
			return false
		}
		if _, ok := isPkgCall(pf, call, pkgKeymap, "Hint", "First", "Label"); ok {
			found = true
			return false
		}
		return true
	})
	return found
}

func funcLitHasUnsubscribedKeymap(pf *parsedFile, body *ast.BlockStmt) bool {
	var hasRead, hasVersion bool
	ast.Inspect(body, func(n ast.Node) bool {
		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if _, ok := isPkgCall(pf, call, pkgKeymap, "HintFn", "HintDynamic", "FirstFn"); ok {
			return false
		}
		if _, ok := isPkgCall(pf, call, pkgKeymap, "Version"); ok {
			hasVersion = true
			return true
		}
		if _, ok := isPkgCall(pf, call, pkgKeymap, "Hint", "First", "Label"); ok {
			hasRead = true
		}
		return true
	})
	return hasRead && !hasVersion
}

func TestConsistencyGuardsCatchViolations(t *testing.T) {
	t.Run("AlphaTintsAndRawColors", func(t *testing.T) {
		tree := parseTestTree(t, map[string]string{
			"app/bad.go": `package app
import (
	sty "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)
func f() {
	ui.Box().Style(
		sty.Background(func() sty.Color {
			return sty.Palette.Danger.Alpha(0.15)
		}),
		sty.Hover(sty.Background(sty.Palette.Accent.Alpha(0.20))),
		sty.Background(sty.Palette.Accent.Alpha(0.50)), // strong drawing, not a tint
		sty.Background(sty.Hex("#ff0000")),
		sty.TextColor(sty.RGB(1, 2, 3)),
		sty.Shadow(sty.BoxShadow{Y: 2, Blur: 4, Color: sty.RGBA(0, 0, 0, 0.2)}),
		sty.Shadow(sty.BoxShadow{}), // empty zero-value shadow allowed
	)
}
`,
		})
		if got, details := checkAlphaTints(tree); got["app/bad.go"] != 2 {
			t.Fatalf("AlphaTints got %d, want 2: %v", got["app/bad.go"], details["app/bad.go"])
		}
		if got, details := checkRawColorsAndShadows(tree); got["app/bad.go"] != 4 {
			t.Fatalf("RawColorsAndShadows got %d, want 4: %v", got["app/bad.go"], details["app/bad.go"])
		}
	})

	t.Run("MultilineBarPadding", func(t *testing.T) {
		tree := parseTestTree(t, map[string]string{
			"app/bad.go": `package app
import (
	sty "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	w "dgopher/internal/ui/widgets"
)
func f() {
	ui.Row().Style(
		sty.Padding(4, 8),
		sty.BorderWidth(0, 0, 1, 0),
	)
	ui.Row().Style(
		sty.Of(sty.BorderWidth(1, 0, 0, 0)),
		sty.Dynamic(func() sty.Attr { return sty.Padding(6, 12) }),
	)
	ui.Row().Style(
		sty.Padding(w.Pad(w.SpaceLG, w.SpaceXL)),
		sty.BorderWidth(0, 0, 1, 0),
	)
	// Valid:
	ui.Row().Style(
		sty.Padding(w.PadToolbarY, w.PadToolbarX),
		sty.BorderWidth(0, 0, 1, 0),
	)
}
`,
		})
		if got, details := checkBarPaddings(tree); got["app/bad.go"] != 3 {
			t.Fatalf("BarPaddings got %d, want 3: %v", got["app/bad.go"], details["app/bad.go"])
		}
	})

	t.Run("ToggleOnClick", func(t *testing.T) {
		tree := parseTestTree(t, map[string]string{
			"app/bad.go": `package app
import u "github.com/egoist/mygo/ui"
func f(ok bool) {
	r := u.RadioBase(nil, 1)
	r.Style().OnClick(func() {})
	u.Radio("a", nil, 1).OnClick(func() {})
	u.CheckboxBase(nil).OnClick(func() {})
	u.CheckboxStateBase(nil).OnClick(func() {})
	u.Checkbox("b", nil).OnClick(func() {})
	u.SwitchBase(nil).OnClick(func() {})
	u.Switch("c", nil).OnClick(func() {})
	// Valid: shadowed local variable and OnChange
	if ok {
		r := u.Button("ok")
		r.OnClick(func() {})
	}
	u.RadioBase(nil, 2).OnChange(func() {})
}
`,
		})
		if got, details := checkToggleOnClick(tree); got["app/bad.go"] != 7 {
			t.Fatalf("ToggleOnClick got %d, want 7: %v", got["app/bad.go"], details["app/bad.go"])
		}
	})

	t.Run("TextInputDraw", func(t *testing.T) {
		tree := parseTestTree(t, map[string]string{
			"app/bad.go": `package app
import (
	u "github.com/egoist/mygo/ui"
	w "dgopher/internal/ui/widgets"
)
func f() {
	u.TextInput(nil).Draw(nil)
	in := u.TextInputBase(nil)
	in.Style().Draw(nil)
	ta := u.TextArea(nil)
	ta.Draw(nil)
	u.SearchField(nil).Draw(nil)
	u.Autocomplete(nil, nil).Draw(nil)
	u.Combobox(nil, nil).Draw(nil)
	w.SearchBox(nil, "Filter", 0).Draw(nil)
	// Valid: DrawOver and wrapper Box.Draw do not overwrite textEdit.draw.
	in.DrawOver(nil)
	u.Box().Draw(nil)
}
`,
		})
		if got, details := checkTextInputDraw(tree); got["app/bad.go"] != 7 {
			t.Fatalf("TextInputDraw got %d, want 7: %v", got["app/bad.go"], details["app/bad.go"])
		}
	})

	t.Run("UnsubscribedKeymapTooltips", func(t *testing.T) {
		tree := parseTestTree(t, map[string]string{
			"app/bad.go": `package app
import (
	"github.com/egoist/mygo/ui"
	km "dgopher/internal/keymap"
	w "dgopher/internal/ui/widgets"
)
func f(b ui.Element, ic *ui.SVG) {
	b.Tooltip(km.Hint("Run", km.Run))
	b.Tooltip(func() string { return km.First(km.Run) })
	w.ToolButton(ic, "Run", km.Hint("Run", km.Run))
	w.OnClickTip(b, km.Label(km.Run), "", nil)
	w.MorphToolButton("run", func() w.MorphToolState {
		return w.MorphToolState{Tip: km.Hint("Run", km.Run)}
	}, nil)
	// Valid:
	b.Tooltip(func() string { km.Version(); return km.Hint("Run", km.Run) })
	b.Tooltip(km.HintFn("Run", km.Run))
	b.Tooltip(km.FirstFn(km.Run))
	w.ToolButton(ic, "Run", km.HintDynamic(func() string { return "Run" }, km.Run))
	w.MorphToolButton("run", func() w.MorphToolState {
		km.Version()
		return w.MorphToolState{Tip: km.Hint("Run", km.Run)}
	}, nil)
}
`,
		})
		if got, details := checkUnsubscribedKeymapTooltips(tree); got["app/bad.go"] != 5 {
			t.Fatalf("UnsubscribedKeymapTooltips got %d, want 5: %v", got["app/bad.go"], details["app/bad.go"])
		}
	})
}
