package redis

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/redact"
	"dgopher/internal/safety"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// What a bulk dialog does with keys.
type bulkKind int

const (
	bulkDelete bulkKind = iota
	bulkExport
	bulkImport
)

// sampleKeys is how many keys a count names.
const sampleKeys = 5

// bulkDialog deletes or exports the keys matching a pattern, or imports
// keys from a file.
type bulkDialog struct {
	open    bool
	kind    bulkKind
	pattern string
	path    string
	replace bool // an import replaces the keys there already

	// counted is the pattern count and sample are of.
	counted string
	count   int64
	sample  []string
	dumps   []db.KeyDump // an import's keys, read from path

	running bool
	cancel  context.CancelFunc
	done    int64
	err     string
	result  string
	dismiss widgets.DismissGuard
}

// inputs are what the user set in the dialog (widgets.DismissGuard).
func (b *bulkDialog) inputs() any {
	return struct {
		pattern, path string
		replace       bool
	}{b.pattern, b.path, b.replace}
}

func (r *Tab) openBulk(kind bulkKind) {
	pattern := cmp.Or(r.pattern, "*")
	r.bulk = &bulkDialog{open: true, kind: kind, pattern: pattern}
	if kind == bulkImport {
		r.chooseImport(r.bulk)
	}
}

// background runs work with a cancel the dialog offers, then its result
// on the UI thread. job, when set, says what the work does and what
// stopping it loses, for quitting and disconnecting to list and stop it
// (Host.StartJob).
func (r *Tab) background(b *bulkDialog, job string, work func(ctx context.Context) func()) {
	ctx, cancel := context.WithCancel(context.Background())
	b.running, b.cancel, b.done, b.err, b.result = true, cancel, 0, "", ""
	b.dismiss.Used()
	// A panic: the app shows it, and the dialog stops waiting.
	stopped := func() { b.running, b.cancel, b.err = false, nil, "It stopped on an internal error." }
	run := func() func() {
		defer cancel()
		then := work(ctx)
		return func() {
			b.running, b.cancel = false, nil
			then()
		}
	}
	if job == "" {
		host.BackgroundResetOnPanic(r.a, stopped, run)
	} else {
		host.RunJob(r.a, r.conn, job, cancel, stopped, run)
	}
}

// countKeys counts the keys matching the pattern, naming a few.
func (r *Tab) countKeys(b *bulkDialog) {
	kv, cfg, pattern := r.conn.KV(), r.conn.Config, b.pattern
	if kv == nil {
		b.err = cfg.Name + " is not connected."
		return
	}
	r.background(b, "", func(ctx context.Context) func() {
		n, sample, err := kv.CountMatching(ctx, pattern, sampleKeys)
		return func() {
			if err != nil {
				b.err = err.Error()
				return
			}
			b.counted, b.count, b.sample = pattern, n, sample
		}
	})
}

// deleteKeys deletes the keys matching the pattern counted, once the
// policy and the user agree.
func (r *Tab) deleteKeys(b *bulkDialog) {
	cfg := r.conn.Config
	pattern, n := b.counted, b.count
	v := safety.ReviewRedis(&cfg, r.conn.KV(), []string{"UNLINK", pattern})
	// Always asked: the keys are many, and counted a moment ago.
	v.Confirm, v.TypeName = true, v.TypeName || cfg.Env == db.Production
	v.Reasons = append([]string{fmt.Sprintf("Deletes the %s keys matching %s, and any matching by then.", widgets.HumanCount(n), pattern)}, v.Reasons...)
	if pattern == "*" {
		v.Reasons = append(v.Reasons, "The pattern matches every key of the database.")
	}
	preview := "UNLINK each key matching " + pattern + "\n\n" + strings.Join(b.sample, "\n")
	logged := "UNLINK keys matching " + pattern
	refused := func(why string) { b.err = why }
	run := func() {
		kv, cfg := r.conn.KV(), r.conn.Config
		if kv == nil {
			b.err = cfg.Name + " is not connected."
			return
		}
		if r.refuseIfBlocked(safety.ReviewRedis(&cfg, kv, []string{"UNLINK", pattern}), logged, refused) {
			return
		}
		job := fmt.Sprintf("Deleting the keys matching %s on %s: stopping it keeps the deletions made so far.", pattern, cfg.Name)
		r.background(b, job, func(ctx context.Context) func() {
			start := time.Now()
			gone, err := kv.DeleteMatching(ctx, pattern, func(n int64) { r.a.Post(func() { b.done = n }) })
			r.a.RecordRun(cfg, audit.KindCommand, cfg.Database, "UNLINK each key matching "+pattern, gone, time.Since(start), err)
			return func() {
				b.counted = ""
				r.selected = ""
				r.rescan()
				r.notifyBulk(start, "Keys deleted", "Delete failed", gone, err, "")
				if err != nil {
					b.err = bulkFailure(err, "deleted", gone)
					return
				}
				b.result = "Deleted " + widgets.HumanCount(gone) + " keys."
			}
		})
	}
	r.guardedRun(guardedCommand{
		verdict: v,
		logged:  logged,
		refused: refused,
		title:   fmt.Sprintf("Delete %s keys from %s?", widgets.HumanCount(n), cfg.Name),
		action:  "Delete",
		preview: preview,
		run:     run,
	})
}

