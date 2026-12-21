package app

import (
	"fmt"
	"strings"
	"testing"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// commandStates are the app states the command pins read: no project,
// a SQL connection, the same with an editor open, a Redis connection, and
// a read-only SQL connection.
func commandStates(t *testing.T) map[string]*App {
	t.Helper()
	states := map[string]*App{"no project": newBareApp(t)}

	a := newTestApp(t)
	addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"}).Status = connection.StatusConnected
	states["sql"] = a

	a = newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	a.AddTab(query.New(a, cn, "", "q", "SELECT 1;"))
	states["sql editor"] = a

	a = newTestApp(t)
	addConn(a, db.Config{ID: "cache", Name: "cache", Engine: db.Redis, Host: "h"}).Status = connection.StatusConnected
	states["redis"] = a

	a = newTestApp(t)
	addConn(a, db.Config{ID: "ro", Name: "ro", Engine: db.SQLite, Database: ":memory:", ReadOnly: true}).Status = connection.StatusConnected
	states["read-only"] = a
	return states
}

// iconName names the icons the palette's commands show, "?" for another.
func iconName(icon *ui.SVG) string {
	for name, ic := range map[string]*ui.SVG{
		"plus": widgets.IconPlus, "plug": widgets.IconPlug, "history": widgets.IconHistory, "shield": widgets.IconShield,
		"layers": widgets.IconLayers, "alert": widgets.IconAlert, "bell": widgets.IconBell, "settings": widgets.IconSettings,
		"columns": widgets.IconColumns, "maximize": widgets.IconMaximize, "minimize": widgets.IconMinimize, "code": widgets.IconCode,
		"wand": widgets.IconWand, "folder": widgets.IconFolder, "sparkles": widgets.IconSparkles, "table": widgets.IconTable,
		"key": widgets.IconKey, "notebook": widgets.IconNotebook, "file": widgets.IconFile, "search": widgets.IconSearch,
		"clock": widgets.IconClock, "users": widgets.IconUsers, "refresh": widgets.IconRefresh, "unplug": widgets.IconUnplug,
		"x": widgets.IconX, "pin": widgets.IconPin, "undo": widgets.IconUndo, "save": widgets.IconSave,
		"database": widgets.IconDatabase, "pencil": widgets.IconPencil, "copy": widgets.IconCopy, "trash": widgets.IconTrash,
		"download": widgets.IconDownload, "schema": widgets.IconSchema, "rotate-ccw": widgets.IconRotateCcw,
	} {
		if ic == icon {
			return name
		}
	}
	return "?"
}

// pinText compares what a state shows with its pin, printing the whole
// of it when it differs or has none.
func pinText(t *testing.T, name string, want map[string]string, got map[string]string) {
	t.Helper()
	for key, g := range got {
		w, ok := want[key]
		switch {
		case !ok:
			t.Errorf("unpinned %s %q:\n%s", name, key, g)
		case g != w:
			t.Errorf("%s %q changed:\n got:\n%s\n want:\n%s", name, key, g, w)
		}
	}
	for key := range want {
		if _, ok := got[key]; !ok {
			t.Errorf("%s: %q is pinned but no longer given", name, key)
		}
	}
}

// The palette lists the same commands, with the same titles, details,
// keys and icons, in the same order, in each state: the command table
// changed none of them.
func TestPaletteCommandsUnchanged(t *testing.T) {
	t.Parallel()
	got := map[string]string{}
	for state, a := range commandStates(t) {
		skip := 0
		if tc, ok := a.ActiveTab().(widgets.Commander); ok {
			skip = len(tc.Commands()) // the tab's own, which the query package makes
		}
		var b strings.Builder
		for _, it := range a.paletteItems(false)[skip:] {
			fmt.Fprintf(&b, "%s · %s · %s · %s · %s\n", it.title, it.detail, it.group, it.key, iconName(it.icon))
		}
		got[state] = b.String()
	}
	pinText(t, "palette", paletteCommandPins, got)
}

// The menu bar's menus, and the title bar's which shows them, keep their
// items, keys and order, and a command needing a SQL connection says so
// when there is none.
func TestMenuBarUnchanged(t *testing.T) {
	t.Parallel()
	got := map[string]string{}
	for state, a := range commandStates(t) {
		var b strings.Builder
		for _, g := range a.appMenus() {
			fmt.Fprintf(&b, "%s:\n", g.label)
			for _, e := range g.items {
				switch {
				case e.label == "":
					b.WriteString("  -\n")
				case e.openRecent:
					fmt.Fprintf(&b, "  %s (recent)\n", e.label)
				default:
					fmt.Fprintf(&b, "  %s [%s] runs=%v\n", e.label, e.id, e.run != nil)
				}
			}
		}
		got[state] = b.String()
	}
	want := map[string]string{}
	for state := range got {
		want[state] = menuBarPin // the same in every state
	}
	pinText(t, "menu bar", want, got)

	// What the File menu's commands on the active connection do without
	// a SQL one, through the title bar's menu.
	outcomes := map[string]string{}
	for state, a := range commandStates(t) {
		if state == "sql" || state == "sql editor" || state == "read-only" {
			continue
		}
		tt := testutil.NewTester(t, a.viewMain, 1200, 800)
		tt.Frame()
		var b strings.Builder
		for _, label := range []string{"Open SQL Script…", "Run SQL File…", "New SQL Notebook"} {
			if err := tt.Click("Menu"); err != nil {
				t.Fatalf("%s: %v: %q", state, err, tt.Texts())
			}
			tt.Frame()
			if state == "no project" && label == "Open SQL Script…" {
				fmt.Fprintf(&b, "title menu: %s\n", strings.Join(openMenuItems(tt), " | "))
			}
			if err := chooseMenuItem(tt, "File", label); err != nil {
				t.Fatalf("%s %s: %v", state, label, err)
			}
			tt.Frame()
			outcome := "nothing"
			switch {
			case a.frontAlert() != nil:
				outcome = "error " + a.frontAlert().report.Title + ": " + a.frontAlert().report.Detail
				clearNavAlerts(a)
			case a.dialogSlots.palette.Peek() != nil:
				outcome = "palette"
				a.dialogSlots.palette.Clear()
			}
			fmt.Fprintf(&b, "%s: %s\n", label, outcome)
			tt.Frame()
		}
		outcomes[state] = b.String()
	}
	pinText(t, "menu bar outcome", menuBarOutcomePins, outcomes)
}

// The navigator's menu of a connection keeps its items, their order,
// keys and which are disabled, for a SQL connection connected or not,
// a read-only one and a Redis one.
func TestNavigatorConnectionMenuUnchanged(t *testing.T) {
	t.Parallel()
	got := map[string]string{}
	open := func(state string, a *App, cn *connection.Conn, tt *ui.Tester, disabled ...string) {
		t.Helper()
		tt.Frame()
		if err := tt.RightClick(cn.Config.Name); err != nil {
			t.Fatalf("%s: %v: %q", state, err, tt.Texts())
		}
		tt.Frame()
		menu := strings.Join(openMenuItems(tt), " | ")
		texts := strings.Join(tt.Texts(), " | ")
		for _, id := range []string{keymap.NavigatorRefresh, keymap.NewEditor} {
			if k := keymap.First(id); k != "" && strings.Contains(texts, k) {
				menu += "\nshows key of " + id
			}
		}
		for _, label := range disabled {
			if tt.SystemMenu() != nil {
				err := tt.ChooseMenuItem(label)
				if err == nil {
					t.Fatalf("%s: %s is enabled", state, label)
				}
				menu += "\n" + err.Error()
				continue
			}
			it, ok := tt.AccessByRole(ui.RoleMenuItem, label)
			if !ok {
				t.Fatalf("%s: no menu item %q in %q", state, label, openMenuItems(tt))
			}
			if !it.Disabled {
				t.Fatalf("%s: %s is enabled", state, label)
			}
			menu += fmt.Sprintf("\nui: the item %q is disabled", label)
		}
		if tt.SystemMenu() != nil {
			tt.CloseMenu()
		} else {
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
		}
		got[state] = menu
	}

	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	open("sql", a, cn, tt, "Catalog Queries")
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected && cn.DB() != nil && cn.Schemas[""] != nil })
	open("sql connected", a, cn, tt)

	a = newTestApp(t)
	cn = addConn(a, db.Config{ID: "ro", Name: "ro", Engine: db.SQLite, Database: ":memory:", ReadOnly: true})
	tt = testutil.NewTester(t, a.viewMain, 1200, 800)
	open("read-only", a, cn, tt, "Catalog Queries", "Restore…")

	a = newTestApp(t)
	cn = addConn(a, db.Config{ID: "cache", Name: "cache", Engine: db.Redis, Host: "h"})
	tt = testutil.NewTester(t, a.viewMain, 1200, 800)
	open("redis", a, cn, tt)
	pinText(t, "navigator menu", navigatorConnectionMenuPins, got)
}

