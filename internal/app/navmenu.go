package app

import (
	"context"
	"errors"
	"maps"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/project"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/designer"
	"dgopher/internal/ui/er"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/querybuilder"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// navMenu is the context menu of a node.
func (a *App) navMenu(m *ui.Menu, n navNode) {
	if n.projectDir != "" {
		a.projectMenu(m, n)
		return
	}
	cn := a.connByID(n.conn)
	if cn == nil {
		return
	}
	switch n.kind {
	case nodeConn:
		a.navConnMenu(m, cn, n)
	case nodeObject:
		a.navObjectMenu(m, n)
	case nodeColumn:
		a.navColumnMenu(m, n)
	case nodeItem:
		a.navItemMenu(m, n)
	case nodeSchema, nodeDatabase, nodeFolder:
		a.navSchemaMenu(m, cn, n)
	case nodeDocDatabase, nodeDocFolder, nodeDocCollection, nodeDocIndex:
		a.navDocMenu(m, cn, n)
	}
}

// navConnMenu is the menu of a connection's row.
func (a *App) navConnMenu(m *ui.Menu, cn *connection.Conn, n navNode) {
	if cn.Status == connection.StatusConnected {
		a.navCommandItem(m, cn, disconnectCommand, "")
		a.navCommandItem(m, cn, refreshCommand, "")
		if len(cn.Schemas[""]) > 1 {
			m.Item("Schemas…").OnClick(func() {
				a.openSchemaPicker(cn, "")
			})
		}
	} else {
		m.Item("Connect").OnClick(func() {
			// Not the palette's Connect: this one opens the connection's node,
			// or its key browser or console.
			a.activateConnection(cn, n)
		})
	}
	if _, ok := a.connectStarted(cn); ok {
		m.Item("Cancel Connecting").OnClick(func() {
			a.CancelConnect(cn)
		})
	}
	switch {
	case cn.Config.Engine.IsKeyValue():
		m.Item("Open Key Browser").OnClick(func() {
			a.openRedis(cn)
		})
	case cn.Config.Engine.IsDocument():
		keymap.Item(m.Item("Open Console"), keymap.NewEditor).OnClick(func() {
			a.openMongoConsole(cn, "")
		})
	default:
		keymap.Item(m.Item("New SQL Editor"), keymap.NewEditor).OnClick(func() {
			a.NewQueryTab(cn, "", "")
		})
		a.navCommandItem(m, cn, runSQLFileCommand, "")
		a.navCommandItem(m, cn, searchCommand, "")
	}
	a.navCommandItem(m, cn, activityCommand, "")
	a.navCommandItem(m, cn, usersCommand, "")
	a.navCommandItem(m, cn, catalogQueriesCommand, widgets.When(cn.DB() == nil, "Connect first"))
	if backupSupported(cn.Config.Engine) {
		m.Separator()
		a.navCommandItem(m, cn, backUpCommand, "")
		a.navCommandItem(m, cn, restoreCommand, "")
	}
	if sn, ok := schemaOf(cn, n); ok {
		m.Separator()
		m.Submenu("Schema "+sn.schema, func(m *ui.Menu) { a.navMenu(m, sn) })
	}
	m.Separator()
	a.navCommandItem(m, cn, editConnCommand, "")
	a.navCommandItem(m, cn, duplicateConnCommand, "")
	a.connFolderItems(m, cn)
	a.cloudAccessItem(m, cn)
	m.Separator()
	a.navCommandItem(m, cn, deleteConnCommand, "")
}

// navObjectMenu is the menu of a table's or a view's row.
func (a *App) navObjectMenu(m *ui.Menu, n navNode) {
	cn, obj, ok := a.object(n)
	if !ok {
		return
	}
	m.Item("Open Data").OnClick(func() {
		a.OpenTable(cn, n.database, obj, dataview.PageData)
	})
	keymap.Item(m.Item("View Structure"), keymap.NavigatorStructure).OnClick(func() {
		a.OpenTable(cn, n.database, obj, dataview.PageStructure)
	})
	m.Item("Show Card").OnClick(func() {
		key := objectCardKey(n)
		ui.Current().Post(func() { widgets.ShowCard(key) })
	})
	m.Item("View DDL").OnClick(func() {
		a.OpenTable(cn, n.database, obj, dataview.PageDDL)
	})
	a.bookmarkItem(m, n)
	m.Separator()
	quoted := db.QualifiedName(cn.DB().Dialect, obj.Schema, obj.Name)
	m.Item("New SQL: SELECT").OnClick(func() {
		a.NewQueryTab(cn, n.database, db.LimitSQL(cn.Config.Engine, "SELECT *\nFROM "+quoted, "\n", 100)+";\n")
	})
	m.Item("Build a Query…").OnClick(func() {
		a.queryBuilder.Set(querybuilder.Open(a, cn, n.database, obj))
	})
	keymap.Item(m.Item("Copy Name"), keymap.NavigatorCopyName).OnClick(func() {
		a.WriteClipboard(quoted)
	})
	ro := widgets.When(cn.Config.ReadOnly, "The connection is read-only")
	if renamable(cn, obj) {
		widgets.MenuItem(keymap.Item(m.Item("Rename…"), keymap.NavigatorRename), ro).OnClick(func() {
			a.renameObject(cn, n.database, obj)
		})
	}
	m.Item("Export Data…").OnClick(func() {
		dataview.OpenExport(a, dataview.ExportSource{Conn: cn, Database: n.database, Schema: obj.Schema, Name: obj.Name, SQL: "SELECT * FROM " + quoted})
	})
	if obj.Kind == db.KindTable {
		m.Item("Copy to Another Database…").OnClick(func() {
			a.openCopy(cn, n.database, obj.Schema, []string{obj.Name})
		})
		m.Item("Compare Rows with…").OnClick(func() {
			a.openRowCompare(cn, n.database, obj)
		})
		widgets.MenuItem(m.Item("Import Data…"), ro).OnClick(func() {
			a.openImport(cn, n.database, obj.Schema, &obj)
		})
		widgets.MenuItem(m.Item("Generate Test Data…"), ro).OnClick(func() {
			a.openFill(cn, n.database, obj)
		})
		if obj.Partitioning != "" {
			widgets.MenuItem(m.Item("New Partition…"), ro).OnClick(func() {
				a.NewQueryTab(cn, n.database, partitionTemplate(cn.DB().Dialect, obj))
			})
		}
		var cmds []db.MaintenanceCommand
		if r, ok := db.SQL(cn.Config.Engine); ok {
			cmds = r.MaintenanceCommands(quoted)
		}
		if len(cmds) > 0 {
			m.Submenu("Maintenance", func(m *ui.Menu) {
				for _, mc := range cmds {
					mc := mc
					widgets.MenuItem(m.Item(mc.Label), ro).OnClick(func() {
						a.runInEditor(cn, n.database, mc.SQL)
					})
				}
			})
		}
		m.Separator()
		m.Item("Truncate…").OnClick(func() {
			a.NewQueryTab(cn, n.database, "TRUNCATE TABLE "+quoted+";\n")
		})
		keymap.Item(m.Item("Drop…"), keymap.NavigatorDrop).OnClick(func() {
			a.NewQueryTab(cn, n.database, "DROP TABLE "+quoted+";\n")
		})
	}
}

// navColumnMenu is the menu of a column's row.
func (a *App) navColumnMenu(m *ui.Menu, n navNode) {
	table, column, _ := strings.Cut(n.name, "\x00")
	cn, obj, ok := a.object(navNode{conn: n.conn, database: n.database, schema: n.schema, name: table})
	if !ok {
		return
	}
	m.Item("Copy Name").OnClick(func() {
		a.WriteClipboard(cn.DB().Dialect.Quote(column))
	})
	if obj.Kind == db.KindTable {
		widgets.MenuItem(m.Item("Rename…"), widgets.When(cn.Config.ReadOnly, "The connection is read-only")).OnClick(func() {
			a.askRenameInDatabase(cn, n.database, column, func(name string) (string, error) {
				return db.RenameColumnSQL(cn.DB().Dialect, obj.Schema, obj.Name, column, name), nil
			})
		})
	}
}

// navItemMenu is the menu of a routine's, a partition's or another item's row.
func (a *App) navItemMenu(m *ui.Menu, n navNode) {
	cn, it, ok := a.item(n)
	if !ok {
		return
	}
	if it.Kind == db.ItemPartition {
		m.Item("Open Data").OnClick(func() {
			a.openItem(cn, n.database, it)
		})
		widgets.MenuItem(m.Item("Detach…"), widgets.When(cn.Config.ReadOnly, "The connection is read-only")).OnClick(func() {
			d := cn.DB().Dialect
			a.NewQueryTab(cn, n.database, "ALTER TABLE "+db.QualifiedName(d, it.Schema, it.Table)+" DETACH PARTITION "+db.QualifiedName(d, it.Schema, it.Name)+";\n")
		})
	}
	m.Item("Open Definition").OnClick(func() {
		dataview.OpenItemDefinition(a, cn, n.database, it)
	})
	m.Item("Copy Name").OnClick(func() {
		a.WriteClipboard(db.QualifiedName(cn.DB().Dialect, it.Schema, it.Name))
	})
	a.bookmarkItem(m, n)
}

// navSchemaMenu is the menu of a database's, a schema's or a group's row: what
// is done to a schema, less for a database, which holds several.
func (a *App) navSchemaMenu(m *ui.Menu, cn *connection.Conn, n navNode) {
	ro := widgets.When(cn.Config.ReadOnly, "The connection is read-only")
	if n.kind == nodeDatabase && len(cn.Schemas[n.database]) > 1 {
		m.Item("Schemas…").OnClick(func() {
			a.openSchemaPicker(cn, n.database)
		})
	}
	if n.kind != nodeDatabase {
		widgets.MenuItem(m.Item("New Table…"), ro).OnClick(func() {
			designer.OpenNewTable(a, cn, n.database, n.schema)
		})
		m.Item("View ER Diagram").OnClick(func() {
			er.Open(a, cn, n.database, n.schema)
		})
		widgets.MenuItem(m.Item("Import File as New Table…"), ro).OnClick(func() {
			a.openImport(cn, n.database, n.schema, nil)
		})
		m.Item("Export Tables…").OnClick(func() {
			a.openExportTables(cn, n.database, n.schema)
		})
		m.Item("Copy Tables to Another Database…").OnClick(func() {
			a.openCopy(cn, n.database, n.schema, nil)
		})
		m.Item("Generate SQL Script…").OnClick(func() {
			a.openGenerate(cn, n.database, n.schema, generateScript)
		})
		m.Item("Generate Documentation…").OnClick(func() {
			a.openGenerate(cn, n.database, n.schema, generateDocs)
		})
		m.Item("Save as Data Model…").OnClick(func() {
			a.openSaveModel(cn, n.database, n.schema)
		})
	}
	if n.kind == nodeDatabase {
		m.Item("Run SQL File…").OnClick(func() {
			a.openSQLFileRun(cn, n.database)
		})
	}
	// A PostgreSQL database, or a MySQL schema, which is its database.
	if database, ok := backupTarget(cn, n); ok {
		m.Item("Back Up…").OnClick(func() {
			a.openBackup(cn, database, false)
		})
		widgets.MenuItem(m.Item("Restore…"), ro).OnClick(func() {
			a.openBackup(cn, database, true)
		})
	}
	m.Item("Search Objects…").OnClick(func() {
		a.openSearch(cn, n.database)
	})
	if n.kind == nodeSchema && cn.Config.Engine.IsSQL() {
		m.Submenu("Read Catalog", func(m *ui.Menu) {
			now := cn.Config.CatalogOf(n.database, n.schema)
			for _, d := range db.CatalogDepths {
				d := d
				m.Item(catalogLabel(d)).Checked(d == now).OnClick(func() {
					if d != now {
						a.setCatalogDepth(cn, n.database, n.schema, d)
					}
				})
			}
		})
	}
	m.Item("New SQL Editor").OnClick(func() {
		text := ""
		if r, ok := db.SQL(cn.Config.Engine); ok && n.kind == nodeSchema {
			text = r.EditorSchemaPreamble(n.schema)
		}
		a.NewQueryTab(cn, n.database, text)
	})
	if sn, ok := schemaOf(cn, n); ok && n.kind == nodeDatabase {
		m.Submenu("Schema "+sn.schema, func(m *ui.Menu) { a.navMenu(m, sn) })
	}
	m.Item("Refresh").OnClick(func() {
		if n.kind == nodeDatabase {
			delete(cn.Schemas, n.database)
		} else {
			delete(cn.Objects, connection.SchemaKey{Database: n.database, Schema: n.schema})
			delete(cn.Items, connection.SchemaKey{Database: n.database, Schema: n.schema})
		}
		cn.Changed()
	})
}

// openExportTables opens the export of a schema's tables and views,
// the tables chosen.
func (a *App) openExportTables(cn *connection.Conn, database, schema string) {
	poolOf := cn.PoolFor(database)
	a.Background(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		d, err := poolOf(ctx)
		var objs []db.Object
		if err == nil {
			objs, err = d.Dialect.Objects(ctx, d.Catalog(), schema)
		}
		return func() {
			if err != nil {
				a.ShowReport(widgets.ErrorReportOf("Could not list the tables of "+schema, err))
				return
			}
			if len(objs) == 0 {
				a.ShowError("Nothing to export", schema+" has no tables or views.")
				return
			}
			srcs := make([]dataview.ExportSource, len(objs))
			chosen := make([]bool, len(objs))
			for i, o := range objs {
				srcs[i] = dataview.ExportSource{Conn: cn, Database: database, Schema: o.Schema, Name: o.Name,
					SQL: "SELECT * FROM " + db.QualifiedName(d.Dialect, o.Schema, o.Name)}
				chosen[i] = o.Kind == db.KindTable
			}
			dataview.OpenExportTables(a, "Export tables of "+schema, srcs, chosen)
		}
	})
}

