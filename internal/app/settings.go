package app

import (
	"fmt"
	"log"
	"os"
	"slices"
	"sync"
	"time"

	"dgopher/internal/keymap"
	"dgopher/internal/project"
	"dgopher/internal/settings"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// appearances are the appearances the app offers: following the system,
// light or dark, then the themes by their names.
var appearances = []string{"System", "Light", "Dark"}

// settingsDialog is the settings dialog: its page (an index of
// settingsPages), and whether a change waits to be saved.
type settingsDialog struct {
	open                  *ui.Signal[bool]
	page                  *ui.Signal[int]
	dirty                 bool
	auditRetentionDirty   bool
	auditRetentionPending int
}

// openSettings opens the settings, the themes read again.
func (a *App) openSettings() {
	a.loadThemes()
	if d := a.dialogSlots.settings.Peek(); d != nil {
		d.auditRetentionDirty = false
		return
	}
	a.dialogSlots.settings.Set(&settingsDialog{
		open: ui.NewSignal(true),
		page: ui.NewSignal(a.settingsPage),
	})
}

// appearanceOf is the label of the setting's appearance.
func appearanceOf(s string) string {
	switch s {
	case "system", "":
		return "System"
	case "light":
		return "Light"
	case "dark":
		return "Dark"
	}
	return s
}

// loadThemes reads the user's themes, the built-in ones first; a file
// that does not read is logged.
func (a *App) loadThemes() {
	themes, errs := widgets.LoadThemes(widgets.ThemesDir(a.st.Dir()))
	for _, err := range errs {
		log.Println("themes:", err)
	}
	a.themes = themes
}

// applyTheme follows the appearance the user chose: the system's, light,
// dark, or a theme, in its own light or dark.
func (a *App) applyTheme() {
	s := a.settings.Theme
	source := map[string]mygo.ThemeSource{"light": mygo.ThemeLight, "dark": mygo.ThemeDark}[s]
	// Light and dark are themes of their base alone: the app shows them
	// itself, as a system that stays dark would not.
	var theme *widgets.Theme
	if i := slices.IndexFunc(a.themes, func(t widgets.Theme) bool { return t.Name == s }); i >= 0 {
		theme = &a.themes[i]
		source = mygo.ThemeLight
		if theme.Base == "dark" {
			source = mygo.ThemeDark
		}
	} else if source != "" {
		theme = &widgets.Theme{Base: s}
	} else {
		source = mygo.ThemeSystem // as for a theme taken away since
	}
	widgets.UseTheme(theme)
	mygo.Theme.SetSource(source)
	a.applyEditorLook()
}

// fallbackMonoFamilies and fallbackUIFamilies are suggested when the
// system lists no families, or no monospaced one.
var (
	fallbackMonoFamilies = []string{"JetBrains Mono", "Fira Code", "SF Mono", "Menlo", "Monaco", "Consolas", "Cascadia Code",
		"Source Code Pro", "IBM Plex Mono", "Ubuntu Mono", "DejaVu Sans Mono", "Hack"}
	fallbackUIFamilies = []string{"Inter", "SF Pro Text", "Helvetica Neue", "Segoe UI", "Roboto", "Noto Sans", "Ubuntu", "Cantarell", "IBM Plex Sans"}
)

// systemFontFamilies lists the system's families; a test replaces it.
var systemFontFamilies = ui.FontFamilies

// The font suggestions, made the first time Settings shows them.
var (
	fontFamiliesMu           sync.Mutex
	monoFamilies, uiFamilies []string
)

// fontFamilySuggestions gives the editor's suggestions, the monospaced
// families, and the interface's, every family.
func fontFamilySuggestions() (mono, all []string) {
	families := systemFontFamilies()
	if len(families) == 0 {
		return fallbackMonoFamilies, fallbackUIFamilies
	}
	for _, f := range families {
		if f.Monospaced {
			mono = append(mono, f.Name)
		}
		all = append(all, f.Name)
	}
	if len(mono) == 0 {
		mono = fallbackMonoFamilies
	}
	return mono, all
}

// The pages of the settings, as their tabs name them.
var settingsPages = []string{"Appearance", "Editor", "Results", "Notifications", "Safety", "Storage"}

func (d *settingsDialog) view(a *App) *ui.Signal[bool] {
	c := ui.Current()
	size := c.Size()
	if d.open == nil {
		d.open = ui.NewSignal(true)
	}
	if d.page == nil {
		d.page = ui.NewSignal(a.settingsPage)
	}
	widgets.Dialog(d.open, widgets.DialogMedium, func(panel ui.Element) {
		panel.Style(style.Height(func() float32 { return min(620, size.Get().Height-40) })).Role(ui.RoleDialog).Label("Settings")
		widgets.DialogHeader(func() { widgets.DialogTitle("Settings") })
		ui.Row().Style(style.Padding(0, widgets.DialogPad), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Tabs(d.page, settingsPages...).Label("Settings pages")
		})
		ui.ScrollView().Style(style.Grow(1), style.Shrink(1)).Children(func() {
			ui.DynamicOn(d.page.Get, func(page int) {
				ui.Form(func() {
					switch settingsPages[page] {
					case "Appearance":
						a.appearancePage(d)
					case "Editor":
						a.editorPage(d)
					case "Results":
						a.resultsPage()
					case "Notifications":
						a.notificationsPage()
					case "Safety":
						a.safetyPage(d)
					case "Storage":
						a.storagePage()
					}
				}).Style(style.Padding(widgets.Pad(widgets.SpaceLG, widgets.SpaceXL)))
			})
		})
		widgets.DialogActions(func() {
			ui.Spacer()
			widgets.OnConfirm(ui.PrimaryButton("Done"), func() {
				d.open.Set(false)
			})
		})
	})
	return d.open
}

