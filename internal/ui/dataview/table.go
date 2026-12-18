package dataview

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/designer"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/er"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	PageData      = host.TablePageData
	PageStructure = host.TablePageStructure
	PageDDL       = host.TablePageDDL
	pageDiagram   = host.TablePageDiagram
)

// TableTab shows a table's rows, structure and definition.
type TableTab struct {
	a        Host
	Conn     *connection.Conn
	Database string
	Object   db.Object
	Page     *ui.Signal[int]

	// view is the Data page.
	view *Viewer
	// ending is set while a COMMIT or ROLLBACK is on its way.
	ending *ui.Signal[bool]
	// diagram is the Diagram page, read when first shown.
	diagram *er.Tab
	host.SessionTxState
	closed    bool
	closeDone chan struct{}

	columns []db.Column
	indexes []db.Index
	fks     []db.ForeignKey
	// idxErr and fkErr are the failed reads of indexes and foreign keys.
	idxErr  string
	fkErr   string
	ddl     *ui.Signal[string]
	ddlArea editor.CodeArea
	metaErr string
	metaGen int
	metaVer *ui.Signal[uint64]

	// design is the table form, while the structure is being changed.
	design        *ui.Signal[*designer.Designer]
	readingDesign *ui.Signal[bool]
}

func NewTableTab(a Host, cn *connection.Conn, database string, obj db.Object, page int) *TableTab {
	return NewTableTabWith(a, cn, database, obj, page, TableState{})
}

// NewTableTabWith opens a table's tab showing its rows as st does, as a
// tab restored from the last run.
func NewTableTabWith(a Host, cn *connection.Conn, database string, obj db.Object, page int, st TableState) *TableTab {
	t := &TableTab{
		a:             a,
		Conn:          cn,
		Database:      database,
		Object:        obj,
		Page:          ui.NewSignal(page),
		ending:        ui.NewSignal(false),
		ddl:           ui.NewSignal(""),
		metaVer:       ui.NewSignal[uint64](0),
		design:        ui.NewSignal[*designer.Designer](nil),
		readingDesign: ui.NewSignal(false),
	}
	t.view = NewViewer(a, ViewerSource{
		Keys:         func() bool { return a.KeysTo(t) },
		Conn:         cn,
		Database:     database,
		Statement:    "SELECT * FROM " + db.QualifiedName(db.DialectOf(cn.Config.Engine), obj.Schema, obj.Name),
		Reads:        true,
		Table:        &t.Object,
		Session:      t.Session,
		AdoptSession: func() func(*db.Session) bool { return t.Adopter(t.a, false) },
		TxChanged:    t.setTx,
		Logged:       t.LogRan,
		TxOwner:      t.TxOwner,
		Bars:         t.txBar,
		ShowDDL:      func() { t.Page.Set(PageDDL) },
	})
	t.view.restore(st)
	// The rows wait for the columns, to be ordered by the primary key.
	t.loadMeta(t.view.reload)
	return t
}

func (t *TableTab) Title() string { return t.Object.Name }

func (t *TableTab) Connection() *connection.Conn { return t.Conn }

func (t *TableTab) Icon() *ui.SVG { return widgets.IconTable }

// RowsHeld is the rows of the table read so far.
func (t *TableTab) RowsHeld() int { return t.view.RowsHeld() }

func (t *TableTab) Places() []connection.Place { return []connection.Place{t.Conn.PlaceOf(t.Database)} }

func (t *TableTab) CloseReason() string {
	d := t.design.Get()
	switch {
	case d != nil && d.Changed():
		return "The changes to " + t.Object.Name + "'s structure have not been applied. Closing discards them."
	case t.view.PendingCount() > 0:
		return fmt.Sprintf("%s to %s not applied. Closing discards them.", widgets.Count(t.view.PendingCount(), "change"), t.Object.Name)
	case t.Tx != db.TxNone:
		return "A transaction is open on this table's session. Closing rolls it back."
	}
	return ""
}

