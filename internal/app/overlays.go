package app

import "github.com/egoist/mygo/ui"

// overlay is a dialog drawn over the window, which the app keeps in a
// field of its own while it is open, nil when closed.
type overlay interface {
	// draw builds the dialog, and reports whether it stays: a closed
	// dialog whose work still runs, as an import's, may stay.
	draw(a *App, c *ui.Context) (open bool)
	// onClose ends what the dialog leaves behind once it closes, as its
	// work or its open file.
	onClose(a *App)
}

// dialogSlots are the dialogs drawn over the window (drawOverlay), each
// nil when closed.
type dialogSlots struct {
	connForm *connForm
	// storageSheet is the storage credential sheet.
	storageSheet *storageSheet
	palette      *paletteState
	settings     *settingsDialog
	// extensions is the question before DuckDB extensions download
	// (askExtensions).
	extensions *extensionAsk
	// cloudOptIn asks to let a DuckDB file read cloud storage
	// (AskCloudAccess).
	cloudOptIn   *cloudOptIn
	history      *historyState
	importing    *importState
	sqlFile      *sqlFileRun
	snippetForm  *snippetForm
	newProject   *newProjectForm
	renaming     *renameForm
	schemaPicker *schemaPicker
	generating   *generateState
	// catalogQueries shows the catalog queries of a connection.
	catalogQueries *catalogView
	backup         *backupDialog
	copying        *copyDialog
	rowCompare     *rowCompareDialog
	filling        *fillDialog
	addingPanel    *addToDashboard
	savingModel    *saveModelForm
	newModel       *newModelForm
	// dbeaverImport is the dialog importing DBeaver's connections.
	dbeaverImport *dbeaverImport
	shortcuts     *shortcutsDialog
	whatsNew      *whatsNewDialog
	keys          *keysEditor
}

// drawOverlay draws the dialog in slot, if any, and once it closes ends
// it and empties the slot, unless drawing it put another dialog there.
func drawOverlay[T interface {
	comparable
	overlay
}](a *App, c *ui.Context, slot *T) {
	var none T
	o := *slot
	if o == none || o.draw(a, c) {
		return
	}
	o.onClose(a)
	if *slot == o {
		*slot = none
	}
}