// askRenameInDatabase asks for a new name of a table, view or column
// called current, and renames it by the statement rename writes, which
// runs as the safety policy says. The navigator then reads the catalog
// again.
func (a *App) askRenameInDatabase(cn *connection.Conn, database, current string, rename func(name string) (string, error)) {
	a.openRename("Rename "+current, current, "", func(name string) error {
		name = strings.TrimSpace(name)
		if name == "" {
			return errors.New("A name may not be empty.")
		}
		if name == current {
			return nil
		}
		sql, err := rename(name)
		if err != nil {
			return err
		}
		a.applyStatements(cn, database, "Rename "+current, []string{sql}, "", func(err error) {
			cn.ForgetCatalog()
			if err != nil {
				a.ShowReport(widgets.ErrorReportOf("Rename failed", err))
			}
		})
		return nil
	})
}

// partitionTemplate is the statement making a new partition of a
// partitioned table, its bounds left to fill in as the table's strategy
// writes them.
func partitionTemplate(d db.Dialect, obj db.Object) string {
	bounds := "FOR VALUES FROM ('…') TO ('…')"
	switch strategy, _, _ := strings.Cut(obj.Partitioning, " "); strings.ToUpper(strategy) {
	case "LIST":
		bounds = "FOR VALUES IN ('…')"
	case "HASH":
		bounds = "FOR VALUES WITH (MODULUS 4, REMAINDER 0)"
	}
	return sqltext.LineComment("A new partition of "+obj.Name+", partitioned by "+obj.Partitioning+": name it and set its bounds, then run it.") + "\n" +
		"CREATE TABLE " + db.QualifiedName(d, obj.Schema, obj.Name+"_new") + "\n  PARTITION OF " + db.QualifiedName(d, obj.Schema, obj.Name) + "\n  " + bounds + ";\n"
}