// Close ends the tab's work: fields are read on the main thread, what may
// block runs on another goroutine.
func (t *TableTab) Close() {
	if t.closed {
		return
	}
	t.closed = true
	closeCursor, sess, name := t.view.Release(), t.CloseSession(), t.Title()
	if d := t.design.Peek(); d != nil {
		d.Cancel()
	}
	if t.Tx != db.TxNone {
		t.a.Record(&t.Conn.Config, audit.Event{Kind: audit.KindStatement, Database: t.Database, Statement: "ROLLBACK", Detail: "the tab closed with its transaction open"})
	}
	done := make(chan struct{})
	t.closeDone = done
	go func() {
		defer close(done)
		defer host.RecoverBackground(t.a.Post, t.a.ShowReport, nil)
		closeCursor()
		if sess != nil {
			host.CloseSession(t.a, name, sess)
		}
	}()
}

// CloseDone is closed once Close's background session and cursor cleanup
// finishes; nil before Close is called.
func (t *TableTab) CloseDone() <-chan struct{} { return t.closeDone }

func (t *TableTab) loadMeta(then func()) {
	cn, database, obj := t.Conn, t.Database, t.Object
	t.metaGen++
	gen := t.metaGen
	poolOf := cn.PoolFor(database) // read on the main thread
	t.a.Background(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		d, err := poolOf(ctx)
		var cols []db.Column
		var ixs []db.Index
		var fks []db.ForeignKey
		var ddl string
		var idxErr, fkErr error
		if err == nil {
			cols, err = d.Dialect.Columns(ctx, d.Catalog(), obj.Schema, obj.Name)
		}
		if err == nil {
			ixs, idxErr = d.Dialect.Indexes(ctx, d.Catalog(), obj.Schema, obj.Name)
			fks, fkErr = d.Dialect.ForeignKeys(ctx, d.Catalog(), obj.Schema, obj.Name)
			var derr error
			ddl, derr = d.Dialect.DDL(ctx, d.Catalog(), obj.Schema, obj)
			if derr != nil {
				ddl = sqltext.LineComment(derr.Error())
			}
		}
		return func() {
			if t.closed || gen != t.metaGen {
				return
			}
			if err != nil {
				t.metaErr = err.Error()
			} else {
				t.columns, t.indexes, t.fks = cols, ixs, fks
				t.ddl.Set(ddl)
				t.idxErr, t.fkErr = errText(idxErr), errText(fkErr)
				t.view.fkErr = t.fkErr
				cn.Columns[connection.ObjectKey{Database: database, Schema: obj.Schema, Name: obj.Name}] = cols
				t.view.source.Statement = db.TableSelectSQL(d.Dialect, obj.Schema, obj.Name, cols)
				t.view.SetColumns(cols, fks)
			}
			t.metaVer.Set(t.metaVer.Peek() + 1)
			if then != nil {
				then()
			}
		}
	})
}

// endOpenTx commits or rolls back the open transaction, when one is open
// that can: a failed one only rolls back, none ends while the tab is
// busy, and another session's is refused.
func (t *TableTab) endOpenTx(commit bool) {
	if t.RefuseEndInside(t.a, commit) {
		return
	}
	if t.Tx == db.TxNone || t.Busy() || commit && t.Tx != db.TxOpen {
		return
	}
	t.endTx(commit)
}

func (t *TableTab) endTx(commit bool) {
	sess, cfg, database := t.Session(), t.Conn.Config, t.Database
	if sess == nil || t.ending.Peek() {
		return
	}
	t.ending.Set(true)
	go func() {
		defer host.RecoverBackground(t.a.Post, t.a.ShowReport, t.endTxStopped)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var err error
		start := time.Now()
		stmt := "COMMIT"
		if commit {
			err = sess.Commit(ctx)
		} else {
			stmt = "ROLLBACK"
			err = sess.Rollback(ctx)
		}
		// A stale tab's COMMIT or ROLLBACK the connection refused was never
		// sent: it is said, not audited.
		title, notEnded, refused := host.NotEnded(err, commit)
		if !refused {
			t.a.RecordRun(cfg, audit.KindStatement, database, stmt, -1, time.Since(start), err)
		}
		own, inside := host.SessionTx(sess)
		t.a.Post(func() {
			t.ending.Set(false)
			t.setTx(own, inside)
			told := t.TellFinishTx(err)
			if t.closed {
				return
			}
			if told {
				if err != nil {
					t.RequestReload()
					return
				}
			} else if refused {
				t.a.ShowError(title, notEnded)
			} else if err != nil {
				t.a.ShowReport(widgets.ErrorReportOf("Could not end the transaction", err))
			}
			t.RequestReload()
		})
	}()
}

