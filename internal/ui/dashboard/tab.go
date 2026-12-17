package dashboard

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/params"
	"dgopher/internal/project"
	"dgopher/internal/ui/chart"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo/ui"
)

// Host is what a dashboard needs of the app.
type Host interface {
	host.Base
	// ConnByID finds a connection by its ID in the app.
	ConnByID(id string) *connection.Conn
	// ProjectConns are the connections of a project, which its panels
	// may run on.
	ProjectConns(p *project.Project) []*connection.Conn
	// ConnectInline connects as Connect, for a view that shows a failure
	// itself: no alert says it again.
	ConnectInline(cn *connection.Conn, then func())
	// ConnectionReport is a failed connection's report, whose Retry
	// connects again.
	ConnectionReport(cn *connection.Conn) widgets.ErrorReport
}

const (
	panelHeight      = 300
	valuePanelHeight = 140
	// paramsFile keeps the values each user gave the parameters of the
	// project's dashboards, in the project's own state: a value may be
	// no one else's to see.
	paramsFile = "dashboard-parameters.json"
)

// Tab shows a dashboard: its panels in a grid, their parameters, and its
// refresh.
type Tab struct {
	h       Host
	Project *project.Project
	Path    string
	d       *Dashboard
	disk    []byte // the file as last read or written

	name       *ui.Signal[string]
	panels     []*panelState // as d.Panels
	layoutVer  *ui.Signal[uint64]
	whereVer   *ui.Signal[uint64]
	fields     []paramField // the parameters, as typed
	fieldsVer  *ui.Signal[uint64]
	values     map[string]params.Input
	editing    *ui.Signal[bool]
	dirty      bool // titles edited, saved as editing ends
	lastRun    *ui.Signal[time.Time]
	err        *ui.Signal[string]
	refresh    *ui.Signal[string] // the refresh's choice, as its select shows it
	refreshSec *ui.Signal[int]    // d.Refresh in seconds, for auto-refresh
	closed     bool
}

// panelState is a panel's result, and its settings as edited.
type panelState struct {
	key     string // the panel's UI key, which follows it as panels move
	src     *ui.Signal[*chart.Source]
	chart   chart.Chart
	shown   chart.Settings // the chart's settings as applied, or last saved
	err     *ui.Signal[string]
	running *ui.Signal[bool]
	cancel  context.CancelCauseFunc // its cause says what stopped the run
	at      time.Time
	took    time.Duration
	runs    int // counts the runs: an older one's result is dropped

	title   *ui.Signal[string] // as edited
	sql     *ui.Signal[string]
	sqlArea editor.CodeArea // edits sql
	sqlEl   ui.Element      // mounted SQL editor element
	view    *ui.Signal[string]
	editSQL *ui.Signal[bool]
	// connID and database are the connection, by its ID, and the
	// database the query being edited runs on: "" for its own. picked is
	// the connection the editor showed chosen last, nil as it opens:
	// another chosen connects.
	connID, database *ui.Signal[string]
	picked           *connection.Conn
	// isNew is set for a panel added whose query has not run yet: it is
	// not saved, and Cancel takes it away.
	isNew bool
}

type paramField struct {
	key   string
	value *ui.Signal[string]
	kind  *ui.Signal[string]
}

// Open opens a dashboard's file; its panels run once the tab shows, and
// their connections connect then, as an editor's do.
func Open(h Host, p *project.Project, path string) (*Tab, error) {
	d, disk, err := LoadFile(path)
	if err != nil {
		return nil, err
	}
	t := &Tab{
		h:          h,
		Project:    p,
		Path:       path,
		d:          d,
		disk:       disk,
		name:       ui.NewSignal(d.Name),
		layoutVer:  ui.NewSignal[uint64](0),
		whereVer:   ui.NewSignal[uint64](0),
		fieldsVer:  ui.NewSignal[uint64](0),
		editing:    ui.NewSignal(false),
		lastRun:    ui.NewSignal(time.Time{}),
		err:        ui.NewSignal(""),
		refresh:    ui.NewSignal(refreshLabel(d.Refresh)),
		refreshSec: ui.NewSignal(d.Refresh),
	}
	t.values = t.loadValues()
	t.syncPanels()
	t.syncFields()
	return t, nil
}

