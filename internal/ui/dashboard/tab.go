package dashboard

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/params"
	"dgopher/internal/project"
	"dgopher/internal/safety"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo/ui"
)

// Host is what a dashboard needs of the app.
type Host interface {
	connection.Runner
	// ConnByID finds a connection by its ID in the app.
	ConnByID(id string) *connection.Conn
	// ProjectConns are the connections of a project, which its panels
	// may run on.
	ProjectConns(p *project.Project) []*connection.Conn
	Connect(cn *connection.Conn, then func())
	// ConnectInline connects as Connect, for a view that shows a failure
	// itself: no alert says it again.
	ConnectInline(cn *connection.Conn, then func())
	ShowError(title, message string)
	// ShowReport shows an error with its hint and actions.
	ShowReport(r widgets.ErrorReport)
	// ConnectionReport is a failed connection's report, whose Retry
	// connects again.
	ConnectionReport(cn *connection.Conn) widgets.ErrorReport
	Toast(text, action string, run func())
	RecordTyped(cfg db.Config, t audit.TypedRun)
	NewQueryTab(cn *connection.Conn, database, text string)
	// KeysTo reports whether a tab takes the shortcuts pressed.
	KeysTo(t widgets.Tab) bool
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

	panels  []*panelState // as d.Panels
	fields  []paramField  // the parameters, as typed
	values  map[string]params.Input
	editing bool
	dirty   bool // titles edited, saved as editing ends
	lastRun time.Time
	err     string
	refresh string // the refresh's choice, as its select shows it
	closed  bool
	// later are the changes of the list of panels asked while it was
	// drawn, made once it is.
	later []func()
}

// panelState is a panel's result, and its settings as edited.
type panelState struct {
	key     string // the panel's UI key, which follows it as panels move
	src     *dataview.Source
	chart   dataview.Chart
	applied bool                   // the panel's chart settings were applied to src
	shown   dataview.ChartSettings // the chart's settings as applied, or last saved
	err     string
	running bool
	cancel  context.CancelCauseFunc // its cause says what stopped the run
	at      time.Time
	took    time.Duration
	runs    int // counts the runs: an older one's result is dropped
	list    ui.ListState

	title   string // as edited
	sql     string
	sqlArea editor.CodeArea // edits sql
	view    string
	editSQL bool
	// connID and database are the connection, by its ID, and the
	// database the query being edited runs on: "" for its own. picked is
	// the connection the editor showed chosen last, nil as it opens:
	// another chosen connects.
	connID, database string
	picked           *connection.Conn
	// isNew is set for a panel added whose query has not run yet: it is
	// not saved, and Cancel takes it away.
	isNew bool
}

type paramField struct {
	key, value, kind string
}

// Open opens a dashboard's file; its panels run once the tab shows, and
// their connections connect then, as an editor's do.
func Open(h Host, p *project.Project, path string) (*Tab, error) {
	d, disk, err := LoadFile(path)
	if err != nil {
		return nil, err
	}
	t := &Tab{h: h, Project: p, Path: path, d: d, disk: disk, refresh: refreshLabel(d.Refresh)}
	t.values = t.loadValues()
	t.syncPanels()
	t.syncFields()
	return t, nil
}

func (t *Tab) Title() string { return t.d.Name }

// Connection is none: a dashboard's panels are of any connection.
func (t *Tab) Connection() *connection.Conn { return nil }

// RowsHeld is the rows of the panels' results.
func (t *Tab) RowsHeld() int {
	rows := 0
	for _, p := range t.panels {
		if p.src != nil {
			rows += len(p.src.Rows)
		}
	}
	return rows
}

func (t *Tab) Icon() *ui.SVG { return widgets.IconLayers }

// Places are where the panels run, each once, in the panels' order; a
// panel on a connection the project lacks runs nowhere.
func (t *Tab) Places() []connection.Place {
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
		t.err = err.Error()
		return
	}
	t.stop(errReload)
	t.d, t.disk, t.panels, t.err, t.dirty = d, disk, nil, "", false
	t.refresh = refreshLabel(d.Refresh)
	t.syncPanels()
	t.syncFields()
	t.refreshAll(true)
}

// syncPanels keeps a state for each panel, after panels came or went.
func (t *Tab) syncPanels() {
	for len(t.panels) < len(t.d.Panels) {
		s := &panelState{}
		s.key = fmt.Sprintf("panel-%p", s)
		t.panels = append(t.panels, s)
	}
	t.panels = t.panels[:len(t.d.Panels)]
	for i, p := range t.d.Panels {
		s := t.panels[i]
		s.title, s.sql, s.view = p.Title, p.SQL, p.View
	}
}

// keys are the parameters the panels' queries take, in order.
func (t *Tab) keys() []string {
	var out []string
	for _, p := range t.d.Panels {
		d := safety.Dialect(db.Postgres)
		if cn := t.conn(p); cn != nil {
			d = safety.Dialect(cn.Config.Engine)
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
		f := paramField{key: k, value: t.values[k].Value, kind: t.values[k].Kind}
		if i := slices.IndexFunc(t.fields, func(f paramField) bool { return f.key == k }); i >= 0 {
			f = t.fields[i]
		}
		if !slices.Contains(params.Kinds, f.kind) {
			f.kind = params.Kinds[0]
		}
		fields = append(fields, f)
	}
	t.fields = fields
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
		if s.running && t.conn(t.d.Panels[i]) == cn {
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
		t.err = "Could not keep the parameters: " + err.Error()
	}
}

// save writes the dashboard's file, as its panels and settings now are,
// unless the file changed since it was read.
func (t *Tab) save() {
	disk, err := t.kept().Save(t.Path, t.disk)
	if err != nil {
		t.err = "Could not save the dashboard: " + err.Error()
		return
	}
	t.disk, t.err, t.dirty = disk, "", false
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
	s.isNew, s.editSQL, s.connID, s.database = true, true, cn.Config.ID, ""
	t.editing = true
}

// dropNew takes away a panel added whose query never ran.
func (t *Tab) dropNew(s *panelState) {
	if i := slices.Index(t.panels, s); i >= 0 {
		t.d.Panels = slices.Delete(t.d.Panels, i, i+1)
		t.panels = slices.Delete(t.panels, i, i+1)
	}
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
