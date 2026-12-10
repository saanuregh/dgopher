package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"dgopher/internal/cloudstorage"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/fileimport"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo"
)

// importState is the dialog importing a data file into a table: one
// there, or one it creates from the file's columns.
type importState struct {
	open     bool
	conn     *connection.Conn
	database string
	schema   string
	// obj is the table the rows go into, nil to create one named table.
	obj     *db.Object
	columns []db.Column // obj's
	table   string

	path string
	// cloud is what a URL is read with, nil for a local file.
	cloud   *cloudGrant
	opt     fileimport.Options
	file    *fileimport.File
	loading bool
	// reads counts the reads of the file started: only the latest one's
	// result is kept.
	reads     int
	preview   [][]any
	total     int64
	delimiter string // as the dialog shows it
	header    bool
	xmlRows   string // as typed, applied on Enter

	mapping []string    // into a table there: for each file column, the column it fills, or skipColumn
	newCols []newColumn // into a new table: each file column as a column of it

	running bool
	done    int64
	cancel  context.CancelFunc
	err     string
	dismiss widgets.DismissGuard
}

// inputs are what the user set in the dialog (widgets.DismissGuard), past
// what reading the file filled in.
func (x *importState) inputs() any {
	return struct {
		table, delimiter, xmlRows string
		opt                       fileimport.Options
		header                    bool
		mapping                   []string
		newCols                   []newColumn
	}{x.table, x.delimiter, x.xmlRows, x.opt, x.header, x.mapping, x.newCols}
}

// newColumn is a file's column as a column of the table an import
// creates.
type newColumn struct {
	keep       bool
	name, typ  string
	fileColumn string
}

const skipColumn = "(skip)"

// delimiterChoices are the delimiters a CSV file's dialog offers.
var delimiterChoices = []string{",", ";", "Tab", "|"}

// openImport imports a file into a table, or, with obj nil, into a new
// table of schema: it asks for the file first.
func (a *App) openImport(cn *connection.Conn, database, schema string, obj *db.Object) {
	if refuseReadOnly(a, cn) {
		return
	}
	title := "Import into a new table"
	if obj != nil {
		title = "Import into " + obj.Name
	}
	opts := mygo.OpenDialogOptions{Title: title, Filters: []mygo.FileFilter{{Name: "Data files", Extensions: fileimport.Extensions}}}
	widgets.ChoosePath(host.FileDialog(a), opts, func(path string) { a.startImport(cn, database, schema, obj, path) })
}

// openImportOf imports a file already chosen, as one dropped on the
// window, or a URL, read with the Files connection's access.
func (a *App) openImportOf(cn *connection.Conn, database, schema string, obj *db.Object, path string) {
	if !refuseReadOnly(a, cn) {
		a.startImport(cn, database, schema, obj, path)
	}
}

// importSource is an import's source as shown and logged: a URL without
// its query string, where a pre-signed URL keeps its signature.
func importSource(path string) string {
	if cloudstorage.IsURL(path) {
		return cloudstorage.WithoutQuery(path)
	}
	return path
}

func (a *App) startImport(cn *connection.Conn, database, schema string, obj *db.Object, path string) {
	x := &importState{open: true, conn: cn, database: database, schema: schema, obj: obj, path: path, header: true}
	if cloudstorage.IsURL(path) {
		x.cloud = a.urlGrant(cmp.Or(cn.Project, a.currentProject()))
	}
	if obj != nil {
		x.schema = obj.Schema
		connection.LoadColumns(a, cn, database, obj.Schema, obj.Name, func(cols []db.Column) {
			untouched := !x.dismiss.Edited(x.inputs())
			x.columns = cols
			x.mapColumns()
			if untouched {
				x.dismiss.Used() // the mapping the columns give is the dialog's
			}
		})
	} else {
		x.table = tableNameOf(path)
	}
	a.dialogSlots.importing = x
	a.readImportFile(x)
}

// tableNameOf names a table after a file: its name, without its extension,
// in letters, digits and underscores.
func tableNameOf(path string) string {
	file := fileimport.Name(path)
	base := strings.TrimSuffix(file, filepath.Ext(file))
	name := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return '_'
	}, base)
	name = strings.Trim(name, "_")
	if name == "" || unicode.IsDigit([]rune(name)[0]) {
		name = "imported_" + name
	}
	return strings.TrimRight(name, "_")
}

// readImportFile reads the file as the dialog's options say, off the
// main thread: its columns, first rows and count.
func (a *App) readImportFile(x *importState) {
	x.reads++
	x.loading, x.err = true, ""
	path, opt, read, grant, sec := x.path, x.opt, x.reads, x.cloud, a.st.Secrets()
	host.BackgroundResetOnPanic(a, func() { x.loading = false }, func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		opt.Cloud, _ = grant.access(sec)
		f, err := fileimport.Open(ctx, path, opt)
		var preview [][]any
		var total int64
		if err == nil {
			preview, err = f.Preview(ctx, 8)
		}
		if err == nil {
			total, err = f.Count(ctx)
		}
		return func() {
			if a.dialogSlots.importing != x || !x.open || read != x.reads {
				if f != nil {
					f.Close()
				}
				return
			}
			// What reading fills in is the dialog's, unless the user changed
			// an option, which read the file again.
			untouched := !x.dismiss.Edited(x.inputs())
			defer func() {
				if untouched {
					x.dismiss.Used()
				}
			}()
			x.loading = false
			if err != nil {
				if f != nil {
					f.Close()
				}
				x.err = err.Error()
				// Nothing read is importable: the file shown before was
				// read with other options.
				x.closeFile()
				a.askImportExtension(x, err)
				return
			}
			x.closeFile()
			x.file, x.preview, x.total = f, preview, total
			x.header, x.xmlRows = f.HasHeader, f.Rows
			x.delimiter = delimiterLabel(f.Delimiter)
			x.mapColumns()
		}
	})
}