// paletteCommandPins are the palette's rows in each of commandStates,
// past the tab's own commands: title · detail · group · key · icon.
var paletteCommandPins = map[string]string{
	"no project": `New Connection… ·  · Command · workspace::NewConnection · plus
Find Local Databases… · in the project's compose and .env files, and running containers · Command ·  · search
Import from DBeaver… · its saved connections · Command ·  · plug
Query History ·  · Command · workspace::QueryHistory · history
Audit Log · who did what, verifiable · Command · workspace::AuditLog · shield
Pending Transactions · every open transaction, to commit or roll back · Command · workspace::PendingTransactions · layers
Show Latest Error ·  · Command · workspace::ShowLatestError · alert
Notifications · every error and message of this session · Command · workspace::ToggleNotifications · bell
Settings… ·  · Command · app::OpenSettings · settings
Toggle Sidebar ·  · Command · workspace::ToggleLeftDock · columns
Zoom In · window zoom, now at 100% · Command · workspace::ZoomIn · maximize
Zoom Out · window zoom, now at 100% · Command · workspace::ZoomOut · minimize
Reset Zoom · actual size (100%), now at 100% · Command · workspace::ResetZoom · rotate-ccw
Keyboard Shortcuts ·  · Command · app::ShowKeyBindings · code
What's New in DGopher · this version's release notes · Command ·  · wand
New Project… ·  · Command ·  · folder
AI Chat · Claude Code, Codex, pi or an ACP agent, beside the editor · Command · chat::Toggle · sparkles
Add Existing Folder… · list a project folder · Command · workspace::AddFolderToProject · folder
Open URL… · a file of s3://, gs://, r2://, az:// or https:// · Command · workspace::OpenURL · table
New Storage Credential… · signs reads of s3://, gs://, r2:// or az:// · Command ·  · key
Take the Tour · a minute on how DGopher works · Command ·  · wand
Customize Keyboard Shortcuts… · change the keys of the commands · Command ·  · settings
Open keymap.json · the keys you set, as Zed keeps them · Command · app::OpenKeymap · file
`,
	"read-only": `New Connection… ·  · Command · workspace::NewConnection · plus
Find Local Databases… · in the project's compose and .env files, and running containers · Command ·  · search
Import from DBeaver… · its saved connections · Command ·  · plug
Query History ·  · Command · workspace::QueryHistory · history
Audit Log · who did what, verifiable · Command · workspace::AuditLog · shield
Pending Transactions · every open transaction, to commit or roll back · Command · workspace::PendingTransactions · layers
Show Latest Error ·  · Command · workspace::ShowLatestError · alert
Notifications · every error and message of this session · Command · workspace::ToggleNotifications · bell
Settings… ·  · Command · app::OpenSettings · settings
Toggle Sidebar ·  · Command · workspace::ToggleLeftDock · columns
Zoom In · window zoom, now at 100% · Command · workspace::ZoomIn · maximize
Zoom Out · window zoom, now at 100% · Command · workspace::ZoomOut · minimize
Reset Zoom · actual size (100%), now at 100% · Command · workspace::ResetZoom · rotate-ccw
Keyboard Shortcuts ·  · Command · app::ShowKeyBindings · code
What's New in DGopher · this version's release notes · Command ·  · wand
New Project… ·  · Command ·  · folder
AI Chat · Claude Code, Codex, pi or an ACP agent, beside the editor · Command · chat::Toggle · sparkles
Add Existing Folder… · list a project folder · Command · workspace::AddFolderToProject · folder
Open URL… · a file of s3://, gs://, r2://, az:// or https:// · Command · workspace::OpenURL · table
New Storage Credential… · signs reads of s3://, gs://, r2:// or az:// · Command ·  · key
New Dashboard… · proj · Command ·  · plus
New Data Model… · proj · Command ·  · plus
New SQL Editor · on a connection and database you choose · Command · workspace::NewEditor · code
New SQL Notebook · ro, cells with their own results · Command · workspace::NewNotebook · notebook
Open SQL Script… · ro · Command · workspace::Open · file
Run SQL File… · ro, without opening it · Command ·  · file
Search Objects… · ro, by name or definition · Command ·  · search
Catalog Queries · ro, what the app reads on its own · Command ·  · history
Refresh Schema · ro · Command ·  · refresh
Disconnect · ro · Command ·  · unplug
Edit Connection… · ro · Command ·  · pencil
Duplicate Connection · ro · Command ·  · copy
Delete Connection… · ro, once you agree · Command ·  · trash
Back Up… · ro · Command ·  · download
Take the Tour · a minute on how DGopher works · Command ·  · wand
Customize Keyboard Shortcuts… · change the keys of the commands · Command ·  · settings
Open keymap.json · the keys you set, as Zed keeps them · Command · app::OpenKeymap · file
Open ro · SQLite · Development · Connection ·  · database
`,
	"redis": `New Connection… ·  · Command · workspace::NewConnection · plus
Find Local Databases… · in the project's compose and .env files, and running containers · Command ·  · search
Import from DBeaver… · its saved connections · Command ·  · plug
Query History ·  · Command · workspace::QueryHistory · history
Audit Log · who did what, verifiable · Command · workspace::AuditLog · shield
Pending Transactions · every open transaction, to commit or roll back · Command · workspace::PendingTransactions · layers
Show Latest Error ·  · Command · workspace::ShowLatestError · alert
Notifications · every error and message of this session · Command · workspace::ToggleNotifications · bell
Settings… ·  · Command · app::OpenSettings · settings
Toggle Sidebar ·  · Command · workspace::ToggleLeftDock · columns
Zoom In · window zoom, now at 100% · Command · workspace::ZoomIn · maximize
Zoom Out · window zoom, now at 100% · Command · workspace::ZoomOut · minimize
Reset Zoom · actual size (100%), now at 100% · Command · workspace::ResetZoom · rotate-ccw
Keyboard Shortcuts ·  · Command · app::ShowKeyBindings · code
What's New in DGopher · this version's release notes · Command ·  · wand
New Project… ·  · Command ·  · folder
AI Chat · Claude Code, Codex, pi or an ACP agent, beside the editor · Command · chat::Toggle · sparkles
Add Existing Folder… · list a project folder · Command · workspace::AddFolderToProject · folder
Open URL… · a file of s3://, gs://, r2://, az:// or https:// · Command · workspace::OpenURL · table
New Storage Credential… · signs reads of s3://, gs://, r2:// or az:// · Command ·  · key
New Dashboard… · proj · Command ·  · plus
New Data Model… · proj · Command ·  · plus
New SQL Editor · on a connection and database you choose · Command · workspace::NewEditor · code
Server Activity · cache · Command ·  · clock
Refresh Schema · cache · Command ·  · refresh
Disconnect · cache · Command ·  · unplug
Edit Connection… · cache · Command ·  · pencil
Duplicate Connection · cache · Command ·  · copy
Delete Connection… · cache, once you agree · Command ·  · trash
Take the Tour · a minute on how DGopher works · Command ·  · wand
Customize Keyboard Shortcuts… · change the keys of the commands · Command ·  · settings
Open keymap.json · the keys you set, as Zed keeps them · Command · app::OpenKeymap · file
Open cache · Redis · Development · Connection ·  · database
`,
	"sql": `New Connection… ·  · Command · workspace::NewConnection · plus
Find Local Databases… · in the project's compose and .env files, and running containers · Command ·  · search
Import from DBeaver… · its saved connections · Command ·  · plug
Query History ·  · Command · workspace::QueryHistory · history
Audit Log · who did what, verifiable · Command · workspace::AuditLog · shield
Pending Transactions · every open transaction, to commit or roll back · Command · workspace::PendingTransactions · layers
Show Latest Error ·  · Command · workspace::ShowLatestError · alert
Notifications · every error and message of this session · Command · workspace::ToggleNotifications · bell
Settings… ·  · Command · app::OpenSettings · settings
Toggle Sidebar ·  · Command · workspace::ToggleLeftDock · columns
Zoom In · window zoom, now at 100% · Command · workspace::ZoomIn · maximize
Zoom Out · window zoom, now at 100% · Command · workspace::ZoomOut · minimize
Reset Zoom · actual size (100%), now at 100% · Command · workspace::ResetZoom · rotate-ccw
Keyboard Shortcuts ·  · Command · app::ShowKeyBindings · code
What's New in DGopher · this version's release notes · Command ·  · wand
New Project… ·  · Command ·  · folder
AI Chat · Claude Code, Codex, pi or an ACP agent, beside the editor · Command · chat::Toggle · sparkles
Add Existing Folder… · list a project folder · Command · workspace::AddFolderToProject · folder
Open URL… · a file of s3://, gs://, r2://, az:// or https:// · Command · workspace::OpenURL · table
New Storage Credential… · signs reads of s3://, gs://, r2:// or az:// · Command ·  · key
New Dashboard… · proj · Command ·  · plus
New Data Model… · proj · Command ·  · plus
New SQL Editor · on a connection and database you choose · Command · workspace::NewEditor · code
New SQL Notebook · lite, cells with their own results · Command · workspace::NewNotebook · notebook
Open SQL Script… · lite · Command · workspace::Open · file
Run SQL File… · lite, without opening it · Command ·  · file
Search Objects… · lite, by name or definition · Command ·  · search
Catalog Queries · lite, what the app reads on its own · Command ·  · history
Refresh Schema · lite · Command ·  · refresh
Disconnect · lite · Command ·  · unplug
Edit Connection… · lite · Command ·  · pencil
Duplicate Connection · lite · Command ·  · copy
Delete Connection… · lite, once you agree · Command ·  · trash
Back Up… · lite · Command ·  · download
Restore… · lite · Command ·  · undo
Import File as New Table… · lite · Command ·  · table
Take the Tour · a minute on how DGopher works · Command ·  · wand
Customize Keyboard Shortcuts… · change the keys of the commands · Command ·  · settings
Open keymap.json · the keys you set, as Zed keeps them · Command · app::OpenKeymap · file
Open lite · SQLite · Development · Connection ·  · database
`,
	"sql editor": `New Connection… ·  · Command · workspace::NewConnection · plus
Find Local Databases… · in the project's compose and .env files, and running containers · Command ·  · search
Import from DBeaver… · its saved connections · Command ·  · plug
Query History ·  · Command · workspace::QueryHistory · history
Audit Log · who did what, verifiable · Command · workspace::AuditLog · shield
Pending Transactions · every open transaction, to commit or roll back · Command · workspace::PendingTransactions · layers
Show Latest Error ·  · Command · workspace::ShowLatestError · alert
Notifications · every error and message of this session · Command · workspace::ToggleNotifications · bell
Settings… ·  · Command · app::OpenSettings · settings
Toggle Sidebar ·  · Command · workspace::ToggleLeftDock · columns
Zoom In · window zoom, now at 100% · Command · workspace::ZoomIn · maximize
Zoom Out · window zoom, now at 100% · Command · workspace::ZoomOut · minimize
Reset Zoom · actual size (100%), now at 100% · Command · workspace::ResetZoom · rotate-ccw
Keyboard Shortcuts ·  · Command · app::ShowKeyBindings · code
What's New in DGopher · this version's release notes · Command ·  · wand
New Project… ·  · Command ·  · folder
AI Chat · Claude Code, Codex, pi or an ACP agent, beside the editor · Command · chat::Toggle · sparkles
Add Existing Folder… · list a project folder · Command · workspace::AddFolderToProject · folder
Open URL… · a file of s3://, gs://, r2://, az:// or https:// · Command · workspace::OpenURL · table
New Storage Credential… · signs reads of s3://, gs://, r2:// or az:// · Command ·  · key
New Dashboard… · proj · Command ·  · plus
New Data Model… · proj · Command ·  · plus
New SQL Editor · on a connection and database you choose · Command · workspace::NewEditor · code
New SQL Notebook · lite, cells with their own results · Command · workspace::NewNotebook · notebook
Open SQL Script… · lite · Command · workspace::Open · file
Run SQL File… · lite, without opening it · Command ·  · file
Search Objects… · lite, by name or definition · Command ·  · search
Connect · lite · Command ·  · plug
Edit Connection… · lite · Command ·  · pencil
Duplicate Connection · lite · Command ·  · copy
Delete Connection… · lite, once you agree · Command ·  · trash
Back Up… · lite · Command ·  · download
Restore… · lite · Command ·  · undo
Import File as New Table… · lite · Command ·  · table
Close All Tabs ·  · Command ·  · x
Split Right · the tab in a new group · Command · pane::SplitRight · columns
Split Down · the tab in a new group · Command · pane::SplitDown · columns
Split Left · the tab in a new group · Command · pane::SplitLeft · columns
Split Up · the tab in a new group · Command · pane::SplitUp · columns
Pin Tab ·  · Command ·  · pin
Move Tab to New Window ·  · Command ·  · layers
Duplicate Editor ·  · Command ·  · file
Show as Notebook · cells, each with its own results · Command · editor::ToggleNotebook · notebook
Close Tab ·  · Command · pane::CloseActiveItem · x
Save As… · a copy of the editor under another name · Command · editor::SaveAs · save
Save as Snippet… ·  · Command ·  · save
Add to Dashboard… · the statement at the caret, as a panel · Command ·  · layers
Take the Tour · a minute on how DGopher works · Command ·  · wand
Customize Keyboard Shortcuts… · change the keys of the commands · Command ·  · settings
Open keymap.json · the keys you set, as Zed keeps them · Command · app::OpenKeymap · file
Open lite · SQLite · Development · Connection ·  · database
`,
}

