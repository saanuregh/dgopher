package app

import (
	"cmp"
	"fmt"
	"log"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"dgopher/internal/keymap"
	"dgopher/internal/project"
	"dgopher/internal/settings"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// appearances are the appearances the app offers: following the system,
// light or dark, then the themes by their names.
var appearances = []string{"System", "Light", "Dark"}

// settingsDialog is the settings dialog: whether it shows, its page (an
// index of settingsPages), and whether a change waits to be saved.
type settingsDialog struct {
	open                  bool
	page                  int
	dirty                 bool
	auditRetentionDirty   bool
	auditRetentionPending int
}

// openSettings opens the settings, the themes read again.
func (a *App) openSettings() {
	a.loadThemes()
	a.settingsDialog.auditRetentionDirty = false
	a.settingsDialog.open = true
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
	widgets.MonoFont = cmp.Or(strings.TrimSpace(a.settings.EditorFontFamily), widgets.DefaultMonoFont)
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

func (a *App) settingsView(c *ui.Context) {
	th := c.Theme()
	wasOpen := a.settingsDialog.open
	open := wasOpen
	widgets.Dialog(c, &open, widgets.DialogMedium, func(panel ui.Element) {
		_, winH := c.Size()
		panel.Height(min(620, winH-40)).Role(ui.RoleDialog).Label("Settings")
		widgets.DialogHeader(c, func() { widgets.DialogTitle(c, "Settings") })
		ui.Row(c).Padding(0, widgets.DialogPad).BorderWidth(0, 0, 1, 0).BorderColor(th.Border).Children(func() {
			ui.Tabs(c, &a.settingsDialog.page, settingsPages...).Label("Settings pages")
		})
		ui.Scroll(c).Grow(1).Shrink(1).Children(func() {
			ui.Form(c, func() {
				switch settingsPages[a.settingsDialog.page] {
				case "Appearance":
					a.appearancePage(c)
				case "Editor":
					a.editorPage(c, &open)
				case "Results":
					a.resultsPage(c)
				case "Notifications":
					a.notificationsPage(c)
				case "Safety":
					a.safetyPage(c)
				case "Storage":
					a.storagePage(c)
				}
			}).Padding(16, 20)
		})
		widgets.DialogActions(c, func() {
			ui.Spacer(c)
			if widgets.Activated(c, ui.PrimaryButton(c, "Done")) {
				open = false
			}
		})
	})
	a.settingsDialog.open = open
	if wasOpen && !open && a.settingsDialog.auditRetentionDirty {
		a.settingsDialog.auditRetentionDirty = false
		a.settings.AuditRetentionDays = a.settingsDialog.auditRetentionPending
		a.SaveSettings()
		for _, p := range a.projects {
			if p.Audit != nil {
				p.Audit.SetRetentionDays(a.settings.AuditRetentionDays)
			}
		}
	}
}

// appearancePage chooses the theme and the fonts.
func (a *App) appearancePage(c *ui.Context) {
	fontFamiliesMu.Lock()
	if uiFamilies == nil {
		monoFamilies, uiFamilies = fontFamilySuggestions()
	}
	mono, uiAll := monoFamilies, uiFamilies
	fontFamiliesMu.Unlock()
	appearance := appearanceOf(a.settings.Theme)
	choices := slices.Clone(appearances)
	for _, t := range a.themes {
		choices = append(choices, t.Name)
	}
	ui.Field(c, "Theme", func() {
		ui.Row(c).Gap(8).Children(func() {
			if ui.Select(c, &appearance, choices).Label("Theme").Width(240).Changed() {
				a.settings.Theme = appearance
				if i := slices.Index(appearances, appearance); i >= 0 {
					a.settings.Theme = []string{"system", "light", "dark"}[i]
				}
				a.applyTheme()
				a.SaveSettings()
			}
			if ui.Button(c, "Themes Folder").Tooltip("Add a theme as a JSON file there: see the documentation").Clicked() {
				if dir, err := a.makeThemesFolder(); err != nil {
					a.ShowReport(widgets.ErrorReportOf("Could not make the themes folder", err))
				} else {
					mygo.Shell.OpenPath(dir)
				}
			}
		})
	}).Description("System follows the system's appearance. A theme is light or dark; the themes folder's are read as Settings opens.")
	ui.Field(c, "Editor font", func() {
		if ui.Autocomplete(c, &a.settings.EditorFontFamily, mono).Placeholder("Monospace, the system's").Label("Editor font").Width(240).Changed() {
			a.applyTheme()
			a.settingsDialog.dirty = true
		}
	})
	font := float64(a.settings.EditorFont)
	ui.Field(c, "Editor font size", func() {
		if ui.NumberInput(c, &font, settings.MinFontSize, settings.MaxEditorFont, 1).Changed() {
			a.settings.EditorFont = float32(font)
			a.SaveSettings()
		}
	})
	// The grids' text had its size from keys and a pinch, which zoom the
	// whole window now: it is set here, as the editors' is.
	gridFont := float64(a.settings.GridFontSize())
	ui.Field(c, "Grid font size", func() {
		if ui.NumberInput(c, &gridFont, settings.MinFontSize, settings.MaxGridFont, 1).Label("Grid font size").Changed() {
			a.settings.GridFont = float32(gridFont)
			a.SaveSettings()
		}
	})
	ui.Field(c, "Interface font", func() {
		if ui.Autocomplete(c, &a.settings.UIFontFamily, uiAll).Placeholder("The system's").Label("Interface font").Width(240).Changed() {
			a.settingsDialog.dirty = true
		}
	}).Description("A family the system lacks shows in its own font.")
	a.hoverCardsSetting(c)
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
func (a *App) hoverCardsSetting(c *ui.Context) {
	p := &a.settings.HoverCards
	ui.Field(c, "Hover cards", func() {
		ui.Column(c).Gap(6).Children(func() {
			on := !p.Off
			if ui.Checkbox(c, &on, "Show what the pointer rests on: tables, columns, functions, values").Changed() {
				p.Off = !on
				a.SaveSettings()
			}
			if p.Off {
				return
			}
			ui.Row(c).Gap(12).Wrap().Children(func() {
				for _, s := range hoverCardSurfaces {
					shown := !slices.Contains(p.Hidden, s.id)
					if ui.Checkbox(c.Key(s.id), &shown, s.label).Changed() {
						p.Hidden = slices.DeleteFunc(p.Hidden, func(h string) bool { return h == s.id })
						if !shown {
							p.Hidden = append(p.Hidden, s.id)
						}
						a.SaveSettings()
					}
				}
			})
			delay := float64(widgets.DefaultHoverDelay.Milliseconds())
			if p.DelayMs > 0 {
				delay = float64(p.DelayMs)
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "Wait")
				if ui.NumberInput(c, &delay, 100, 2000, 100).Label("Wait before a card shows, in milliseconds").Changed() {
					p.DelayMs = int(delay)
					a.SaveSettings()
				}
				ui.Text(c, "ms before a card shows").TextColor(widgets.PaletteOf(c).Muted)
			})
		})
	}).Description("Cards open once the pointer rests on a name, then at once on the next. " + keymap.Hint("In the editor", keymap.ShowHover) + " shows the card of the name at the caret.")
}

// makeThemesFolder makes the folder of the user's themes, when it is
// not there yet, the user's alone as the rest of the config.
func (a *App) makeThemesFolder() (string, error) {
	dir := widgets.ThemesDir(a.st.Dir())
	return dir, os.MkdirAll(dir, 0o700)
}

// editorPage sets how the SQL editor runs statements and takes keys.
func (a *App) editorPage(c *ui.Context, open *bool) {
	ui.Field(c, "Statements end", func() {
		blank := !a.settings.SemicolonOnly
		if ui.Checkbox(c, &blank, "At a blank line, as well as at ;").Changed() {
			a.settings.SemicolonOnly = !blank
			a.SaveSettings()
		}
	}).Description("As in DBeaver: " + keymap.Hint("running a statement", keymap.Run) + " runs the one around the caret, up to the blank lines around it.")
	ui.Field(c, "On error in a script", func() {
		cont := 0
		if a.settings.ContinueOnError {
			cont = 1
		}
		if ui.Segmented(c, &cont, "Stop", "Continue").Changed() {
			a.settings.ContinueOnError = cont == 1
			a.SaveSettings()
		}
	})
	ui.Field(c, "Vim", func() {
		if ui.Checkbox(c, &a.settings.Vim, "Vim key bindings").Changed() {
			a.SaveSettings()
		}
	}).Description("Normal, insert and visual modes, motions, operators, text objects, . and :w.")
	ui.Field(c, "Shortcuts", func() {
		if ui.Button(c, "Customize Keyboard Shortcuts…").Clicked() {
			*open = false
			a.dialogSlots.keys = &keysEditor{open: true}
		}
	}).Description("Change the keys of the app's commands.")
}

// resultsPage sets how results read and tell they are done.
func (a *App) resultsPage(c *ui.Context) {
	page := float64(a.settings.PageSize)
	ui.Field(c, "Rows per page", func() {
		if ui.NumberInput(c, &page, 50, 10000, 50).Changed() {
			a.settings.PageSize = int(page)
			a.SaveSettings()
		}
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
func (a *App) notificationsPage(c *ui.Context) {
	ui.Field(c, "When long work ends", func() {
		a.alertSetting(c, &a.settings.NotifyLongWork, "When long work ends")
	}).Description("Statements, scripts, Redis commands, AI chat replies, exports, imports, backups and copies that end while DGopher is in the background.")
	if a.settings.NotifyLongWork.On() {
		ui.Field(c, "Long work takes", func() {
			a.numberSetting(c, &a.settings.NotifyAfter, 1, 3600, 5, "Seconds", "seconds or more")
		})
	}
	ui.Field(c, "When work is at risk", func() {
		a.alertSetting(c, &a.settings.NotifyAtRisk, "When work is at risk")
	}).Description("Right away, while DGopher is in the background: an idle transaction about to roll back, a dropped SSH tunnel, work lost after sleep. With either, the taskbar button flashes; on macOS the Dock icon bounces.")
}

// alertSetting chooses an alert from a menu.
func (a *App) alertSetting(c *ui.Context, setting *settings.Alert, label string) {
	chosen := alertChoices[len(alertChoices)-1].label // an alert this version does not know tells as both
	labels := make([]string, len(alertChoices))
	for i, ch := range alertChoices {
		labels[i] = ch.label
		if ch.alert == *setting {
			chosen = ch.label
		}
	}
	if ui.Select(c, &chosen, labels).Width(240).Label(label).Changed() {
		for _, ch := range alertChoices {
			if ch.label == chosen {
				*setting = ch.alert
			}
		}
		a.SaveSettings()
	}
}

// numberSetting sets a whole-number setting, with its unit after it.
func (a *App) numberSetting(c *ui.Context, setting *int, low, high, step float64, label, unit string) {
	value := float64(*setting)
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		if ui.NumberInput(c, &value, low, high, step).Label(label).Changed() {
			*setting = int(value)
			a.SaveSettings()
		}
		ui.Text(c, unit).TextColor(widgets.PaletteOf(c).Muted)
	})
}

// safetyPage sets what asks before it changes rows, and what values hide.
func (a *App) safetyPage(c *ui.Context) {
	ui.Field(c, "Large changes", func() {
		a.numberSetting(c, &a.settings.ChangeLimit, 0, 1_000_000, 100, "Rows a change makes without asking", "rows, 0 for no limit")
	}).Description("On staging and production in auto-commit, an UPDATE, DELETE, MERGE, REPLACE or upsert that changes more rows than this asks before it commits; until then it is held in a transaction.")
	ui.Field(c, "Large scans", func() {
		a.numberSetting(c, &a.settings.ScanLimit, 0, 1_000_000_000, 100_000, "Rows a scan reads without asking", "rows, 0 for no limit")
	}).Description("On production, each statement is explained before it runs, and one whose plan reads more rows of a table than this asks first. SQLite plans give no row estimates and are not checked.")
	ui.Field(c, "Sensitive values", func() {
		hide := !a.settings.ShowSensitive
		if ui.Checkbox(c, &hide, "Hide the values of columns that look sensitive").Changed() {
			a.settings.ShowSensitive = !hide
			a.SaveSettings()
		}
	}).Description("Passwords, tokens, keys and card numbers show as •••••• in the grids. Any column's values can be hidden or shown from its header's menu.")
	ui.Field(c, "Audit retention", func() {
		a.auditRetentionSetting(c)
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

func (a *App) auditRetentionSetting(c *ui.Context) {
	days := max(0, a.settings.AuditRetentionDays)
	if a.settingsDialog.auditRetentionDirty {
		days = a.settingsDialog.auditRetentionPending
	}
	labels := make([]string, 0, len(auditRetentionChoices)+1)
	chosen := ""
	for _, ch := range auditRetentionChoices {
		labels = append(labels, ch.label)
		if ch.days == days {
			chosen = ch.label
		}
	}
	if chosen == "" {
		chosen = fmt.Sprintf("%d days", days)
		if days == 1 {
			chosen = "1 day"
		}
		labels = append(labels, chosen)
	}
	if ui.Select(c, &chosen, labels).Width(240).Label("Audit retention").Changed() {
		next := days
		for _, ch := range auditRetentionChoices {
			if ch.label == chosen {
				next = ch.days
				break
			}
		}
		a.settingsDialog.auditRetentionPending = next
		a.settingsDialog.auditRetentionDirty = true
	}
}

// storagePage says where the app keeps what it keeps.
func (a *App) storagePage(c *ui.Context) {
	pal := widgets.PaletteOf(c)
	ui.Field(c, "Folder", func() {
		ui.Column(c).Gap(6).Children(func() {
			ui.Text(c, a.st.Dir()).Font(widgets.MonoFont).FontSize(widgets.TextSmall).Selectable()
			ui.Text(c, "App settings, the destinations you trusted, and SSH host keys. Everything else is in each project's folder: "+project.File+" and queries to share, and "+project.LocalDir+"/ (ignored by Git) for history, open files and the audit log.").FontSize(widgets.TextSmall).TextColor(pal.Muted)
			ui.Row(c).Children(func() {
				if ui.Button(c, "Show in Folder").Clicked() {
					mygo.Shell.OpenPath(a.st.Dir())
				}
			})
		})
	})
	keychain := "Passwords are kept in the system keychain."
	if !a.st.Secrets().Available() {
		keychain = "No system keychain is available: passwords are never saved, and asked on connect."
	}
	ui.Field(c, "Passwords", func() {
		ui.Text(c, keychain).FontSize(widgets.TextBody)
	})
}