// noSavepointsText says why changes are not applied in an open
// transaction on an engine without savepoints: a failed one would abort
// the whole transaction, the tab's own or, when inside is set, owner's.
func noSavepointsText(engine, owner string, inside bool) string {
	why := engine + " has no savepoints, so a failed change could not be undone on its own and would abort the whole transaction"
	if inside {
		return fmt.Sprintf("%s, which is %s's: commit or roll it back there first.", why, host.TxOwnerName(owner))
	}
	return why + ": commit or roll back this tab's transaction first."
}

// RequestReload reads the Data page's rows again, once the user agrees to
// drop the pending changes, if any.
func (t *TableTab) RequestReload() { t.view.RequestReload() }

// tableHistoryKey names a table among its project's recent filters, row
// colors and virtual keys, for its table tab and the query results read
// from it alike.
func tableHistoryKey(cn *connection.Conn, obj db.Object) string {
	return strings.TrimPrefix(cn.Config.ID, cn.Project.Prefix) + "/" + obj.Schema + "." + obj.Name
}

// txBar says what the bar's Commit and Roll Back cannot of the session's
// transaction (SessionTxState.Notice).
func (t *TableTab) txBar() {
	ui.DynamicOn(func() string {
		t.a.TrackConn(t.Conn)
		return t.Conn.Config.Name
	}, func(name string) {
		t.Notice(name)
	})
}

func (t *TableTab) View() {
	c := ui.Current()
	a := t.a

	forwardEditorFocus := func() bool {
		if t.Page.Peek() == PageData && a.KeysTo(t) {
			// The tab chosen by its key: its rows take the keys.
			a.RequestFocus(host.FocusResults)
			return true
		}
		return false
	}
	host.OnFocusTarget(a, host.FocusEditor, forwardEditorFocus)
	if req := ui.Untrack(a.FocusRequest); req.Seq != 0 && req.Target == host.FocusEditor {
		c.Post(func() {
			if cur := ui.Untrack(a.FocusRequest); cur.Seq == req.Seq && forwardEditorFocus() {
				a.ClearFocus(req.Seq)
			}
		})
	}

	keysToTab := func() bool { return a.KeysTo(t) }
	keymap.OnWhen(keymap.Commit, keysToTab, func() {
		t.endOpenTx(true)
	})
	keymap.OnWhen(keymap.Rollback, keysToTab, func() {
		t.endOpenTx(false)
	})

	ui.Column().Style(s.Grow(1)).Children(func() {
		widgets.Bar("Table", func() {
			// First, where the eye lands and nearest the navigator the
			// pointer came from: what the tab shows of the table. Its name,
			// which the tab's title says already, ends the bar.
			ui.Segmented(t.Page, "Data", "Structure", "DDL", "Diagram").Label("Table page")
			ui.Spacer()
			widgets.BarTitle(func() {
				ic := widgets.IconTable
				if t.Object.Kind != db.KindTable {
					ic = widgets.IconView
				}
				ui.Icon(ic).Style(s.TextColor(widgets.MutedColor()), s.FontSize(widgets.IconMedium))
				ui.Text(t.Object.Schema+"."+t.Object.Name).Style(s.TextColor(widgets.MutedColor()), s.SingleLine(true), s.Shrink(1))
				if t.Object.Engine != "" {
					ui.Badge(t.Object.Engine)
				}
				widgets.EnvBadgeForSafety(host.ConnConfig(a, t.Conn))
			})
			showTx := func() bool {
				a.TrackConn(t.Conn)
				return t.InTx() || t.Conn.Config.Engine.Transactions() && t.Conn.Config.ManualCommit()
			}
			ui.Show(showTx, func() {
				ui.Divider().Style(s.Margin(0, 4))
			})
			t.EndButtons(&t.Conn.Config, t.busyWhy, t.endOpenTx)
		})
		ui.DynamicOn(t.Page.Get, func(page int) {
			switch page {
			case PageData:
				t.view.View()
			case PageStructure:
				t.structureView()
			case PageDDL:
				t.ddlView(a)
			case pageDiagram:
				if t.diagram == nil {
					t.diagram = er.NewTableDiagram(a, t.Conn, t.Database, t.Object)
				}
				t.diagram.View()
			}
		})
	})
}

