// Package modelview is the data model tab: a model's tables, its DDL for
// any engine, its comparison with a database or another model, and the
// migration making a database like it.
package modelview

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/datamodel"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/ui/designer"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Host is what the tab needs of the app.
type Host interface {
	host.Base
	ConnByID(id string) *connection.Conn
}

// Tab shows a data model of a project.
type Tab struct {
	h       Host
	Project *project.Project
	Path    string
	m       *datamodel.Model
	was     []byte // the file as read, which a save checks it still holds
	title   *ui.Signal[string]
	err     *ui.Signal[string]
	// rev counts the changes of the model, by which work begun on it
	// knows it is stale.
	rev *ui.Signal[int]

	table *ui.Signal[int]

	generating *ui.Signal[*generateForm]
	comparing  *ui.Signal[*compareForm]
	result     *ui.Signal[*comparison]

	// updating is set while the model is built from its source again.
	updating      *ui.Signal[bool]
	updateCancel  context.CancelFunc
	updateGen     int
	confirmUpdate *ui.Signal[bool]

	// form designs a table of the model: the table at editing, or a new
	// one at -1.
	form        *ui.Signal[*designer.TableForm]
	editing     *ui.Signal[int]
	confirmDrop *ui.Signal[bool]

	closeCtx    context.Context
	closeCancel context.CancelFunc
	closed      bool
}

// Open reads a model's file into a tab.
func Open(h Host, p *project.Project, path string) (*Tab, error) {
	m, was, err := datamodel.LoadFile(path)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Tab{
		h:             h,
		Project:       p,
		Path:          path,
		m:             m,
		was:           was,
		title:         ui.NewSignal(m.Name),
		err:           ui.NewSignal(""),
		rev:           ui.NewSignal(0),
		table:         ui.NewSignal(0),
		generating:    ui.NewSignal[*generateForm](nil),
		comparing:     ui.NewSignal[*compareForm](nil),
		result:        ui.NewSignal[*comparison](nil),
		updating:      ui.NewSignal(false),
		confirmUpdate: ui.NewSignal(false),
		form:          ui.NewSignal[*designer.TableForm](nil),
		editing:       ui.NewSignal(-1),
		confirmDrop:   ui.NewSignal(false),
		closeCtx:      ctx,
		closeCancel:   cancel,
	}, nil
}

func (t *Tab) Title() string { return t.title.Get() }

// Places are where the model is read from, its source; none without one.
func (t *Tab) Places() []connection.Place {
	t.rev.Get()
	cn := t.source()
	if cn == nil {
		return nil
	}
	return []connection.Place{cn.PlaceOf(t.m.Source.Database)}
}

func (t *Tab) Icon() *ui.SVG { return widgets.IconSchema }

// Connection is none: a model is a project's, not a connection's.
func (t *Tab) Connection() *connection.Conn { return nil }

func (t *Tab) CloseReason() string {
	r := t.result.Get()
	f := t.form.Get()
	switch {
	case r != nil && r.applying.Get():
		return "A migration is running. Closing stops it."
	case t.updating.Get():
		return "The model is updating from its source. Closing stops it."
	case f != nil && f.Changed():
		return "The table's changes are not saved to the model. Closing discards them."
	}
	return ""
}

func (t *Tab) Close() {
	t.closed = true
	t.cancelMigration()
	t.cancelUpdate()
	if t.closeCancel != nil {
		t.closeCancel()
		t.closeCancel = nil
	}
}

func (t *Tab) cancelMigration() {
	if r := t.result.Peek(); r != nil && r.cancel != nil {
		r.cancel()
		r.cancel = nil
	}
}

func (t *Tab) workContext(timeout time.Duration) (context.Context, context.CancelFunc) {
	parent := t.closeCtx
	if parent == nil {
		parent = context.Background()
	}
	return context.WithTimeout(parent, timeout)
}

func (t *Tab) cancelUpdate() {
	t.updateGen++
	if t.updateCancel != nil {
		t.updateCancel()
		t.updateCancel = nil
	}
	t.updating.Set(false)
}

