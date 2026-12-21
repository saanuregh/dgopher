// Package settings holds the user's app-wide preferences, kept in the
// app's config directory.
package settings

import (
	"path/filepath"
	"slices"

	"dgopher/internal/db"
)

// RegionLocale is the locale of the user's regional formats, which the
// app sets from the system's; "" leaves the regional formats off.
var RegionLocale string

// Settings are the user's preferences.
type Settings struct {
	Theme      string  `json:"theme"` // system, light or dark
	EditorFont float32 `json:"editorFontSize"`
	// EditorFontFamily and UIFontFamily are the families of the editor's
	// and the grids' text, and of the rest; "" for the system's.
	EditorFontFamily string `json:"editorFontFamily,omitempty"`
	UIFontFamily     string `json:"uiFontFamily,omitempty"`
	PageSize         int    `json:"pageSize"`
	// Vim edits SQL with Vim's keys.
	Vim bool `json:"vim,omitempty"`
	// NoStickyScroll stops the lines that open the parentheses around the
	// top of a code editor (subqueries, CREATE TABLE (, JSON objects) from
	// staying pinned there.
	NoStickyScroll bool `json:"noStickyScroll,omitempty"`
	// SemicolonOnly ends statements at ';' only; by default a blank line
	// ends one too, as in DBeaver.
	SemicolonOnly bool `json:"semicolonOnly,omitempty"`
	// ChangeLimit is how many rows an UPDATE, a DELETE, a MERGE, a REPLACE
	// or an upsert run in auto-commit on staging or production may change
	// before it asks to commit; 0 for no limit. Kept even at 0, which the default
	// would otherwise replace.
	ChangeLimit int `json:"changeLimit"`
	// ScanLimit is how many rows a scan of a table in a statement's plan
	// may read on production before the statement asks to run; 0 for no
	// limit, kept as ChangeLimit's 0 is.
	ScanLimit int `json:"scanLimit"`
	// ContinueOnError runs a script's next statements after one fails.
	ContinueOnError bool `json:"continueOnError,omitempty"`
	// GridFont is the size of the grids' text; 0 for the default.
	GridFont float32 `json:"gridFont,omitempty"`
	// ViewFormat is how the grids show values.
	ViewFormat ViewFormat `json:"viewFormat,omitzero"`
	// NotifyLongWork is how long work that ends while the app is in the
	// background tells of it, and NotifyAtRisk how work at risk does, as an
	// idle transaction about to roll back; "" reads as AlertBoth.
	NotifyLongWork Alert `json:"notifyLongWork,omitempty"`
	NotifyAtRisk   Alert `json:"notifyAtRisk,omitempty"`
	// NotifyAfter is how many seconds work takes to count as long, at
	// least 1. An older DGopher saved 0 for never, which the app reads as
	// NotifyLongWork off.
	NotifyAfter int `json:"notifyAfterSeconds"`
	// ShowSensitive shows the values of columns that look sensitive, as
	// passwords and tokens, which the grids otherwise hide.
	ShowSensitive bool `json:"showSensitiveValues,omitempty"`
	// AuditRetentionDays removes audit log entries older than this many
	// days; 0 keeps compressed archives forever.
	AuditRetentionDays int `json:"auditRetentionDays,omitempty"`
	// HoverCards are how the cards about what the pointer rests on show.
	HoverCards HoverCardPrefs `json:"hoverCards,omitzero"`
	// Export keeps the export dialog's choices.
	Export ExportPrefs `json:"export,omitzero"`
	// AdvancedCopy is the last choice of the Advanced Copy dialog.
	AdvancedCopy CopyOptions `json:"advancedCopy,omitzero"`
	// Projects are the project folders in the sidebar, in its order.
	Projects []string `json:"projects,omitempty"`
	// TourDone is set once the user took the guided tour, or ended it,
	// which the start page then stops offering.
	TourDone bool `json:"tourDone,omitempty"`
	// LastSeenVersion is the version of DGopher that last started, whose
	// release notes a newer one shows once.
	LastSeenVersion string `json:"lastSeenVersion,omitempty"`
	// Keys are the keys an older DGopher kept here, by command, as
	// "Cmd+Shift+F": the first run moves them to keymap.json
	// (internal/keymap), and they go from here.
	Keys map[string][]string `json:"keys,omitempty"`
	// ChatProvider is the agent a new AI chat talks to, as named in
	// internal/ui/chat: "claude", "codex" or "pi".
	ChatProvider string `json:"chatProvider,omitempty"`
	// ChatModels and ChatEfforts are the model and reasoning effort an
	// AI chat uses, by agent; none for the agent's default.
	ChatModels  map[string]string `json:"chatModels,omitempty"`
	ChatEfforts map[string]string `json:"chatEfforts,omitempty"`
	// TrustedShared holds the connections the user agreed to connect
	// to, by where they go and how they get the password
	// (trust.Fingerprint). It is kept here, not in a project, for a
	// repository not to trust its own servers.
	TrustedShared []string `json:"trustedShared,omitempty"`
	// TrustedDetails are the shared connections as the user last agreed
	// to them, by project folder and connection ID, joined by "\x00": a
	// later prompt marks what changed since, and a pull that lowers the
	// care taken with one asks again.
	TrustedDetails map[string]TrustedDetail `json:"trustedDetails,omitempty"`
	// CloudAccessFiles are the DuckDB files, by absolute path, the user
	// allowed to read cloud storage and load the project's storage
	// credentials. Kept here, as TrustedShared is, for a shared file not
	// to allow itself.
	CloudAccessFiles []string `json:"cloudAccessFiles,omitempty"`
}