func (t *TableTab) structureView() {
	ui.Dynamic(func() {
		if d := t.design.Get(); d != nil {
			d.View()
			return
		}
		t.metaVer.Get()
		if t.metaErr != "" {
			ui.Text(t.metaErr).Style(s.TextColor(s.Palette.Danger), s.Padding(widgets.Pad(widgets.SpaceMD)))
			return
		}
		if t.Object.Kind == db.KindTable {
			widgets.Bar("Structure", func() {
				why := func() string { return t.editBlocked() }
				b := widgets.ToolButton(widgets.IconPencil, "Edit Structure", "Change the columns, keys, indexes and checks")
				widgets.OnClick(b, why, t.editStructure)
				ui.Show(func() bool { return why() != "" }, func() {
					ui.Text(why).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
				})
			})
		}
		ui.ScrollView().Style(s.Grow(1)).Children(func() {
			ui.Column().Style(s.Padding(widgets.Pad(widgets.SpaceMD, widgets.SpaceLG)), s.Gap(widgets.Space(widgets.SpaceLG))).Children(func() {
				section := func(title string, n int) {
					ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Center)).Children(func() {
						widgets.SectionHeading(title, widgets.HeadingSection)
						ui.Badge(fmt.Sprint(n))
					})
				}
				failed := func(title, note, err string) {
					ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Center)).Children(func() {
						widgets.SectionHeading(title, widgets.HeadingSection)
						ui.Text(note).Style(s.TextColor(widgets.MutedColor())).Tooltip(err)
					})
				}
				section("Columns", len(t.columns))
				cols := []ui.TableColumn{
					{Title: "", ID: "k", Width: 28, Fixed: true},
					{Title: "Name", Width: 200},
					{Title: "Type", Width: 200},
					{Title: "Null", Width: 90},
					{Title: "Default", Width: 220},
					{Title: "Comment"},
				}
				rows := make([]int, len(t.columns))
				for i := range rows {
					rows[i] = i
				}
				ui.Table(rows, func(i int) int { return i }, cols, func(r, col int) {
					cl := t.columns[r]
					switch col {
					case 0:
						if cl.PrimaryKey {
							ui.Icon(widgets.IconKey).Style(s.TextColor(s.Palette.Warning), s.FontSize(widgets.IconSmall))
						}
					case 1:
						ui.Text(cl.Name).Style(s.FontWeight(s.Bold), s.SingleLine(true))
					case 2:
						ui.Text(cl.Type).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), s.SingleLine(true))
					case 3:
						if cl.Nullable {
							ui.Text("yes").Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
						} else {
							ui.Text("NOT NULL").Style(widgets.FontSize(widgets.TextSmall), s.SingleLine(true))
						}
					case 4:
						if cl.HasDefault {
							ui.Text(cl.Default).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), s.SingleLine(true))
						}
					case 5:
						ui.Text(cl.Comment).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.SingleLine(true))
					}
				}).Style(s.Height(float32(min(len(t.columns), 16)*34 + 40))).Label("Columns")
				if t.idxErr != "" {
					failed("Indexes", "Couldn't read indexes", t.idxErr)
				} else {
					section("Indexes", len(t.indexes))
				}
				for _, ix := range t.indexes {
					ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
						switch {
						case ix.Primary:
							ui.Badge("PRIMARY")
						case ix.Unique:
							ui.Badge("UNIQUE")
						}
						ui.Text(ix.Name).Style(s.FontWeight(s.Bold))
						ui.Text(strings.Join(ix.Columns, ", ")).Style(s.TextColor(widgets.MutedColor()))
					})
					if ix.Definition != "" {
						ui.Text(ix.Definition).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor())).Selectable()
					}
				}
				if t.fkErr != "" {
					failed("Foreign keys", "Couldn't read foreign keys", t.fkErr)
				} else if r, ok := db.SQL(t.Conn.Config.Engine); len(t.fks) > 0 || !ok || r.HasForeignKeys() {
					section("Foreign keys", len(t.fks))
				}
				for _, fk := range t.fks {
					f := fk
					ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
						ui.Text(strings.Join(f.Columns, ", ")).Style(s.FontWeight(s.Bold))
						ui.Text("→")
						ui.Link(f.RefSchema+"."+f.RefTable, "").OnClick(func() {
							t.view.openRef(f)
						})
						ui.Text("(" + strings.Join(f.RefColumns, ", ") + ")").Style(s.TextColor(widgets.MutedColor()))
					})
				}
			})
		})
	})
}

