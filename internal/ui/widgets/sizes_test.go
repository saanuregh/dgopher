package widgets

import (
	"fmt"
	"go/ast"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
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
				ui.Text("sized").Style(s.FontSize(TextBody))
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
		want := map[string]int{
			"app/connform_route.go":    2,
			"app/navstorage.go":        1,
			"app/storagesheet_view.go": 1,
		}
		checkRatchet(t, "CrossCategory", got, want, details)
	})

	t.Run("Radius", func(t *testing.T) {
		got, details := checkRawRadii(tree)
		want := map[string]int{
			"app/dbeaverimport.go":      1,
			"app/navrows.go":            1,
			"app/startpage.go":          1,
			"app/tabbar.go":             1,
			"ui/chart/chart_view.go":    2,
			"ui/dataview/gridlayout.go": 1,
			"ui/dataview/jsontree.go":   1,
			"ui/designer/sections.go":   2,
			"ui/editor/hover.go":        1,
			"ui/query/plan.go":          3,
		}
		checkRatchet(t, "Radius", got, want, details)
	})

	t.Run("Padding", func(t *testing.T) {
		got, details := checkRawPadding(tree)
		want := map[string]int{
			"app/activity.go":                 6,
			"app/auditview.go":                2,
			"app/backup.go":                   1,
			"app/catalogview.go":              4,
			"app/cloudoptin.go":               2,
			"app/connectflow_view.go":         6,
			"app/connectprompt.go":            1,
			"app/connform_engines.go":         6,
			"app/connform_gateways.go":        3,
			"app/connform_kubectl.go":         1,
			"app/connform_options.go":         1,
			"app/connform_panel.go":           4,
			"app/connform_route.go":           1,
			"app/connform_safety.go":          2,
			"app/connform_secrets.go":         1,
			"app/connform_sections.go":        1,
			"app/connform_ssh.go":             1,
			"app/connform_view.go":            3,
			"app/dbeaverimport.go":            4,
			"app/extensions.go":               2,
			"app/fill_view.go":                5,
			"app/generate.go":                 3,
			"app/history.go":                  2,
			"app/importfile_view.go":          2,
			"app/keys.go":                     5,
			"app/navfilter.go":                2,
			"app/navfoot.go":                  2,
			"app/navrowstart.go":              1,
			"app/navschemas.go":               1,
			"app/navview.go":                  2,
			"app/notifications.go":            3,
			"app/palette.go":                  5,
			"app/pendingtx_view.go":           7,
			"app/rowcompare.go":               1,
			"app/search.go":                   3,
			"app/settings.go":                 1,
			"app/shortcuts.go":                3,
			"app/snippets.go":                 1,
			"app/sqlfile.go":                  1,
			"app/startpage.go":                7,
			"app/statusbar.go":                4,
			"app/storagesheet_view.go":        1,
			"app/tabbar.go":                   2,
			"app/teleport.go":                 1,
			"app/titlebar.go":                 1,
			"app/tour.go":                     2,
			"app/transfer.go":                 2,
			"app/txsafety.go":                 1,
			"app/users.go":                    4,
			"ui/chart/chart_view.go":          7,
			"ui/chat/input.go":                4,
			"ui/chat/modelpicker.go":          5,
			"ui/chat/view.go":                 10,
			"ui/dashboard/panels.go":          1,
			"ui/dashboard/panelview.go":       5,
			"ui/dataview/compare.go":          2,
			"ui/dataview/exportui.go":         2,
			"ui/dataview/gensql.go":           1,
			"ui/dataview/gridcards.go":        1,
			"ui/dataview/gridfilter.go":       1,
			"ui/dataview/gridlayout.go":       2,
			"ui/dataview/gridviews.go":        3,
			"ui/dataview/jsontree.go":         1,
			"ui/dataview/panel_calc.go":       1,
			"ui/dataview/panel_value.go":      3,
			"ui/dataview/panels.go":           8,
			"ui/dataview/profile.go":          2,
			"ui/dataview/refpicker.go":        4,
			"ui/dataview/table.go":            2,
			"ui/dataview/valueeditor.go":      3,
			"ui/dataview/viewer_view.go":      4,
			"ui/designer/designer.go":         1,
			"ui/designer/sections.go":         5,
			"ui/editor/hover.go":              2,
			"ui/er/canvas.go":                 5,
			"ui/er/er.go":                     2,
			"ui/modelview/detail.go":          5,
			"ui/modelview/generate.go":        1,
			"ui/modelview/migration.go":       2,
			"ui/modelview/tab.go":             1,
			"ui/mongo/colldialogs.go":         4,
			"ui/mongo/collview.go":            2,
			"ui/mongo/consoleview.go":         4,
			"ui/mongo/docs.go":                2,
			"ui/query/dock.go":                2,
			"ui/query/errors.go":              2,
			"ui/query/messages.go":            2,
			"ui/query/navigate.go":            2,
			"ui/query/notebook_view.go":       9,
			"ui/query/outline.go":             2,
			"ui/query/plan.go":                10,
			"ui/query/plancompare.go":         3,
			"ui/query/switcher.go":            2,
			"ui/query/toolbar.go":             3,
			"ui/querybuilder/querybuilder.go": 5,
			"ui/redis/console.go":             3,
			"ui/redis/keys.go":                1,
			"ui/redis/memory.go":              3,
			"ui/redis/modules.go":             1,
			"ui/redis/panels.go":              6,
			"ui/redis/pubsub.go":              4,
			"ui/redis/search.go":              4,
			"ui/redis/series.go":              2,
			"ui/redis/stream.go":              1,
			"ui/redis/stringvalue.go":         1,
			"ui/redis/value.go":               4,
		}
		checkRatchet(t, "Padding", got, want, details)
	})

	t.Run("Gap", func(t *testing.T) {
		got, details := checkRawGap(tree)
		want := map[string]int{
			"app/activity.go":                 2,
			"app/auditview.go":                5,
			"app/backup.go":                   3,
			"app/catalogview.go":              4,
			"app/cloudoptin.go":               2,
			"app/connectflow_view.go":         14,
			"app/connectprompt.go":            2,
			"app/connform_engines.go":         4,
			"app/connform_gateways.go":        4,
			"app/connform_kubectl.go":         2,
			"app/connform_network.go":         5,
			"app/connform_onconnect.go":       2,
			"app/connform_options.go":         4,
			"app/connform_panel.go":           13,
			"app/connform_pin.go":             2,
			"app/connform_route.go":           6,
			"app/connform_safety.go":          2,
			"app/connform_save.go":            1,
			"app/connform_secrets.go":         2,
			"app/connform_sections.go":        7,
			"app/connform_ssh.go":             3,
			"app/connform_view.go":            8,
			"app/dashboards.go":               2,
			"app/dbeaverimport.go":            5,
			"app/dropfiles.go":                1,
			"app/extensions.go":               2,
			"app/fill_view.go":                9,
			"app/generate.go":                 5,
			"app/history.go":                  3,
			"app/importfile_view.go":          10,
			"app/keys.go":                     5,
			"app/models.go":                   4,
			"app/navfilter.go":                2,
			"app/navfoot.go":                  4,
			"app/navrows.go":                  2,
			"app/navschemas.go":               4,
			"app/navview.go":                  1,
			"app/newproject.go":               2,
			"app/notifications.go":            3,
			"app/palette.go":                  3,
			"app/pendingtx_view.go":           12,
			"app/renameform.go":               1,
			"app/rowcompare.go":               5,
			"app/search.go":                   4,
			"app/settings.go":                 6,
			"app/shortcuts.go":                2,
			"app/snippets.go":                 1,
			"app/sqlfile.go":                  6,
			"app/startpage.go":                14,
			"app/statusbar.go":                4,
			"app/storagesheet_view.go":        10,
			"app/tabbar.go":                   2,
			"app/teleport.go":                 1,
			"app/titlebar.go":                 3,
			"app/tour.go":                     2,
			"app/transfer.go":                 3,
			"app/txsafety.go":                 2,
			"app/users.go":                    6,
			"ui/chart/chart_view.go":          6,
			"ui/chat/input.go":                8,
			"ui/chat/modelpicker.go":          3,
			"ui/chat/view.go":                 17,
			"ui/dashboard/paneledit.go":       3,
			"ui/dashboard/panels.go":          1,
			"ui/dashboard/panelview.go":       10,
			"ui/dataview/exportui.go":         7,
			"ui/dataview/filterbuilder.go":    4,
			"ui/dataview/gensql.go":           2,
			"ui/dataview/gridclipboard.go":    2,
			"ui/dataview/gridfilter.go":       5,
			"ui/dataview/gridkeys.go":         1,
			"ui/dataview/gridviews.go":        1,
			"ui/dataview/keyform.go":          3,
			"ui/dataview/panel_calc.go":       2,
			"ui/dataview/panel_value.go":      2,
			"ui/dataview/panels.go":           9,
			"ui/dataview/profile.go":          4,
			"ui/dataview/refpicker.go":        2,
			"ui/dataview/table.go":            5,
			"ui/dataview/valueeditor.go":      5,
			"ui/dataview/viewer_status.go":    4,
			"ui/dataview/viewer_view.go":      1,
			"ui/designer/designer.go":         2,
			"ui/designer/sections.go":         5,
			"ui/editor/hover.go":              2,
			"ui/er/canvas.go":                 2,
			"ui/er/er.go":                     1,
			"ui/modelview/compare.go":         4,
			"ui/modelview/detail.go":          7,
			"ui/modelview/generate.go":        3,
			"ui/modelview/migration.go":       5,
			"ui/modelview/tab.go":             3,
			"ui/mongo/colldialogs.go":         4,
			"ui/mongo/collview.go":            5,
			"ui/mongo/consoleview.go":         3,
			"ui/mongo/docs.go":                1,
			"ui/mongo/tree.go":                2,
			"ui/query/dock.go":                5,
			"ui/query/errors.go":              4,
			"ui/query/messages.go":            8,
			"ui/query/navigate.go":            3,
			"ui/query/notebook_view.go":       8,
			"ui/query/outline.go":             3,
			"ui/query/params.go":              4,
			"ui/query/plan.go":                10,
			"ui/query/plancompare.go":         2,
			"ui/query/scansize.go":            1,
			"ui/query/toolbar.go":             1,
			"ui/querybuilder/querybuilder.go": 13,
			"ui/redis/bulk.go":                3,
			"ui/redis/console.go":             2,
			"ui/redis/decodeview.go":          1,
			"ui/redis/keys.go":                4,
			"ui/redis/memory.go":              4,
			"ui/redis/modules.go":             7,
			"ui/redis/newkey.go":              1,
			"ui/redis/panels.go":              2,
			"ui/redis/pubsub.go":              5,
			"ui/redis/search.go":              3,
			"ui/redis/series.go":              2,
			"ui/redis/stream.go":              6,
			"ui/redis/stringvalue.go":         3,
			"ui/redis/value.go":               8,
		}
		checkRatchet(t, "Gap", got, want, details)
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
			fn, matched := isPkgCall(pf, call, pkgStyle, "FontSize")
			if !matched {
				fn, matched = isPkgCall(pf, call, pkgWidgets, "ScaledFont")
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
			name, ok := isPkgCall(pf, call, pkgUI, "Icon", "Spinner", "Text", "Textf", "TextInput", "TextInputBase")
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
				if _, ok := isPkgCall(pf, attr, pkgStyle, "FontSize"); !ok || len(attr.Args) == 0 {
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

func checkRawPadding(tree *parsedTree) (map[string]int, map[string][]string) {
	return checkRawStyleNumericCall(tree, "Padding", "style.Padding uses raw non-zero numbers; use widgets.Pad/Pad*/DialogPad")
}

func checkRawGap(tree *parsedTree) (map[string]int, map[string][]string) {
	return checkRawStyleNumericCall(tree, "Gap", "style.Gap uses raw non-zero number; use widgets.Space")
}

func checkRawStyleNumericCall(tree *parsedTree, fnName, msg string) (map[string]int, map[string][]string) {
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
			if _, ok := isPkgCall(pf, call, pkgStyle, fnName); !ok {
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