func (d *settingsDialog) onClose(a *App) {
	if d.page != nil {
		a.settingsPage = d.page.Peek()
	}
	if d.auditRetentionDirty {
		a.settings.AuditRetentionDays = d.auditRetentionPending
	}
	if d.dirty || d.auditRetentionDirty {
		a.SaveSettings()
		a.notifySettingsChanged()
	}
	if d.auditRetentionDirty {
		for _, p := range a.projects {
			if p.Audit != nil {
				p.Audit.SetRetentionDays(a.settings.AuditRetentionDays)
			}
		}
	}
}

// appearancePage chooses the theme and the fonts.
func (a *App) appearancePage(d *settingsDialog) {
	fontFamiliesMu.Lock()
	if uiFamilies == nil {
		monoFamilies, uiFamilies = fontFamilySuggestions()
	}
	mono, uiAll := monoFamilies, uiFamilies
	fontFamiliesMu.Unlock()
	appearance := ui.NewSignal(appearanceOf(a.settings.Theme))
	choices := slices.Clone(appearances)
	for _, t := range a.themes {
		choices = append(choices, t.Name)
	}
	ui.Field("Theme", func() {
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
			ui.Select(appearance, choices).Label("Theme").Style(style.Width(240)).OnChange(func() {
				sel := appearance.Peek()
				a.settings.Theme = sel
				if i := slices.Index(appearances, sel); i >= 0 {
					a.settings.Theme = []string{"system", "light", "dark"}[i]
				}
				a.applyTheme()
				a.notifySettingsChanged()
				a.SaveSettings()
			})
			ui.Button("Themes Folder").Tooltip("Add a theme as a JSON file there: see the documentation").OnClick(func() {
				if dir, err := a.makeThemesFolder(); err != nil {
					a.ShowReport(widgets.ErrorReportOf("Could not make the themes folder", err))
				} else {
					host.OpenPath(a, "Could not open the themes folder", dir)
				}
			})
		})
	}).Description("System follows the system's appearance. A theme is light or dark; the themes folder's are read as Settings opens.")
	editorFontFamily := ui.NewSignal(a.settings.EditorFontFamily)
	ui.Field("Editor font", func() {
		ui.Autocomplete(editorFontFamily, mono).Placeholder("Monospace, the system's").Label("Editor font").Style(style.Width(240)).OnChange(func() {
			a.settings.EditorFontFamily = editorFontFamily.Peek()
			a.applyTheme()
			a.notifySettingsChanged()
			d.dirty = true
			a.markSettingsDirty()
		})
	})
	font := ui.NewSignal(float64(a.settings.EditorFont))
	ui.Field("Editor font size", func() {
		ui.NumberInput(font, settings.MinFontSize, settings.MaxEditorFont, 1).Label("Editor font size").OnChange(func() {
			a.settings.EditorFont = float32(font.Peek())
			a.notifySettingsChanged()
			a.SaveSettings()
		})
	})
	// The grids' text had its size from keys and a pinch, which zoom the
	// whole window now: it is set here, as the editors' is.
	gridFont := ui.NewSignal(float64(a.settings.GridFontSize()))
	ui.Field("Grid font size", func() {
		ui.NumberInput(gridFont, settings.MinFontSize, settings.MaxGridFont, 1).Label("Grid font size").OnChange(func() {
			a.settings.GridFont = float32(gridFont.Peek())
			a.notifySettingsChanged()
			a.SaveSettings()
		})
	})
	uiFontFamily := ui.NewSignal(a.settings.UIFontFamily)
	ui.Field("Interface font", func() {
		ui.Autocomplete(uiFontFamily, uiAll).Placeholder("The system's").Label("Interface font").Style(style.Width(240)).OnChange(func() {
			a.settings.UIFontFamily = uiFontFamily.Peek()
			a.notifySettingsChanged()
			d.dirty = true
			a.markSettingsDirty()
		})
	}).Description("A family the system lacks shows in its own font.")
	ui.Field("Window zoom", func() {
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
			widgets.OnClickTip(
				widgets.IconButton(widgets.IconMinus, "Zoom out"),
				keymap.HintFn("Zoom out", keymap.ZoomOut),
				func() string { return widgets.When(a.zoom() <= zoomSteps[0], "Already at minimum zoom") },
				func() { a.stepZoom(-1) },
			)
			ui.Text(func() string { return fmt.Sprintf("%.0f%%", a.zoom()*100) }).
				Style(style.FontFeatures("tnum"), style.MinWidth(48), style.TextAlign(style.Center))
			widgets.OnClickTip(
				widgets.IconButton(widgets.IconPlus, "Zoom in"),
				keymap.HintFn("Zoom in", keymap.ZoomIn),
				func() string { return widgets.When(a.zoom() >= zoomSteps[len(zoomSteps)-1], "Already at maximum zoom") },
				func() { a.stepZoom(1) },
			)
			widgets.OnClickTip(
				ui.Button("Reset"),
				keymap.HintFn("Reset zoom to 100%", keymap.ZoomReset),
				func() string { return widgets.When(a.zoom() == 1, "Already at 100%") },
				func() { a.stepZoom(0) },
			)
		})
	}).Description("Scales the entire window, including menus, toolbars, and editors.")
	a.hoverCardsSetting()
}