func (t *Tab) bumpLayout() { t.layoutVer.Set(t.layoutVer.Peek() + 1) }
func (t *Tab) bumpWhere()  { t.whereVer.Set(t.whereVer.Peek() + 1) }
func (t *Tab) bumpFields() { t.fieldsVer.Set(t.fieldsVer.Peek() + 1) }

func (t *Tab) panelOf(s *panelState) *Panel {
	if i := slices.Index(t.panels, s); i >= 0 {
		return &t.d.Panels[i]
	}
	return nil
}

func (t *Tab) Title() string { return t.name.Get() }

// Connection is none: a dashboard's panels are of any connection.
func (t *Tab) Connection() *connection.Conn { return nil }

// RowsHeld is the rows of the panels' results.
func (t *Tab) RowsHeld() int {
	t.layoutVer.Get()
	rows := 0
	for _, p := range t.panels {
		if src := p.src.Get(); src != nil {
			rows += len(src.Rows)
		}
	}
	return rows
}

func (t *Tab) Icon() *ui.SVG { return widgets.IconLayers }

// Places are where the panels run, each once, in the panels' order; a
// panel on a connection the project lacks runs nowhere.
func (t *Tab) Places() []connection.Place {
	t.layoutVer.Get()
	t.whereVer.Get()
	var out []connection.Place
	for _, p := range t.d.Panels {
		cn := t.conn(p)
		if cn == nil {
			continue
		}
		if pl := cn.PlaceOf(p.Database); !slices.Contains(out, pl) {
			out = append(out, pl)
		}
	}
	return out
}

func (t *Tab) CloseReason() string { return "" }

func (t *Tab) Close() {
	t.saveIfDirty()
	t.closed = true
	t.stop(errClosed)
}

// What stopped a panel's run, as the panel then says.
var (
	errClosed       = errors.New("the dashboard closed")
	errReload       = errors.New("reload")
	errQueryChanged = errors.New("query changed")
	errRemoved      = errors.New("panel removed")
)

// stop cancels the panels' runs, for why.
func (t *Tab) stop(why error) {
	for _, p := range t.panels {
		if p.cancel != nil {
			p.cancel(why)
		}
	}
}

// Reload reads the dashboard's file again, as after a panel was added to
// it elsewhere, or a pull changed it.
func (t *Tab) Reload() {
	d, disk, err := LoadFile(t.Path)
	if err != nil {
		t.err.Set(err.Error())
		return
	}
	t.stop(errReload)
	t.d, t.disk, t.panels, t.dirty = d, disk, nil, false
	t.name.Set(d.Name)
	t.err.Set("")
	t.refresh.Set(refreshLabel(d.Refresh))
	t.refreshSec.Set(d.Refresh)
	t.syncPanels()
	t.syncFields()
	t.bumpLayout()
	t.bumpWhere()
	t.refreshAll(true)
}

// syncPanels keeps a state for each panel, after panels came or went.
func (t *Tab) syncPanels() {
	for len(t.panels) < len(t.d.Panels) {
		s := &panelState{
			src:      ui.NewSignal[*chart.Source](nil),
			err:      ui.NewSignal(""),
			running:  ui.NewSignal(false),
			title:    ui.NewSignal(""),
			sql:      ui.NewSignal(""),
			view:     ui.NewSignal(""),
			editSQL:  ui.NewSignal(false),
			connID:   ui.NewSignal(""),
			database: ui.NewSignal(""),
		}
		s.key = fmt.Sprintf("panel-%p", s)
		t.panels = append(t.panels, s)
	}
	t.panels = t.panels[:len(t.d.Panels)]
	for i, p := range t.d.Panels {
		s := t.panels[i]
		s.title.Set(p.Title)
		s.sql.Set(p.SQL)
		s.view.Set(p.View)
	}
}