// chooseExport asks where the export goes, then writes it.
func (r *Tab) chooseExport(b *bulkDialog) {
	name := strings.NewReplacer("/", "_", " ", "_").Replace(r.conn.Config.Name) + "-keys.jsonl"
	widgets.ChooseSavePath(host.FileDialog(r.a), mygo.SaveDialogOptions{Title: "Export Keys", DefaultPath: name}, func(path string) {
		b.path = path
		r.exportKeys(b)
	})
}

func (r *Tab) exportKeys(b *bulkDialog) {
	kv, cfg, pattern, path := r.conn.KV(), r.conn.Config, b.pattern, b.path
	if kv == nil {
		b.err = cfg.Name + " is not connected."
		return
	}
	job := fmt.Sprintf("Exporting the keys matching %s of %s: stopping it removes the file it is writing.", pattern, cfg.Name)
	r.background(b, job, func(ctx context.Context) func() {
		start := time.Now()
		written, skipped, err := exportTo(ctx, kv, pattern, path, func(n int64) { r.a.Post(func() { b.done = n }) })
		r.a.RecordRun(cfg, audit.KindExport, cfg.Database, "keys matching "+pattern+" to "+path, written, time.Since(start), err)
		return func() {
			r.notifyBulk(start, "Keys exported", "Export failed", written, err, filepath.Base(path))
			if err != nil {
				b.err = err.Error()
				return
			}
			b.result = fmt.Sprintf("Exported %s keys to %s.", widgets.HumanCount(written), filepath.Base(path))
			if skipped > 0 {
				b.result += fmt.Sprintf(" %s of a module's types were passed over.", widgets.HumanCount(skipped))
			}
		}
	})
}

// exportTo writes the keys into a file, which is removed when the export
// fails: half an export would import as if it were whole.
func exportTo(ctx context.Context, kv *db.KV, pattern, path string, progress func(int64)) (written, skipped int64, err error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, 0, err
	}
	w := bufio.NewWriter(f)
	written, skipped, err = kv.ExportKeys(ctx, pattern, w, progress)
	if err == nil {
		err = w.Flush()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
		if ctx.Err() != nil {
			err = errors.New("cancelled")
		}
	}
	return written, skipped, err
}

// chooseImport asks for the file of keys, then reads it.
func (r *Tab) chooseImport(b *bulkDialog) {
	widgets.ChoosePath(host.FileDialog(r.a), mygo.OpenDialogOptions{Title: "Import Keys"}, func(path string) { r.readImport(b, path) })
}

func (r *Tab) readImport(b *bulkDialog, path string) {
	b.path, b.dumps = path, nil
	r.background(b, "", func(context.Context) func() {
		f, err := os.Open(path)
		var dumps []db.KeyDump
		if err == nil {
			dumps, err = db.ReadKeyDumps(f)
			f.Close()
		}
		return func() {
			if err != nil {
				b.err = err.Error()
				return
			}
			b.dumps = dumps
		}
	})
}