// resetState clears transient dialogs, forms, and comparisons after the
// model's tables are replaced, cancelling any running migration first.
func (t *Tab) resetState() {
	t.cancelMigration()
	t.result.Set(nil)
	t.form.Set(nil)
	t.comparing.Set(nil)
	t.generating.Set(nil)
	t.editing.Set(-1)
	t.confirmDrop.Set(false)
	t.confirmUpdate.Set(false)
	t.clampTable()
}

func (t *Tab) clampTable() {
	t.table.Set(max(0, min(t.table.Peek(), len(t.m.Tables)-1)))
}

// Reload reads the model's file again, as changed outside the app.
func (t *Tab) Reload() {
	m, was, err := datamodel.LoadFile(t.Path)
	if err != nil {
		t.err.Set(err.Error())
		return
	}
	t.m, t.was = m, was
	t.err.Set("")
	t.title.Set(m.Name)
	t.rev.Set(t.rev.Peek() + 1)
	t.cancelUpdate()
	t.resetState()
}

// Rename names the model, its file moving to to, named after it.
func (t *Tab) Rename(name, to string) error {
	was := t.m.Name
	t.m.Name = name
	data, err := t.m.Move(t.Path, to, t.was)
	if data == nil {
		t.m.Name = was
		return err
	}
	t.Path, t.was = to, data
	t.title.Set(name)
	return err
}

// Moved follows the model's file, moved to path, as into another folder.
func (t *Tab) Moved(path string) { t.Path = path }

// save writes the model's file, unless it changed on disk since it was
// read.
func (t *Tab) save() error {
	data, err := t.m.Save(t.Path, t.was)
	if err != nil {
		return err
	}
	t.was = data
	return nil
}

// conns are the project's connections of an engine, or of its flavors.
func (t *Tab) conns(e db.Engine) []*connection.Conn {
	var out []*connection.Conn
	for _, cfg := range t.h.ProjectConfigs(t.Project) {
		if cn := t.h.ConnByID(cfg.ID); cn != nil && cfg.Engine.Base() == e.Base() {
			out = append(out, cn)
		}
	}
	return out
}

// whyNotUpdate says why Update cannot run, "" when it can.
func whyNotUpdate(updating, hasSource bool) string {
	switch {
	case updating:
		return "Updating the model…"
	case !hasSource:
		return "The model's connection is not in the project any more"
	}
	return ""
}

// source is the connection the model was built from, nil when it has
// none, or the project no longer does.
func (t *Tab) source() *connection.Conn {
	if t.m.Source == nil {
		return nil
	}
	return t.h.ConnByID(t.Project.Prefix + t.m.Source.Connection)
}

// update builds the model again from its source, keeping its name.
func (t *Tab) update() {
	cn := t.source()
	if cn == nil || t.updating.Peek() || t.closed {
		return
	}
	if cn.Config.Engine.Base() != t.m.Engine.Base() {
		t.err.Set(fmt.Sprintf("%s is a %s connection now, and the model is of %s.", cn.Config.Name, cn.Config.Engine.Label(), t.m.Engine.Label()))
		return
	}
	src := *t.m.Source
	rev := t.rev.Peek()
	t.updateGen++
	gen := t.updateGen
	t.updating.Set(true)
	t.err.Set("")
	t.h.Connect(cn, func() {
		if t.closed || t.updateGen != gen {
			return
		}
		if cn.Status != connection.StatusConnected {
			t.updating.Set(false)
			t.err.Set("Could not connect to " + cn.Config.Name + ": " + cn.Err)
			return
		}
		pool := cn.PoolFor(src.Database)
		ctx, cancel := t.workContext(5 * time.Minute)
		t.updateCancel = cancel
		host.BackgroundResetOnPanic(t.h, func() {
			if t.closed || t.updateGen != gen {
				return
			}
			t.updateCancel = nil
			t.updating.Set(false)
		}, func() func() {
			defer cancel()
			var tables []db.TableDesign
			var notes []string
			d, err := pool(ctx)
			if err == nil {
				tables, notes, err = datamodel.Build(ctx, d, src.Schema, nil, nil)
			}
			return func() {
				if t.closed || t.updateGen != gen {
					return
				}
				t.updateCancel = nil
				t.updating.Set(false)
				if err != nil {
					t.err.Set("Could not read " + src.Schema + ": " + err.Error())
					return
				}
				if t.rev.Peek() != rev {
					t.err.Set("The model changed while it was updating: update again.")
					return
				}
				was := t.m.Tables
				t.m.Tables = tables
				if err := t.save(); err != nil {
					t.m.Tables = was
					t.err.Set("Could not save the model: " + err.Error())
					return
				}
				t.rev.Set(t.rev.Peek() + 1)
				t.resetState()
				msg := "The model holds " + src.Schema + "'s tables as they are now."
				if len(notes) > 0 {
					msg += " " + strings.Join(notes, " ")
				}
				t.h.Toast(msg, "", nil)
			}
		})
	})
}