// keys are the parameters the panels' queries take, in order.
func (t *Tab) keys() []string {
	var out []string
	for _, p := range t.d.Panels {
		d := db.LexDialect(db.Postgres)
		if cn := t.conn(p); cn != nil {
			d = db.LexDialect(cn.Config.Engine)
		}
		for _, k := range params.Keys([]string{p.SQL}, d) {
			if !slices.Contains(out, k) {
				out = append(out, k)
			}
		}
	}
	return out
}

// syncFields keeps a field for each parameter, with its value as last
// applied.
func (t *Tab) syncFields() {
	var fields []paramField
	for _, k := range t.keys() {
		var f paramField
		if i := slices.IndexFunc(t.fields, func(f paramField) bool { return f.key == k }); i >= 0 {
			f = t.fields[i]
		} else {
			kind := t.values[k].Kind
			if !slices.Contains(params.Kinds, kind) {
				kind = params.Kinds[0]
			}
			f = paramField{
				key:   k,
				value: ui.NewSignal(t.values[k].Value),
				kind:  ui.NewSignal(kind),
			}
		}
		if !slices.Contains(params.Kinds, f.kind.Peek()) {
			f.kind.Set(params.Kinds[0])
		}
		fields = append(fields, f)
	}
	t.fields = fields
	t.bumpFields()
}

func (t *Tab) conn(p Panel) *connection.Conn { return t.h.ConnByID(t.Project.Prefix + p.Connection) }

// PanelsOn are the titles of the panels running on a place.
func (t *Tab) PanelsOn(pl connection.Place) []string {
	var out []string
	for _, p := range t.d.Panels {
		if cn := t.conn(p); cn != nil && cn.PlaceOf(p.Database) == pl {
			out = append(out, p.Title)
		}
	}
	return out
}

// HoldsConnection reports whether a panel's query runs on cn.
func (t *Tab) HoldsConnection(cn *connection.Conn) bool {
	for i, s := range t.panels {
		if s.running.Get() && t.conn(t.d.Panels[i]) == cn {
			return true
		}
	}
	return false
}

// valuesKey is the dashboard's in the user's state of its parameters.
func (t *Tab) valuesKey() string { return t.Project.StoredPath(t.Path) }

// loadValues reads the values the user last gave the parameters.
func (t *Tab) loadValues() map[string]params.Input {
	var all map[string]map[string]params.Input
	if t.Project.Local == nil || t.Project.Local.LoadJSON(paramsFile, &all) != nil {
		return map[string]params.Input{}
	}
	if v := all[t.valuesKey()]; v != nil {
		return v
	}
	return map[string]params.Input{}
}

// saveValues keeps the values given the parameters, the user's own.
func (t *Tab) saveValues() {
	if t.Project.Local == nil {
		return
	}
	var all map[string]map[string]params.Input
	if t.Project.Local.LoadJSON(paramsFile, &all) != nil || all == nil {
		all = map[string]map[string]params.Input{}
	}
	all[t.valuesKey()] = t.values
	if err := t.Project.Local.SaveJSON(paramsFile, all); err != nil {
		t.err.Set("Could not keep the parameters: " + err.Error())
	}
}

// save writes the dashboard's file, as its panels and settings now are,
// unless the file changed since it was read.
func (t *Tab) save() {
	disk, err := t.kept().Save(t.Path, t.disk)
	if err != nil {
		t.err.Set("Could not save the dashboard: " + err.Error())
		return
	}
	t.disk, t.dirty = disk, false
	t.err.Set("")
}

// Rename names the dashboard, its file moving to to, named after it, with
// what is not saved yet; the parameters' values follow it.
func (t *Tab) Rename(name, to string) error {
	was := t.d.Name
	t.d.Name = name
	disk, err := t.kept().Move(t.Path, to, t.disk)
	if disk == nil {
		t.d.Name = was
		return err
	}
	t.Path, t.disk, t.dirty = to, disk, false
	t.name.Set(name)
	t.saveValues()
	return err
}