// reviewImportCommands checks every distinct command kind an import runs.
func reviewImportCommands(cfg *db.Config, kv *db.KV, dumps []db.KeyDump, replace bool) (v safety.Verdict, kinds []string, logged string) {
	for _, d := range dumps {
		for _, args := range db.ImportCommands(d, replace) {
			if slices.Contains(kinds, args[0]) {
				continue
			}
			kinds = append(kinds, args[0])
			cv := safety.ReviewRedis(cfg, kv, args)
			if cv.Blocked != "" {
				return cv, kinds, redact.Redis(args)
			}
			v.Add(cv)
		}
	}
	return v, kinds, logged
}

// importKeys writes the file's keys, once the policy and, where it asks,
// the user agree.
func (r *Tab) importKeys(b *bulkDialog) {
	cfg := r.conn.Config
	// Every kind of command the import runs, as the policy weighs them.
	v, kinds, logged := reviewImportCommands(&cfg, r.conn.KV(), b.dumps, b.replace)
	if b.replace {
		v.Confirm = true
		v.Reasons = append(v.Reasons, "Keys there already are deleted, then written as the file holds them.")
	}
	dumps, replace, path := b.dumps, b.replace, b.path
	refused := func(why string) { b.err = why }
	run := func() {
		kv, cfg := r.conn.KV(), r.conn.Config
		if kv == nil {
			b.err = cfg.Name + " is not connected."
			return
		}
		if rv, _, blockedCmd := reviewImportCommands(&cfg, kv, dumps, replace); r.refuseIfBlocked(rv, blockedCmd, refused) {
			return
		}
		job := fmt.Sprintf("Importing the keys of %s into %s: stopping it keeps the keys written so far.", filepath.Base(path), cfg.Name)
		r.background(b, job, func(ctx context.Context) func() {
			start := time.Now()
			written, skipped, err := kv.ImportKeys(ctx, dumps, replace, func(n int64) { r.a.Post(func() { b.done = n }) })
			r.a.RecordRun(cfg, audit.KindImport, cfg.Database, "keys from "+path, written, time.Since(start), err)
			return func() {
				r.rescan()
				r.notifyBulk(start, "Keys imported", "Import failed", written, err, filepath.Base(path))
				if err != nil {
					b.err = bulkFailure(err, "written", written)
					return
				}
				b.result = fmt.Sprintf("Imported %s keys.", widgets.HumanCount(written))
				if skipped > 0 {
					b.result += fmt.Sprintf(" %s there already were left as they were.", widgets.HumanCount(skipped))
				}
			}
		})
	}
	r.guardedRun(guardedCommand{
		verdict: v,
		logged:  logged,
		refused: refused,
		title:   fmt.Sprintf("Import %s keys into %s?", widgets.HumanCount(int64(len(dumps))), cfg.Name),
		action:  "Import",
		preview: strings.Join(kinds, ", ") + " from " + path,
		run:     run,
	})
}