// runInEditor opens an editor on a statement and runs it there, through
// the safety policy, with its result and audit as any run's.
func (a *App) runInEditor(cn *connection.Conn, database, sql string) {
	a.newQueryFile(cn, database, sql+";\n", func(q *query.Tab) { q.Run(query.RunScript) })
}

// catalogLabel names how much of a schema's catalog is read, as the
// navigator's menu offers it.
func catalogLabel(d db.CatalogDepth) string {
	switch d {
	case db.CatalogNames:
		return "Names Only"
	case db.CatalogColumns:
		return "Names and Columns"
	case db.CatalogEverything:
		return "Everything"
	}
	return "As Needed"
}

// setCatalogDepth sets how much of a schema's catalog a connection reads,
// keeps it in the project's file, and reads the schema again so.
func (a *App) setCatalogDepth(cn *connection.Conn, database, schema string, d db.CatalogDepth) {
	if err := cn.Project.Writable(); err != nil {
		a.ShowReport(widgets.ErrorReportOf("Could not save "+project.File, err))
		return
	}
	cn.Config.SetCatalog(database, schema, d)
	a.saveProject(cn.Project)
	key := connection.SchemaKey{Database: database, Schema: schema}
	delete(cn.Objects, key)
	delete(cn.Items, key)
	maps.DeleteFunc(cn.Columns, func(k connection.ObjectKey, _ []db.Column) bool { return k.Database == database && k.Schema == schema })
	connection.LoadObjects(a, cn, database, schema)
}