// Moved follows the dashboard's file, moved to path, as into another
// folder: the values given its parameters go with it.
func (t *Tab) Moved(path string) {
	t.Path = path
	t.saveValues()
}

// kept is the dashboard as its file keeps it: without the panels added
// whose query has not run yet.
func (t *Tab) kept() *Dashboard {
	d := *t.d
	d.Panels = nil
	for i, p := range t.d.Panels {
		if !t.panels[i].isNew {
			d.Panels = append(d.Panels, p)
		}
	}
	return &d
}

// addPanel adds a panel and opens its query's editor, on the connection of
// the first panel, else the project's first SQL connection.
func (t *Tab) addPanel() {
	var cn *connection.Conn
	if len(t.d.Panels) > 0 {
		cn = t.conn(t.d.Panels[0])
	}
	if cn == nil {
		i := slices.IndexFunc(t.h.ProjectConns(t.Project), func(cn *connection.Conn) bool { return cn.Config.Engine.IsSQL() })
		if i < 0 {
			t.h.ShowError("No connection to run on", "Add a SQL connection to "+t.Project.Name+" first.")
			return
		}
		cn = t.h.ProjectConns(t.Project)[i]
	}
	t.d.Panels = append(t.d.Panels, Panel{Title: "New panel", Connection: strings.TrimPrefix(cn.Config.ID, t.Project.Prefix), View: ViewTable, Width: 2})
	t.syncPanels()
	s := t.panels[len(t.panels)-1]
	s.isNew = true
	s.editSQL.Set(true)
	s.connID.Set(cn.Config.ID)
	s.database.Set("")
	t.editing.Set(true)
	t.bumpLayout()
}

// dropNew takes away a panel added whose query never ran.
func (t *Tab) dropNew(s *panelState) {
	if i := slices.Index(t.panels, s); i >= 0 {
		if s.cancel != nil {
			s.cancel(errRemoved)
			s.cancel = nil
		}
		t.d.Panels = slices.Delete(t.d.Panels, i, i+1)
		t.panels = slices.Delete(t.panels, i, i+1)
		t.bumpLayout()
	}
}

// swap moves a panel by one place, earlier or later.
func (t *Tab) swap(s *panelState, by int) {
	i := slices.Index(t.panels, s)
	j := i + by
	if i < 0 || j < 0 || j >= len(t.panels) {
		return
	}
	t.d.Panels[i], t.d.Panels[j] = t.d.Panels[j], t.d.Panels[i]
	t.panels[i], t.panels[j] = t.panels[j], t.panels[i]
	t.bumpLayout()
	t.save()
}

// remove removes a panel, which the toast's Undo puts back.
func (t *Tab) remove(s *panelState) {
	i := slices.Index(t.panels, s)
	if i < 0 {
		return
	}
	if s.cancel != nil {
		s.cancel(errRemoved)
		s.cancel = nil
	}
	removed := t.d.Panels[i]
	t.d.Panels = slices.Delete(t.d.Panels, i, i+1)
	t.panels = slices.Delete(t.panels, i, i+1)
	t.bumpLayout()
	t.save()
	t.syncFields()
	t.h.Toast("Removed "+removed.Title, "Undo", func() {
		if t.closed {
			return
		}
		at := min(i, len(t.d.Panels))
		t.d.Panels = slices.Insert(t.d.Panels, at, removed)
		t.panels = slices.Insert(t.panels, at, s)
		t.bumpLayout()
		t.save()
		t.syncFields()
	})
}

func (t *Tab) saveIfDirty() {
	if t.dirty {
		t.save()
	}
}

// SaveEdits writes the titles edited and not saved yet, as closing the
// tab does, and reports whether none is left unsaved.
func (t *Tab) SaveEdits() bool {
	t.saveIfDirty()
	return !t.dirty
}