func (t *TableTab) ddlView(a Host) {
	widgets.Bar("Definition", func() {
		widgets.ToolButton(widgets.IconCopy, "Copy", "Copy the definition").OnClick(func() {
			a.WriteClipboard(t.ddl.Peek())
		})
		widgets.ToolButton(widgets.IconCode, "Open in Editor", "Open the definition in a SQL editor").OnClick(func() {
			a.NewQueryTab(t.Conn, t.Database, t.ddl.Peek())
		})
	})
	ui.Show(func() bool {
		t.metaVer.Get()
		return t.ddl.Get() != "" || t.metaErr != ""
	}, func() {
		area := &t.ddlArea
		area.Label, area.Language, area.Dialect = "Definition", editor.LanguageSQL, db.LexDialect(t.Conn.Config.Engine)
		area.ReadOnly, area.NoBorder = true, true
		area.View(t.ddl).Style(s.Grow(1))
	})
}

// SyncSettings applies updated user settings to the table's grid.
func (t *TableTab) SyncSettings() {
	t.view.SyncSettings()
}

// editBlocked says why the structure cannot be changed now, "" when it
// can.
func (t *TableTab) editBlocked() string {
	t.a.TrackConn(t.Conn)
	t.view.grid.editVer.Get()
	switch {
	case t.Conn.Config.ReadOnly:
		return "The connection is read-only."
	case t.view.grid.edits.count() > 0:
		return "Apply or discard the changes to the rows first."
	case t.InTx():
		// The change would wait on the locks the transaction holds.
		return "End the open transaction first."
	}
	return ""
}

// editStructure reads the table's design and opens the table form on it.
func (t *TableTab) editStructure() {
	if t.readingDesign.Peek() || t.editBlocked() != "" {
		return
	}
	t.readingDesign.Set(true)
	poolOf, obj := t.Conn.PoolFor(t.Database), t.Object
	host.BackgroundResetOnPanic(t.a, func() { t.readingDesign.Set(false) }, func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		d, err := poolOf(ctx)
		var design db.TableDesign
		if err == nil {
			design, err = db.ReadTableDesign(ctx, d, obj)
		}
		return func() {
			t.readingDesign.Set(false)
			if t.closed {
				return
			}
			if err != nil {
				t.a.ShowReport(widgets.ErrorReportOf("Could not read the structure of "+obj.Name, err))
				return
			}
			t.design.Set(designer.New(t.a, t.Conn, t.Database, &design, design, t.structureChanged))
		}
	})
}

// structureChanged opens the table again as it now is: its rows and
// structure, under its new name if it has one.
func (t *TableTab) structureChanged(made db.TableDesign) {
	obj := t.Object
	obj.Name, obj.Comment = made.Name, made.Comment
	t.a.ReplaceTab(t, NewTableTab(t.a, t.Conn, t.Database, obj, PageStructure))
	t.a.Toast("Changed the structure of "+made.Name, "", nil)
}

// errText is the error's text, "" for nil.
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