// hoverSettings are the cards' settings as the user chose them.
func hoverSettings(p settings.HoverCardPrefs) widgets.HoverSettings {
	h := widgets.HoverSettings{Off: p.Off, Delay: widgets.DefaultHoverDelay}
	if p.DelayMs > 0 {
		h.Delay = time.Duration(p.DelayMs) * time.Millisecond
	}
	if len(p.Hidden) > 0 {
		h.Hidden = map[string]bool{}
		for _, s := range p.Hidden {
			h.Hidden[s] = true
		}
	}
	return h
}

// hoverCardSurfaces are the places cards show, as settings name them.
var hoverCardSurfaces = []struct{ id, label string }{
	{widgets.CardEditor, "In the SQL editor"},
	{widgets.CardSidebar, "In the sidebar"},
	{widgets.CardDiagram, "In ER diagrams"},
}

// hoverCardsSetting sets whether, where and how soon hover cards show.
func (a *App) hoverCardsSetting() {
	p := &a.settings.HoverCards
	on := ui.NewSignal(!p.Off)
	ui.Field("Hover cards", func() {
		ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
			ui.Checkbox(on, "Show what the pointer rests on: tables, columns, functions, values").OnChange(func() {
				p.Off = !on.Peek()
				a.notifySettingsChanged()
				a.SaveSettings()
			})
			ui.Show(on, func() {
				ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceMD)), style.Wrap(true)).Children(func() {
					for _, surf := range hoverCardSurfaces {
						surf := surf
						shown := ui.NewSignal(!slices.Contains(p.Hidden, surf.id))
						ui.Checkbox(shown, surf.label).Key(surf.id).OnChange(func() {
							p.Hidden = slices.DeleteFunc(p.Hidden, func(h string) bool { return h == surf.id })
							if !shown.Peek() {
								p.Hidden = append(p.Hidden, surf.id)
							}
							a.notifySettingsChanged()
							a.SaveSettings()
						})
					}
				})
				delayVal := float64(widgets.DefaultHoverDelay.Milliseconds())
				if p.DelayMs > 0 {
					delayVal = float64(p.DelayMs)
				}
				delay := ui.NewSignal(delayVal)
				ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
					ui.Text("Wait")
					ui.NumberInput(delay, 100, 2000, 100).Label("Wait before a card shows, in milliseconds").OnChange(func() {
						p.DelayMs = int(delay.Peek())
						a.notifySettingsChanged()
						a.SaveSettings()
					})
					ui.Text("ms before a card shows").Style(style.TextColor(widgets.MutedColor()))
				})
			})
		})
	}).Description(func() string {
		keymap.Version()
		return "Cards open once the pointer rests on a name, then at once on the next. " + keymap.Hint("In the editor", keymap.ShowHover) + " shows the card of the name at the caret."
	})
}