// askImportExtension asks to download the DuckDB extension a URL's read
// failed without, on the Files connection, then reads it again.
func (a *App) askImportExtension(x *importState, err error) {
	name, missing := db.MissingExtension(err)
	if !missing || x.cloud == nil {
		return
	}
	if files := a.filesConnection(x.cloud.project); files != nil {
		a.askExtensions(files, []string{name}, "Import", func() {
			if a.dialogSlots.importing == x && x.open {
				a.readImportFile(x)
			}
		})
	}
}

// closeFile drops the file read, which leaves nothing to import.
func (x *importState) closeFile() {
	if x.file != nil {
		x.file.Close()
	}
	x.file, x.preview, x.total, x.mapping, x.newCols = nil, nil, 0, nil, nil
}

// columnsError is why the table's columns could not be read, "" while
// they are read or when they were.
func (x *importState) columnsError() string {
	if x.obj == nil || x.columns != nil {
		return ""
	}
	return x.conn.LoadErr[connection.ObjectKey{Database: x.database, Schema: x.obj.Schema, Name: x.obj.Name}]
}

// pool is the connection's, or an error when it was dropped, as after an
// idle disconnect, while the dialog stayed open.
func (x *importState) pool() (*db.DB, error) {
	if p := x.conn.DB(); p != nil {
		return p, nil
	}
	return nil, errors.New(x.conn.Config.Name + " is not connected: connect it again to import")
}

func delimiterLabel(r rune) string {
	if r == '\t' {
		return "Tab"
	}
	return string(r)
}

// mapColumns maps the file's columns to the table's by name, ignoring
// case; for a new table, each becomes a column of the engine's type.
func (x *importState) mapColumns() {
	if x.file == nil {
		return
	}
	if x.obj == nil {
		x.newCols = make([]newColumn, len(x.file.Columns))
		for i, c := range x.file.Columns {
			x.newCols[i] = newColumn{keep: true, name: c.Name, typ: db.ColumnType(x.conn.Config.Engine, c.Type), fileColumn: c.Name}
		}
		return
	}
	if x.columns == nil {
		return
	}
	x.mapping = make([]string, len(x.file.Columns))
	for i, fc := range x.file.Columns {
		x.mapping[i] = skipColumn
		for _, c := range x.columns {
			if strings.EqualFold(strings.TrimSpace(fc.Name), c.Name) {
				x.mapping[i] = c.Name
			}
		}
	}
}

// plan is what the import writes: the columns it fills, by the index of
// the file's column that fills each, and the statement creating the
// table, "" for a table there.
func (x *importState) plan() (cols []db.Column, idx []int, create string, err error) {
	if x.file == nil {
		return nil, nil, "", errors.New("the file is not read yet")
	}
	if x.obj != nil {
		if why := x.columnsError(); why != "" {
			return nil, nil, "", errors.New("the table's columns could not be read: " + why)
		}
		if x.columns == nil {
			return nil, nil, "", errors.New("the table's columns are not read yet")
		}
		seen := map[string]bool{}
		for i, m := range x.mapping {
			if m == skipColumn || m == "" {
				continue
			}
			if seen[m] {
				return nil, nil, "", fmt.Errorf("the column %s is filled from two of the file's columns", m)
			}
			seen[m] = true
			for _, c := range x.columns {
				if c.Name == m {
					cols = append(cols, c)
					idx = append(idx, i)
				}
			}
		}
		if len(cols) == 0 {
			return nil, nil, "", errors.New("map at least one of the file's columns to a column of the table")
		}
		return cols, idx, "", nil
	}
	if strings.TrimSpace(x.table) == "" {
		return nil, nil, "", errors.New("name the new table")
	}
	var defs []db.NewColumn
	seen := map[string]bool{}
	for i, c := range x.newCols {
		if !c.keep {
			continue
		}
		name, typ := strings.TrimSpace(c.name), strings.TrimSpace(c.typ)
		if name == "" || typ == "" {
			return nil, nil, "", fmt.Errorf("the file's column %s needs a name and a type", c.fileColumn)
		}
		if seen[strings.ToLower(name)] {
			return nil, nil, "", fmt.Errorf("two columns are named %s", name)
		}
		seen[strings.ToLower(name)] = true
		defs = append(defs, db.NewColumn{Name: name, Type: typ})
		cols = append(cols, db.Column{Name: name, Type: typ})
		idx = append(idx, i)
	}
	if len(cols) == 0 {
		return nil, nil, "", errors.New("keep at least one column")
	}
	pool, err := x.pool()
	if err != nil {
		return nil, nil, "", err
	}
	return cols, idx, db.CreateTableSQL(pool.Dialect, x.schema, strings.TrimSpace(x.table), defs), nil
}

// targetName is the table the rows go into.
func (x *importState) targetName() string {
	if x.obj != nil {
		return x.obj.Name
	}
	return strings.TrimSpace(x.table)
}