// menuBarPin is what appMenus holds: each item's label, [keymap command].
const menuBarPin = `File:
  New Connection… [workspace::NewConnection] runs=true
  New SQL Editor [workspace::NewEditor] runs=true
  New SQL Notebook [workspace::NewNotebook] runs=true
  Open SQL Script… [workspace::Open] runs=true
  Open Recent (recent)
  Open URL… [workspace::OpenURL] runs=true
  Run SQL File… [] runs=true
  -
  New Project… [] runs=true
  Add Existing Folder… [workspace::AddFolderToProject] runs=true
  -
  Close Tab [pane::CloseActiveItem] runs=true
  Close All Tabs [pane::CloseAllItems] runs=true
  Reopen Closed Tab [pane::ReopenClosedItem] runs=true
View:
  Command Palette [command_palette::Toggle] runs=true
  Open Table… [file_finder::Toggle] runs=true
  Query History [workspace::QueryHistory] runs=true
  Audit Log [workspace::AuditLog] runs=true
  Pending Transactions [workspace::PendingTransactions] runs=true
  Toggle Sidebar [workspace::ToggleLeftDock] runs=true
  AI Chat [chat::Toggle] runs=true
  -
  Zoom In [workspace::ZoomIn] runs=true
  Zoom Out [workspace::ZoomOut] runs=true
  Reset Zoom [workspace::ResetZoom] runs=true
  Toggle Full Screen [app::ToggleFullScreen] runs=true
Help:
  Keyboard Shortcuts [] runs=true
  Customize Keyboard Shortcuts… [] runs=true
  Open keymap.json [app::OpenKeymap] runs=true
  -
  Take the Tour [] runs=true
  What's New in DGopher [] runs=true
`