func (t *Tab) View() {
	muted := widgets.MutedColor()
	ui.Column().Style(style.Grow(1)).Children(func() {
		widgets.Bar("Data model", func() {
			widgets.BarTitle(func() {
				ui.Icon(widgets.IconSchema).Style(style.TextColor(muted), style.FontSize(widgets.IconMedium))
				ui.Text(t.title).Style(style.FontWeight(style.Bold), style.SingleLine(true))
				ui.Text(func() string {
					t.rev.Get()
					about := fmt.Sprintf("%s · %d table%s", t.m.Engine.Label(), len(t.m.Tables), widgets.Plural(len(t.m.Tables)))
					if s := t.m.Source; s != nil {
						about += " · from " + s.Connection + ", " + s.Schema
					}
					return about
				}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(muted), style.SingleLine(true), style.Shrink(1))
			})
			ui.Spacer()
			ui.Show(func() bool {
				t.rev.Get()
				return t.m.Source != nil
			}, func() {
				whyNot := func() string {
					t.rev.Get()
					return whyNotUpdate(t.updating.Get(), t.source() != nil)
				}
				widgets.DelayedSpinner(t.updating, "Updating the model", 14)
				widgets.OnClick(
					widgets.ToolButton(widgets.IconRefresh, "Update", "Read the model's tables again from the schema it was built from"),
					whyNot,
					func() { t.confirmUpdate.Set(true) },
				)
			})
			widgets.ToolButton(widgets.IconCode, "Generate DDL…", "Write the statements making the model's tables, for any engine").OnClick(func() {
				t.generating.Set(newGenerateForm(t))
			})
			widgets.ToolButton(widgets.IconCompare, "Compare…", "Compare the model with a database or another model").OnClick(func() {
				t.comparing.Set(newCompareForm(t))
			})
		})
		ui.Show(func() bool { return t.err.Get() != "" }, func() {
			ui.Row().Style(style.Padding(widgets.PadBarY, widgets.PadBarX), style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				ui.Text(t.err).Style(style.TextColor(style.Palette.Danger), style.Grow(1), style.Shrink(1)).Selectable()
				ui.Button("Reload").OnClick(func() {
					t.Reload()
				})
			})
		})
		ui.DynamicOn(t.result.Get, func(r *comparison) {
			if r != nil {
				t.comparisonView(r)
			} else {
				t.tablesView()
			}
		})
	})
	ui.DynamicOn(t.generating.Get, func(f *generateForm) {
		if f != nil {
			t.generateView(f)
		}
	})
	ui.DynamicOn(t.comparing.Get, func(f *compareForm) {
		if f != nil {
			t.compareView(f)
		}
	})
	t.confirmUpdateView()
	t.confirmDropView()
}

func (t *Tab) confirmUpdateView() {
	ui.Watch(func() bool {
		t.rev.Get()
		return t.confirmUpdate.Get() && t.m.Source == nil
	}, func(stale, _ bool) {
		if stale {
			t.confirmUpdate.Set(false)
		}
	})
	widgets.EnvModal(t.confirmUpdate, func() *db.Config {
		t.rev.Get()
		cn := t.source()
		if cn == nil {
			return nil
		}
		t.h.TrackConn(cn)
		return &cn.Config
	}, widgets.DialogSmall, func() {
		s := t.m.Source
		if s == nil {
			return
		}
		ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle("Update the model?")
			ui.Text("Its tables are read again from " + s.Connection + ", " + s.Schema + ", in place of those it holds.")
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
				ui.Spacer()
				ui.Button("Cancel").OnClick(func() {
					t.confirmUpdate.Set(false)
				})
				widgets.OnConfirm(ui.PrimaryButton("Update"), func() {
					t.confirmUpdate.Set(false)
					t.update()
				})
			})
		})
	})
}