// makeThemesFolder makes the folder of the user's themes, when it is
// not there yet, the user's alone as the rest of the config.
func (a *App) makeThemesFolder() (string, error) {
	dir := widgets.ThemesDir(a.st.Dir())
	return dir, os.MkdirAll(dir, 0o700)
}

// editorPage sets how the SQL editor runs statements, how code editors
// scroll, and the keys they take.
func (a *App) editorPage(d *settingsDialog) {
	ui.Field("Statements end", func() {
		blank := ui.NewSignal(!a.settings.SemicolonOnly)
		ui.Checkbox(blank, "At a blank line, as well as at ;").OnChange(func() {
			a.settings.SemicolonOnly = !blank.Peek()
			a.notifySettingsChanged()
			a.SaveSettings()
		})
	}).Description(func() string {
		keymap.Version()
		return "As in DBeaver: " + keymap.Hint("running a statement", keymap.Run) + " runs the one around the caret, up to the blank lines around it."
	})
	ui.Field("On error in a script", func() {
		initCont := 0
		if a.settings.ContinueOnError {
			initCont = 1
		}
		cont := ui.NewSignal(initCont)
		ui.Segmented(cont, "Stop", "Continue").Label("On error in a script").OnChange(func() {
			a.settings.ContinueOnError = cont.Peek() == 1
			a.notifySettingsChanged()
			a.SaveSettings()
		})
	})
	ui.Field("Sticky scroll", func() {
		on := ui.NewSignal(!a.settings.NoStickyScroll)
		ui.Checkbox(on, "Pin the line that opens each subquery or object you're in").OnChange(func() {
			a.settings.NoStickyScroll = !on.Peek()
			a.notifySettingsChanged()
			a.SaveSettings()
		})
	}).Description("While you scroll, the lines that open the subqueries, parentheses and JSON objects around the top line stay pinned above it. Every code editor: SQL tabs, notebooks, JSON documents and value editors.")
	ui.Field("Vim", func() {
		vim := ui.NewSignal(a.settings.Vim)
		ui.Checkbox(vim, "Vim key bindings").OnChange(func() {
			a.settings.Vim = vim.Peek()
			a.notifySettingsChanged()
			a.SaveSettings()
		})
	}).Description("Normal, insert and visual modes, motions, operators, text objects, . and :w.")
	ui.Field("Shortcuts", func() {
		ui.Button("Customize Keyboard Shortcuts…").OnClick(func() {
			d.open.Set(false)
			a.dialogSlots.keys.Set(newKeysEditor())
		})
	}).Description("Change the keys of the app's commands.")
}