// menuBarOutcomePins are what the File menu's commands on the active
// connection do without a SQL connection, and the title bar's menu.
var menuBarOutcomePins = map[string]string{
	"no project": `title menu: File | View | Help | - | Settings… | Check for Updates… | Quit
Open SQL Script…: error Choose a connection first: A script opens in an editor of the connection chosen in the navigator.
Run SQL File…: error Choose a connection first: A file runs on the connection chosen in the navigator.
New SQL Notebook: palette
`,
	"redis": `Open SQL Script…: error Choose a connection first: A script opens in an editor of the connection chosen in the navigator.
Run SQL File…: error Choose a connection first: A file runs on the connection chosen in the navigator.
New SQL Notebook: palette
`,
}

// navigatorConnectionMenuPins are the navigator's menu of a connection:
// its items, the keys it shows, and the items that are disabled.
var navigatorConnectionMenuPins = map[string]string{
	"read-only": `Connect | New SQL Editor | Run SQL File… | Search Objects… | Catalog Queries | - | Back Up… | Restore… | - | Edit Connection… | Duplicate | New Folder… | - | Delete Connection…
shows key of workspace::NewEditor
ui: the item "Catalog Queries" is disabled
ui: the item "Restore…" is disabled`,
	"redis": `Connect | Open Key Browser | Server Activity | - | Edit Connection… | Duplicate | New Folder… | - | Delete Connection…`,
	"sql": `Connect | New SQL Editor | Run SQL File… | Search Objects… | Catalog Queries | - | Back Up… | Restore… | - | Edit Connection… | Duplicate | New Folder… | - | Delete Connection…
shows key of workspace::NewEditor
ui: the item "Catalog Queries" is disabled`,
	"sql connected": `Disconnect | Refresh | New SQL Editor | Run SQL File… | Search Objects… | Catalog Queries | - | Back Up… | Restore… | - | Schema main | - | Edit Connection… | Duplicate | New Folder… | - | Delete Connection…
shows key of navigator::Refresh
shows key of workspace::NewEditor`,
}