func (r *Tab) bulkView(c *ui.Context) {
	b := r.bulk
	if b == nil {
		return
	}
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	ro := r.conn.Config.ReadOnly
	dlg := widgets.Modal(c, &b.open, widgets.DialogMedium, func() {
		ui.Column(c).Gap(12).Children(func() {
			title := map[bulkKind]string{bulkDelete: "Delete Keys", bulkExport: "Export Keys", bulkImport: "Import Keys"}[b.kind]
			widgets.DialogTitle(c, title+" · "+r.conn.Config.Name)
			ui.Form(c, func() {
				if b.kind != bulkImport {
					ui.Field(c, "Matching", func() {
						if ui.TextInput(c, &b.pattern).Font(widgets.MonoFont).Label("Pattern").Disabled(b.running).Changed() {
							b.counted = ""
						}
					}).Description("A glob, as SCAN takes: * any characters, ? one, [abc] one of them.")
				} else {
					ui.Field(c, "File", func() {
						ui.Row(c).Gap(6).Children(func() {
							ui.Text(c, b.path).Font(widgets.MonoFont).FontSize(widgets.TextSmall).SingleLine().TruncateStart().Grow(1).Shrink(1)
							if widgets.Clicked(ui.Button(c, "Choose…"), widgets.When(b.running, "Wait for the work on the keys to end")) {
								r.chooseImport(b)
							}
						})
					}).Description("Lines of JSON, as Export Keys writes them.")
					ui.Field(c, "", func() {
						ui.Checkbox(c, &b.replace, "Replace the keys there already").Disabled(b.running)
					})
				}
			})
			switch {
			case b.kind == bulkDelete && b.counted == b.pattern && b.counted != "":
				text := widgets.HumanCount(b.count) + " keys match"
				if len(b.sample) > 0 {
					text += ", as " + strings.Join(b.sample, ", ")
				}
				ui.Text(c, text+".").FontSize(widgets.TextBody).SingleLine()
			case b.kind == bulkImport && b.dumps != nil:
				ui.Text(c, fmt.Sprintf("%s keys in the file.", widgets.HumanCount(int64(len(b.dumps))))).FontSize(widgets.TextBody)
			}
			if b.err != "" {
				ui.Text(c, b.err).TextColor(th.Danger).Selectable()
			} else if b.result != "" {
				ui.Text(c, b.result).TextColor(pal.Muted)
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if b.running {
					if b.done > 0 {
						ui.Text(c, widgets.HumanCount(b.done)+" keys…").FontSize(widgets.TextSmall).TextColor(pal.Muted)
					}
				}
				ui.Spacer(c)
				widgets.DismissButton(c, b.running, true, b.cancel, func() { b.open = false })
				// The main buttons stay, disabled, while the job runs, so the
				// dialog does not shift. Count Keys to Delete stays an instant
				// change: it turns what harms nothing to what destroys.
				switch b.kind {
				case bulkDelete:
					if b.counted != b.pattern || b.counted == "" {
						if widgets.ActivatedUnless(c, ui.PrimaryButton(c, "Count Keys"), cmp.Or(widgets.When(b.running, "Wait for the work on the keys to end"), widgets.When(strings.TrimSpace(b.pattern) == "", "Type a pattern first"))) {
							r.countKeys(b)
						}
					} else if widgets.Clicked(ui.PrimaryButton(c, "Delete "+widgets.HumanCount(b.count)+" Keys…"), cmp.Or(widgets.When(b.running, "Wait for the work on the keys to end"), widgets.When(ro, "The connection is read-only"), widgets.When(b.count == 0, "No key matches the pattern"))) {
						r.deleteKeys(b)
					}
				case bulkExport:
					if widgets.ActivatedUnless(c, ui.PrimaryButton(c, "Export…"), cmp.Or(widgets.When(b.running, "Wait for the work on the keys to end"), widgets.When(strings.TrimSpace(b.pattern) == "", "Type a pattern first"))) {
						r.chooseExport(b)
					}
				case bulkImport:
					if widgets.Clicked(ui.PrimaryButton(c, "Import"), cmp.Or(widgets.When(b.running, "Wait for the work on the keys to end"), widgets.When(ro, "The connection is read-only"), widgets.When(len(b.dumps) == 0, "Choose a file of keys first"))) {
						r.importKeys(b)
					}
				}
			})
		})
	})
	b.dismiss.Keep(c, dlg, &b.open, b.inputs(), b.running)
	if !b.open {
		if b.cancel != nil {
			b.cancel()
		}
		r.bulk = nil
	}
}

// notifyBulk tells of the end of bulk work begun at start, with the
// keys it got through and the file, if any; stopped, it tells nothing.
// Raw error text is omitted, matching notify, so server replies and file
// paths do not show on another app's screen.
func (r *Tab) notifyBulk(start time.Time, done, failed string, n int64, err error, file string) {
	if errors.Is(err, context.Canceled) {
		return
	}
	detail := widgets.HumanCount(n) + " keys"
	if file != "" {
		detail += " · " + file
	}
	title := done
	if err != nil {
		title = failed
	}
	r.notify(start, title, detail)
}

// bulkFailure says why bulk work ended early, after n keys were done.
func bulkFailure(err error, done string, n int64) string {
	if errors.Is(err, context.Canceled) {
		return fmt.Sprintf("Stopped after %s keys %s.", widgets.HumanCount(n), done)
	}
	return fmt.Sprintf("%s, after %s keys were %s.", err, widgets.HumanCount(n), done)
}
