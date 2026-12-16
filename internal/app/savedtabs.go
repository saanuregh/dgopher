package app

import (
	"encoding/json"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/redact"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/er"
	"dgopher/internal/ui/mongo"
	"dgopher/internal/ui/redis"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The kinds of a connection's tabs a workspace keeps.
const (
	savedTable    = "table"
	savedDiagram  = "diagram"
	savedKeys     = "keys"
	savedActivity = "activity"
	savedUsers    = "users"
	savedSearch   = "search"
	// A MongoDB collection's documents, and a console on a database.
	savedCollection = "collection"
	savedConsole    = "console"
)

// savedTab is a tab of a connection kept from one run to the next: what
// it showed and, for a table, how it showed its rows. Every field is
// comparable, for same.
type savedTab struct {
	Kind string `json:"kind"`
	// Connection is the connection's ID; in workspace.json, without the
	// project's prefix.
	Connection string `json:"connection"`
	Database   string `json:"database,omitempty"`
	Schema     string `json:"schema,omitempty"`
	// Name, ObjectKind and Page are a table's.
	Name       string `json:"name,omitempty"`
	ObjectKind string `json:"objectKind,omitempty"`
	Page       int    `json:"page,omitempty"`
	Pinned     bool   `json:"pinned,omitempty"`
	// Filter, Sort, Row and Column are a table's rows as shown
	// (dataview.TableState), Sort as the JSON of its []dataview.SortKey.
	Filter string `json:"filter,omitempty"`
	Sort   string `json:"sort,omitempty"`
	Row    int    `json:"row,omitempty"`
	Column string `json:"column,omitempty"`
}

// savedTabOf is what keeps t, false for a tab that is not a connection's.
func savedTabOf(t widgets.Tab) (savedTab, bool) {
	switch t := t.(type) {
	case *waitingTab:
		s := t.saved
		s.Connection = t.conn.Config.ID // as it is now, after a change of ID
		return s, true
	case *dataview.TableTab:
		st := t.State()
		// workspace.json is plain text: a filter that holds a secret, or
		// may hold a hidden value, is left out.
		if redact.Secrets(st.Filter) != st.Filter || t.FilterNamesMasked(st.Filter) {
			st.Filter = ""
		}
		s := savedTab{Kind: savedTable, Connection: t.Conn.Config.ID, Database: t.Database, Schema: t.Object.Schema,
			Name: t.Object.Name, ObjectKind: string(t.Object.Kind), Page: t.Page.Peek(), Filter: st.Filter, Row: st.Row, Column: st.Column}
		if len(st.Sort) > 0 {
			sort, _ := json.Marshal(st.Sort) // of strings and bools: cannot fail
			s.Sort = string(sort)
		}
		return s, true
	case *er.Tab:
		database, schema := t.Where()
		return savedTab{Kind: savedDiagram, Connection: t.Connection().Config.ID, Database: database, Schema: schema}, true
	case *redis.Tab:
		return savedTab{Kind: savedKeys, Connection: t.Connection().Config.ID}, true
	case *mongo.CollectionTab:
		return savedTab{Kind: savedCollection, Connection: t.Connection().Config.ID, Database: t.Database, Name: t.Collection, Filter: keptMongoFilter(t.Filter())}, true
	case *mongo.ConsoleTab:
		return savedTab{Kind: savedConsole, Connection: t.Connection().Config.ID, Database: t.Database}, true
	case *activityTab:
		return savedTab{Kind: savedActivity, Connection: t.conn.Config.ID}, true
	case *usersTab:
		return savedTab{Kind: savedUsers, Connection: t.conn.Config.ID}, true
	case *searchTab:
		return savedTab{Kind: savedSearch, Connection: t.conn.Config.ID, Database: t.database}, true
	}
	return savedTab{}, false
}

// keptMongoFilter is a collection's filter as workspace.json keeps it:
// as a table's, "" when it holds a secret.
func keptMongoFilter(filter string) string {
	if redact.Secrets(redact.Mongo(filter)) != filter {
		return ""
	}
	return filter
}

// same reports whether two saved tabs show the same thing, as the openers
// tell: whatever their page, pin, the kind of table or how it shows its
// rows.
func (s savedTab) same(o savedTab) bool {
	return s.what() == o.what()
}

// what is s without how it shows what it shows.
func (s savedTab) what() savedTab {
	s.Page, s.Pinned, s.ObjectKind = 0, false, ""
	s.Filter, s.Sort, s.Row, s.Column = "", "", 0, ""
	return s
}

// tableState is how s shows its table's rows; a sort that does not read
// is left out.
func (s savedTab) tableState() dataview.TableState {
	st := dataview.TableState{Filter: s.Filter, Row: s.Row, Column: s.Column}
	if s.Sort != "" {
		if err := json.Unmarshal([]byte(s.Sort), &st.Sort); err != nil {
			st.Sort = nil
		}
	}
	return st
}

// savedKind is what a kind of connection tab is: where it exists, how it
// opens, and how its waiting tab names and shows it.
type savedKind struct {
	on    func(db.Engine) bool
	open  func(a *App, cn *connection.Conn, s savedTab)
	icon  *ui.SVG
	title func(conn string, s savedTab) string
	// what names what the tab shows, as its waiting tab says.
	what func(s savedTab) string
}

var savedKinds = map[string]savedKind{
	savedTable: {
		on: db.Engine.IsSQL,
		open: func(a *App, cn *connection.Conn, s savedTab) {
			a.openTableWith(cn, s)
		},
		icon:  widgets.IconTable,
		title: func(_ string, s savedTab) string { return s.Name },
		what: func(s savedTab) string {
			if s.Schema != "" {
				return s.Schema + "." + s.Name
			}
			return s.Name
		},
	},
	savedDiagram: {
		on:    db.Engine.IsSQL,
		open:  func(a *App, cn *connection.Conn, s savedTab) { er.Open(a, cn, s.Database, s.Schema) },
		icon:  widgets.IconSchema,
		title: func(_ string, s savedTab) string { return s.Schema + " · ER diagram" },
		what:  func(s savedTab) string { return "The ER diagram of " + s.Schema },
	},
	savedKeys: {
		on:    func(e db.Engine) bool { return e.IsKeyValue() },
		open:  func(a *App, cn *connection.Conn, _ savedTab) { a.openRedis(cn) },
		icon:  widgets.IconKey,
		title: func(conn string, _ savedTab) string { return conn + " · keys" },
		what:  func(savedTab) string { return "The keys" },
	},
	savedCollection: {
		on: db.Engine.IsDocument,
		open: func(a *App, cn *connection.Conn, s savedTab) {
			a.openMongoCollectionWith(cn, s.Database, s.Name, s.Filter)
		},
		icon:  widgets.IconTable,
		title: func(_ string, s savedTab) string { return s.Database + "." + s.Name },
		what:  func(s savedTab) string { return "The documents of " + s.Database + "." + s.Name },
	},
	savedConsole: {
		on:    db.Engine.IsDocument,
		open:  func(a *App, cn *connection.Conn, s savedTab) { a.openMongoConsole(cn, s.Database) },
		icon:  widgets.IconTerminal,
		title: func(conn string, _ savedTab) string { return conn + " · console" },
		what:  func(s savedTab) string { return "A console on " + s.Database },
	},
	savedActivity: {
		on:    func(e db.Engine) bool { return len(e.ActivityPages()) > 0 },
		open:  func(a *App, cn *connection.Conn, _ savedTab) { a.openActivity(cn) },
		icon:  widgets.IconClock,
		title: func(conn string, _ savedTab) string { return conn + " · activity" },
		what:  func(savedTab) string { return "The server's activity" },
	},
	savedUsers: {
		on:    usersSupported,
		open:  func(a *App, cn *connection.Conn, _ savedTab) { a.openUsers(cn) },
		icon:  widgets.IconUsers,
		title: func(conn string, _ savedTab) string { return conn + " · users" },
		what:  func(savedTab) string { return "The users" },
	},
	savedSearch: {
		on:   db.Engine.IsSQL,
		open: func(a *App, cn *connection.Conn, s savedTab) { a.openSearch(cn, s.Database) },
		icon: widgets.IconCode,
		title: func(conn string, s savedTab) string {
			if s.Database != "" {
				return conn + " · " + s.Database + " · search"
			}
			return conn + " · search"
		},
		what: func(savedTab) string { return "Search" },
	},
}

// availableOn reports whether cn's engine has the tab s.
func (s savedTab) availableOn(cn *connection.Conn) bool {
	k, ok := savedKinds[s.Kind]
	return ok && k.on(cn.Config.Engine)
}

// openSaved opens s on cn as the sidebar would; false when cn's engine
// lacks it.
func (a *App) openSaved(cn *connection.Conn, s savedTab) bool {
	if !s.availableOn(cn) {
		return false
	}
	savedKinds[s.Kind].open(a, cn, s)
	return true
}

// holds reports whether a window holds t.
func (a *App) holds(t widgets.Tab) bool {
	for _, o := range a.everyTab() {
		if o == t {
			return true
		}
	}
	return false
}

// waitingTab stands in for a connection's tab restored from the last run,
// until its connection opens: then the tab itself takes its place. It
// connects as the restored editors do, on its own only when the
// connection is set to auto-connect.
type waitingTab struct {
	a     *App
	conn  *connection.Conn
	saved savedTab
	// opening is set once the tab itself is on its way.
	opening *ui.Signal[bool]
	// unavailable is set when the connection, changed since, no longer
	// has such a tab.
	unavailable *ui.Signal[bool]
}

func (t *waitingTab) init() {
	if t.opening == nil {
		t.opening = ui.NewSignal(false)
		t.unavailable = ui.NewSignal(false)
	}
}

func (t *waitingTab) Title() string {
	return savedKinds[t.saved.Kind].title(t.conn.Config.Name, t.saved)
}

func (t *waitingTab) Icon() *ui.SVG { return savedKinds[t.saved.Kind].icon }

func (t *waitingTab) Connection() *connection.Conn { return t.conn }

func (t *waitingTab) Places() []connection.Place {
	return []connection.Place{t.conn.PlaceOf(t.saved.Database)}
}

// HoldsConnection is false: it has nothing open on its connection.
func (t *waitingTab) HoldsConnection(*connection.Conn) bool { return false }

func (t *waitingTab) CloseReason() string { return "" }

func (t *waitingTab) Close() {}

func (t *waitingTab) Shown() {
	if t.conn.Status == connection.StatusIdle && t.conn.Config.AutoConnect {
		t.a.ConnectInline(t.conn, func() { t.open() }) // not asked for: no dialog
	}
}

func (t *waitingTab) connect() {
	t.a.Connect(t.conn, func() { t.open() })
}

// open puts the tab itself in this one's place, once; this one closes
// when the tab was open already.
func (t *waitingTab) open() {
	t.init()
	if t.opening.Peek() || t.unavailable.Peek() {
		return
	}
	t.opening.Set(true)
	t.replace()
}

// replace opens the tab itself, unless this one was closed meanwhile or
// its connection is no longer connected.
func (t *waitingTab) replace() {
	t.init()
	if !t.a.holds(t) {
		return
	}
	if t.conn.Status != connection.StatusConnected {
		t.opening.Set(false)
		return
	}
	if !t.a.openSaved(t.conn, t.saved) {
		t.opening.Set(false)
		t.unavailable.Set(true)
		return
	}
	t.a.removeTab(t) // still there when the tab was open already, which shows instead
}

func (t *waitingTab) View() {
	t.init()
	ui.Watch(func() connection.Status {
		_ = t.a.TrackConn(t.conn)
		return t.conn.Status
	}, func(st, _ connection.Status) {
		if st == connection.StatusConnected && !t.opening.Peek() && !t.unavailable.Peek() {
			// Connected elsewhere meanwhile, as from the sidebar: once.
			t.opening.Set(true)
			t.a.Post(t.replace)
		}
	})
	ui.Show(t.unavailable, func() {
		ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
			ui.Text(t.conn.Config.Name + " has no " + t.Title() + " now.").Style(style.TextColor(widgets.MutedColor()))
		})
	}, func() {
		col := ui.Column().Style(style.Grow(1)).Focusable().FocusRing(false)
		col.Children(func() {
			state := func() widgets.ConnectState {
				_ = t.a.TrackConn(t.conn)
				opening := t.opening.Get()
				connecting := t.conn.Status == connection.StatusConnecting || opening
				since, started := t.a.connectStarted(t.conn)
				return widgets.ConnectState{
					Connecting:  connecting,
					Cancellable: started && !opening,
					Since:       since,
					Default:     true,
					Offline:     !t.a.Online(),
				}
			}
			// Move focus off Connect when connecting begins so ConnectStatus's
			// DynamicOn cannot carry focus onto Cancel when it takes Connect's place.
			ui.Watch(func() bool {
				_ = t.a.TrackConn(t.conn)
				return t.conn.Status == connection.StatusConnecting || t.opening.Get()
			}, func(connecting, _ bool) {
				if connecting && col.FocusWithin() {
					col.Focus()
				}
			})
			// Its button is the tab's own, taking ↵, as a dialog's default does.
			widgets.ConnectBar(t.conn, state, func(asked widgets.ConnectAction) {
				switch asked {
				case widgets.CancelAsked:
					t.a.CancelConnect(t.conn)
				case widgets.ConnectDetails:
					t.a.ShowReport(t.a.connectionReport(t.conn, func(*connection.Conn) { t.connect() }))
				case widgets.ConnectAsked:
					t.connect()
				}
			})
			ui.Shortcut(0, ui.KeyEnter, func() {
				connecting := t.conn.Status == connection.StatusConnecting || t.opening.Peek()
				if !connecting && t.a.KeysTo(t) {
					t.connect()
				}
			})
			ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
				ui.Text(savedKinds[t.saved.Kind].what(t.saved) + " will open once " + t.conn.Config.Name + " is connected.").Style(style.TextColor(widgets.MutedColor()))
			})
		})
	})
}