// resultsPage sets how results read and tell they are done.
func (a *App) resultsPage() {
	page := ui.NewSignal(float64(a.settings.PageSize))
	ui.Field("Rows per page", func() {
		ui.NumberInput(page, 50, 10000, 50).Label("Rows per page").OnChange(func() {
			a.settings.PageSize = int(page.Peek())
			a.notifySettingsChanged()
			a.SaveSettings()
		})
	}).Description("Results load this many rows at a time as you scroll.")
}

// The alerts a notifications setting chooses from, as its menu names them.
var alertChoices = []struct {
	alert settings.Alert
	label string
}{
	{settings.AlertOff, "Off"},
	{settings.AlertNotification, "Notifications only"},
	{settings.AlertSound, "Sound only"},
	{settings.AlertBoth, "Notifications with sound"},
}

// notificationsPage sets how long work and work at risk tell of
// themselves while DGopher is in the background.
func (a *App) notificationsPage() {
	ui.Field("When long work ends", func() {
		a.alertSetting(&a.settings.NotifyLongWork, "When long work ends")
	}).Description("Statements, scripts, Redis commands, AI chat replies, exports, imports, backups and copies that end while DGopher is in the background.")
	ui.Show(func() bool {
		a.settingsVer.Get()
		return a.settings.NotifyLongWork.On()
	}, func() {
		ui.Field("Long work takes", func() {
			a.numberSetting(&a.settings.NotifyAfter, 1, 3600, 5, "Seconds", "seconds or more")
		})
	})
	ui.Field("When work is at risk", func() {
		a.alertSetting(&a.settings.NotifyAtRisk, "When work is at risk")
	}).Description("Right away, while DGopher is in the background: an idle transaction about to roll back, a dropped SSH tunnel, work lost after sleep. With either, the taskbar button flashes; on macOS the Dock icon bounces.")
}

// alertSetting chooses an alert from a menu.
func (a *App) alertSetting(setting *settings.Alert, label string) {
	initial := alertChoices[len(alertChoices)-1].label // an alert this version does not know tells as both
	labels := make([]string, len(alertChoices))
	for i, ch := range alertChoices {
		labels[i] = ch.label
		if ch.alert == *setting {
			initial = ch.label
		}
	}
	chosen := ui.NewSignal(initial)
	ui.Select(chosen, labels).Style(style.Width(240)).Label(label).OnChange(func() {
		sel := chosen.Peek()
		for _, ch := range alertChoices {
			if ch.label == sel {
				*setting = ch.alert
			}
		}
		a.notifySettingsChanged()
		a.SaveSettings()
	})
}

// numberSetting sets a whole-number setting, with its unit after it.
func (a *App) numberSetting(setting *int, low, high, step float64, label, unit string) {
	value := ui.NewSignal(float64(*setting))
	ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
		ui.NumberInput(value, low, high, step).Label(label).OnChange(func() {
			*setting = int(value.Peek())
			a.notifySettingsChanged()
			a.SaveSettings()
		})
		ui.Text(unit).Style(style.TextColor(widgets.MutedColor()))
	})
}