// CloudAccessPath is the form CloudAccessFiles keeps a DuckDB file's path
// in: absolute and clean, ~ expanded as the open does. Two paths of one
// file, written differently, have the same.
func CloudAccessPath(path string) string {
	path = db.ExpandPath(path)
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return filepath.Clean(path)
}

// CloudAccessAllowed says whether the user allowed the DuckDB file at
// path to read cloud storage.
func (s Settings) CloudAccessAllowed(path string) bool {
	return slices.Contains(s.CloudAccessFiles, CloudAccessPath(path))
}

// AllowCloudAccess lets the DuckDB file at path read cloud storage, and
// says whether that changed the settings.
func (s *Settings) AllowCloudAccess(path string) bool {
	path = CloudAccessPath(path)
	if slices.Contains(s.CloudAccessFiles, path) {
		return false
	}
	s.CloudAccessFiles = append(s.CloudAccessFiles, path)
	return true
}

// RemoveCloudAccess takes back AllowCloudAccess, and says whether that
// changed the settings.
func (s *Settings) RemoveCloudAccess(path string) bool {
	i := slices.Index(s.CloudAccessFiles, CloudAccessPath(path))
	if i < 0 {
		return false
	}
	s.CloudAccessFiles = slices.Delete(s.CloudAccessFiles, i, i+1)
	return true
}

// HoverCardPrefs are the user's choices of hover cards: none, how long
// the pointer rests first, and the surfaces without them.
type HoverCardPrefs struct {
	Off bool `json:"off,omitempty"`
	// DelayMs is the rest in milliseconds, 0 for the default.
	DelayMs int `json:"delayMs,omitempty"`
	// Hidden are the surfaces without cards: editor, sidebar, grid,
	// diagram.
	Hidden []string `json:"hidden,omitempty"`
}

// TrustedDetail is a shared connection as the user agreed to it: the
// "Label: value" rows of where its secrets go and how safely, none a
// secret, and how carefully the app treats it.
type TrustedDetail struct {
	Rows         []string       `json:"rows"`
	Env          db.Environment `json:"environment"`
	ReadOnly     bool           `json:"readOnly,omitempty"`
	ManualCommit bool           `json:"manualCommit,omitempty"`
	NoRowsToChat bool           `json:"noRowsToChat,omitempty"`
}

// Alert is how the app tells of an event while it is in the background.
// Every alert but AlertOff also flashes the window's taskbar button.
type Alert string

const (
	AlertOff          Alert = "off"
	AlertNotification Alert = "notification"
	AlertSound        Alert = "sound"
	AlertBoth         Alert = "both"
)

// On reports whether the alert tells at all.
func (a Alert) On() bool { return a != AlertOff }

// Desktop reports whether the alert shows a system notification; an alert
// this version does not know shows one, as AlertBoth.
func (a Alert) Desktop() bool { return a != AlertOff && a != AlertSound }

// Sound reports whether the alert plays the system's alert sound.
func (a Alert) Sound() bool { return a != AlertOff && a != AlertNotification }

// Default returns the settings of a first run.
func Default() Settings {
	return Settings{Theme: "system", EditorFont: 13, PageSize: 500, NotifyLongWork: AlertBoth, NotifyAtRisk: AlertBoth, NotifyAfter: 10, ChangeLimit: 1000, ScanLimit: 1_000_000}
}

// ExportPrefs are the export choices the app keeps from one export to
// the next.
type ExportPrefs struct {
	Format     string `json:"format,omitempty"`
	Folder     string `json:"folder,omitempty"`
	Pattern    string `json:"pattern,omitempty"`
	OpenFolder bool   `json:"openFolder,omitempty"`
	// RowLimit is the most rows an export reads by running its statement
	// again, 0 for DefaultExportRowLimit; Unlimited reads every row.
	RowLimit  int  `json:"rowLimit,omitempty"`
	Unlimited bool `json:"unlimited,omitempty"`
	// FormulaGuard prefixes ' to CSV and TSV text a spreadsheet would read
	// as a formula.
	FormulaGuard bool `json:"formulaGuard,omitempty"`
}

// DefaultExportRowLimit is the most rows an export reads by running its
// statement again, until the user chooses another limit: enough for any
// spreadsheet, and short of a table that would take the server's
// evening.
const DefaultExportRowLimit = 1_000_000

// Limit is the most rows an export reads by running its statement
// again, 0 for no limit.
func (p ExportPrefs) Limit() int {
	switch {
	case p.Unlimited:
		return 0
	case p.RowLimit > 0:
		return p.RowLimit
	}
	return DefaultExportRowLimit
}

// CopyOptions say how Advanced Copy writes the chosen rows.
type CopyOptions struct {
	Delimiter  rune `json:"delimiter"`
	Header     bool `json:"header"`
	RowNumbers bool `json:"rowNumbers"`
	QuoteAll   bool `json:"quoteAll"`
	// NullText is what a NULL is written as.
	NullText string `json:"nullText"`
}

// The sizes the editor's and the grids' text may be set to, in Settings.
const (
	MinFontSize   = 9
	MaxEditorFont = 24
	MaxGridFont   = 22
)

// GridFontSize is the size of the grids' text: until one is set, that of
// what is read in the rest of the window.
func (s Settings) GridFontSize() float32 {
	if s.GridFont <= 0 {
		return 13
	}
	return s.GridFont
}
