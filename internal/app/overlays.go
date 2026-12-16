package app

import (
	"dgopher/internal/ui/querybuilder"

	"github.com/egoist/mygo/ui"
)

// overlay is a dialog mounted over the focused window while its slot holds
// it, nil when closed.
type overlay interface {
	// view mounts the dialog's retained view and returns the signal keeping
	// it open (true while open, false once closed).
	view(a *App) *ui.Signal[bool]
	// onClose ends what the dialog leaves behind once it closes, as its
	// work or its open file.
	onClose(a *App)
}

// overlayKeeper is an overlay that stays alive in its slot while keepAlive
// returns true, even after its open signal turns false (for example, while
// background work finishes).
type overlayKeeper interface {
	keepAlive() bool
}

// overlaySlot holds a dialog pointer (or comparable handle) in a lazily
// initialized reactive signal.
type overlaySlot[T comparable] struct {
	sig *ui.Signal[T]
}

func (s *overlaySlot[T]) ensure() *ui.Signal[T] {
	if s.sig == nil {
		var zero T
		s.sig = ui.NewSignal(zero)
	}
	return s.sig
}

func (s *overlaySlot[T]) Get() T  { return s.ensure().Get() }
func (s *overlaySlot[T]) Peek() T { return s.ensure().Peek() }
func (s *overlaySlot[T]) Set(v T) { s.ensure().Set(v) }
func (s *overlaySlot[T]) Clear() {
	var zero T
	s.ensure().Set(zero)
}

// dialogSlots are the dialogs mounted over the focused window (mountOverlay),
// each empty when closed.
type dialogSlots struct {
	connForm overlaySlot[*connForm]
	// storageSheet is the storage credential sheet.
	storageSheet overlaySlot[*storageSheet]
	palette      overlaySlot[*paletteState]
	settings     overlaySlot[*settingsDialog]
	// extensions is the question before DuckDB extensions download
	// (askExtensions).
	extensions overlaySlot[*extensionAsk]
	// cloudOptIn asks to let a DuckDB file read cloud storage
	// (AskCloudAccess).
	cloudOptIn   overlaySlot[*cloudOptIn]
	history      overlaySlot[*historyState]
	importing    overlaySlot[*importState]
	sqlFile      overlaySlot[*sqlFileRun]
	snippetForm  overlaySlot[*snippetForm]
	newProject   overlaySlot[*newProjectForm]
	renaming     overlaySlot[*renameForm]
	schemaPicker overlaySlot[*schemaPicker]
	generating   overlaySlot[*generateState]
	// catalogQueries shows the catalog queries of a connection.
	catalogQueries overlaySlot[*catalogView]
	backup         overlaySlot[*backupDialog]
	copying        overlaySlot[*copyDialog]
	rowCompare     overlaySlot[*rowCompareDialog]
	filling        overlaySlot[*fillDialog]
	addingPanel    overlaySlot[*addToDashboard]
	savingModel    overlaySlot[*saveModelForm]
	newModel       overlaySlot[*newModelForm]
	// dbeaverImport is the dialog importing DBeaver's connections.
	dbeaverImport overlaySlot[*dbeaverImport]
	shortcuts     overlaySlot[*shortcutsDialog]
	whatsNew      overlaySlot[*whatsNewDialog]
	keys          overlaySlot[*keysEditor]
}

// mountOverlay mounts the dialog in slot via ui.DynamicOn and watches its
// open signal; once closed (and no longer kept alive), it runs onClose and
// clears slot unless another dialog replaced it.
func mountOverlay[T interface {
	comparable
	overlay
}](a *App, slot *overlaySlot[T]) {
	var none T
	ui.DynamicOn(slot.Get, func(o T) {
		if o == none {
			return
		}
		open := o.view(a)
		if open == nil {
			return
		}
		keeper, hasKeeper := any(o).(overlayKeeper)
		alive := func() bool {
			if open.Get() {
				return true
			}
			if hasKeeper {
				return keeper.keepAlive()
			}
			return false
		}
		ui.Watch(alive, func(on, _ bool) {
			if on {
				return
			}
			// Re-check untracked in case DismissGuard refused dismissal on the same turn.
			if open.Peek() {
				return
			}
			if hasKeeper && ui.Untrack(keeper.keepAlive) {
				return
			}
			if slot.Peek() == o {
				o.onClose(a)
				if slot.Peek() == o {
					slot.Clear()
				}
			}
		})
	})
}

// mountQueryBuilder mounts the visual query builder dialog when open.
func mountQueryBuilder(a *App) {
	ui.DynamicOn(a.queryBuilder.Get, func(b *querybuilder.Dialog) {
		if b == nil {
			return
		}
		b.View(a)
		open := b.OpenSignal()
		ui.Watch(open.Get, func(on, _ bool) {
			if !on && a.queryBuilder.Peek() == b {
				a.queryBuilder.Clear()
			}
		})
	})
}