// safetyPage sets what asks before it changes rows, and what values hide.
func (a *App) safetyPage(d *settingsDialog) {
	ui.Field("Large changes", func() {
		a.numberSetting(&a.settings.ChangeLimit, 0, 1_000_000, 100, "Rows a change makes without asking", "rows, 0 for no limit")
	}).Description("On staging and production in auto-commit, an UPDATE, DELETE, MERGE, REPLACE or upsert that changes more rows than this asks before it commits; until then it is held in a transaction.")
	ui.Field("Large scans", func() {
		a.numberSetting(&a.settings.ScanLimit, 0, 1_000_000_000, 100_000, "Rows a scan reads without asking", "rows, 0 for no limit")
	}).Description("On production, each statement is explained before it runs, and one whose plan reads more rows of a table than this asks first. SQLite plans give no row estimates and are not checked.")
	ui.Field("Sensitive values", func() {
		hide := ui.NewSignal(!a.settings.ShowSensitive)
		ui.Checkbox(hide, "Hide the values of columns that look sensitive").OnChange(func() {
			a.settings.ShowSensitive = !hide.Peek()
			a.notifySettingsChanged()
			a.SaveSettings()
		})
	}).Description("Passwords, tokens, keys and card numbers show as •••••• in the grids. Any column's values can be hidden or shown from its header's menu.")
	ui.Field("Audit retention", func() {
		a.auditRetentionSetting(d)
	}).Description("Older audit entries automatically move to compressed archive files in .dgopher/audit/. Choosing a retention window removes entries older than that age when Settings closes.")
}

var auditRetentionChoices = []struct {
	days  int
	label string
}{
	{0, "Keep forever"},
	{365, "1 year"},
	{90, "90 days"},
	{30, "30 days"},
}

func (a *App) auditRetentionSetting(d *settingsDialog) {
	days := max(0, a.settings.AuditRetentionDays)
	if d.auditRetentionDirty {
		days = d.auditRetentionPending
	}
	labels := make([]string, 0, len(auditRetentionChoices)+1)
	initial := ""
	for _, ch := range auditRetentionChoices {
		labels = append(labels, ch.label)
		if ch.days == days {
			initial = ch.label
		}
	}
	if initial == "" {
		initial = fmt.Sprintf("%d days", days)
		if days == 1 {
			initial = "1 day"
		}
		labels = append(labels, initial)
	}
	chosen := ui.NewSignal(initial)
	ui.Select(chosen, labels).Style(style.Width(240)).Label("Audit retention").OnChange(func() {
		sel := chosen.Peek()
		next := days
		for _, ch := range auditRetentionChoices {
			if ch.label == sel {
				next = ch.days
				break
			}
		}
		d.auditRetentionPending = next
		d.auditRetentionDirty = true
	})
}

// storagePage says where the app keeps what it keeps.
func (a *App) storagePage() {
	ui.Field("Folder", func() {
		ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
			ui.Text(a.st.Dir()).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall)).Selectable()
			ui.Text("App settings, the destinations you trusted, and SSH host keys. Everything else is in each project's folder: "+project.File+" and queries to share, and "+project.LocalDir+"/ (ignored by Git) for history, open files and the audit log.").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
			ui.Row().Children(func() {
				ui.Button("Show in Folder").OnClick(func() {
					host.OpenPath(a, "Could not open DGopher's folder", a.st.Dir())
				})
			})
		})
	})
	keychain := "Passwords are kept in the system keychain."
	if !a.st.Secrets().Available() {
		keychain = "No system keychain is available: passwords are never saved, and asked on connect."
	}
	ui.Field("Passwords", func() {
		ui.Text(keychain).Style(widgets.FontSize(widgets.TextBody))
	})
}
