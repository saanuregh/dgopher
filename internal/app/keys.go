package app

import (
	"errors"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"dgopher/internal/keymap"
	"dgopher/internal/store"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// keysEditor changes the keys of the app's actions.
type keysEditor struct {
	open   *ui.Signal[bool]
	filter *ui.Signal[string]
	// recording is the action whose next key pressed is added to its
	// keys, "" for none; first is the first of two keys pressed for it,
	// waiting for the second, or ↵ to keep it alone.
	recording *ui.Signal[string]
	first     *ui.Signal[keymap.Chord]
	hasFirst  *ui.Signal[bool]
	err       *ui.Signal[string]
}

func newKeysEditor() *keysEditor {
	return &keysEditor{
		open:      ui.NewSignal(true),
		filter:    ui.NewSignal(""),
		recording: ui.NewSignal(""),
		first:     ui.NewSignal(keymap.Chord{}),
		hasFirst:  ui.NewSignal(false),
		err:       ui.NewSignal(""),
	}
}

// keymapFile is what the app knows of keymap.json: when it was last
// read, as its time on disk says, and what of it did not read.
type keymapFile struct {
	modTime   time.Time
	checkedAt time.Time
	errs      []string
	ver       *ui.Signal[uint64]
}

func (f *keymapFile) init() {
	if f.ver == nil {
		f.ver = ui.NewSignal[uint64](0)
	}
}

func (f *keymapFile) bump() {
	if f.ver != nil {
		f.ver.Set(f.ver.Peek() + 1)
	}
}

// loadKeymap reads keymap.json and puts its keys to use. Keys the
// settings once kept move there the first time, and leave the settings.
func (a *App) loadKeymap() {
	if len(a.settings.Keys) > 0 {
		if _, err := a.st.ReadFile(keymap.FileName); errors.Is(err, store.ErrNotFound) {
			overrides, errs := keymap.FromLegacy(a.settings.Keys)
			for _, err := range errs {
				log.Println("settings: keys:", err)
			}
			if err := a.st.WriteFile(keymap.FileName, keymap.FormatFile(overrides)); err != nil {
				log.Println("keymap:", err)
				keymap.Use(overrides)
				return
			}
			a.settings.Keys = nil
			a.SaveSettings()
		}
	}
	a.readKeymap()
}

// readKeymap reads keymap.json again, and keeps what did not read.
func (a *App) readKeymap() {
	f := &a.keymapFile
	f.errs = nil
	if mod, err := a.keymapModTime(); err == nil {
		f.modTime = mod
	}
	data, err := a.st.ReadFile(keymap.FileName)
	switch {
	case errors.Is(err, store.ErrNotFound):
		keymap.Use(nil)
		f.bump()
		return
	case err != nil:
		f.errs = []string{err.Error()}
		f.bump()
		return // the keys in use stay
	}
	overrides, errs := keymap.Parse(data)
	for _, err := range errs {
		f.errs = append(f.errs, err.Error())
	}
	if len(overrides) == 0 && len(errs) == 1 && strings.Contains(errs[0].Error(), "does not read") {
		f.bump()
		return // a file being written, or broken: the keys in use stay
	}
	keymap.Use(overrides)
	f.bump()
}

// watchKeymap reads keymap.json again when it changed on disk, as an
// editor saved it, looking at most once a second; what did not read
// shows in a toast.
func (a *App) watchKeymap() {
	f := &a.keymapFile
	now := a.Now()
	if now.Sub(f.checkedAt) < time.Second {
		return
	}
	f.checkedAt = now
	mod, err := a.keymapModTime()
	if err != nil || mod.Equal(f.modTime) {
		return
	}
	a.readKeymap()
	keymap.NotifyReload()
	setMenuBar(a)
	if len(f.errs) > 0 {
		a.Toast(keymap.FileName+": "+f.errs[0], "", nil)
	} else {
		a.Toast("Keys read again from "+keymap.FileName, "", nil)
	}
}

// keymapModTime is keymap.json's time on disk, zero while it is missing.
func (a *App) keymapModTime() (time.Time, error) {
	p, err := a.st.Path(keymap.FileName)
	if err != nil {
		return time.Time{}, err
	}
	if info, err := os.Stat(p); err == nil {
		return info.ModTime(), nil
	}
	return time.Time{}, nil
}

// setBindings gives an action exactly these keys, keeps them in
// keymap.json, and puts them to use: in the window, and the menu bar. A
// file with what did not read is not written over: it would lose that.
func (a *App) setBindings(id string, bindings []keymap.Binding) {
	if a.refuseKeymapWrite() {
		return
	}
	a.saveKeymap(keymap.SetBindings(id, bindings))
}

// refuseKeymapWrite says so and reports true while keymap.json holds
// what did not read, which writing it again would drop.
func (a *App) refuseKeymapWrite() bool {
	if len(a.keymapFile.errs) == 0 {
		return false
	}
	a.ShowError("keymap.json has mistakes", "Writing the keys there now would drop what did not read: "+a.keymapFile.errs[0]+"\n\nFix the file first; Open keymap.json shows it.")
	return true
}

// saveKeymap writes the user's keys to keymap.json.
func (a *App) saveKeymap(overrides []keymap.Override) {
	if err := a.st.WriteFile(keymap.FileName, keymap.FormatFile(overrides)); err != nil {
		a.ShowReport(widgets.ErrorReportOf("Could not save the keys", err))
	}
	a.readKeymap()
	keymap.NotifyReload()
	setMenuBar(a)
}

// openKeymap opens keymap.json in the system's editor for JSON, written
// first with the keys in use when there is none yet.
func (a *App) openKeymap() {
	if _, err := a.st.ReadFile(keymap.FileName); errors.Is(err, store.ErrNotFound) {
		a.saveKeymap(keymap.Overrides())
	}
	c := a.activeWakeCtx()
	if c == nil {
		return
	}
	p, err := a.st.Path(keymap.FileName)
	if err != nil {
		return
	}
	abs, _ := filepath.Abs(p)
	c.OpenURLThen(fileURL(abs), func(err error) {
		if err != nil {
			r := widgets.ErrorReportOf("Could not open "+keymap.FileName, err)
			r.Detail += "\n\nIt is " + abs
			a.ShowReport(r)
		}
	})
}

// fileURL turns an absolute filesystem path into a file:// URL, adding a
// leading slash for Windows drive paths (C:/...) so net/url produces
// file:///C:/....
func fileURL(abs string) string {
	slash := filepath.ToSlash(abs)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	return (&url.URL{Scheme: "file", Path: slash}).String()
}

// record takes a key pressed for the action being recorded: Esc stops; a
// second key makes two in a row, ↵ keeps the first alone; a key another
// action has is refused.
func (k *keysEditor) record(a *App, ev ui.KeyEvent) bool {
	rec := k.recording.Peek()
	if rec == "" {
		return false
	}
	if ev.Key == ui.KeyEscape && ev.Mods == 0 {
		k.recording.Set("")
		k.hasFirst.Set(false)
		return true
	}
	if ev.Key == ui.KeyUnknown {
		return true // a modifier, held for the key to come
	}
	ch := keymap.Chord{Mods: ev.Mods, Key: ev.Key}
	var ks keymap.Keystroke
	switch {
	case !k.hasFirst.Peek():
		k.first.Set(ch)
		k.hasFirst.Set(true)
		k.err.Set("")
		return true
	case ev.Key == ui.KeyEnter && ev.Mods == 0:
		ks = keymap.Keystroke{First: k.first.Peek()}
	default:
		ks = keymap.Keystroke{First: k.first.Peek(), Then: ch}
	}
	k.hasFirst.Set(false)
	if err := keymap.Allowed(rec, ks); err != nil {
		k.err.Set(widgets.Sentence(err.Error()))
		return true
	}
	bindings := keymap.Bindings(rec)
	if !slices.ContainsFunc(bindings, func(b keymap.Binding) bool { return b.Keys == ks }) {
		cmd, _ := keymap.Lookup(rec)
		b := keymap.Binding{Keys: ks, Scope: cmd.Scope}
		if cmd.TakesArg {
			b.Arg = 1 // the first; keymap.json gives others
		}
		a.setBindings(rec, append(slices.Clone(bindings), b))
	}
	k.recording.Set("")
	k.err.Set("")
	return true
}

func (k *keysEditor) view(a *App) *ui.Signal[bool] {
	c := ui.Current()
	widgets.Modal(k.open, widgets.DialogLarge, func() {
		ui.Column().Style(
			s.Height(widgets.ModalMaxHeight(620)),
			widgets.FlexFill,
			s.Gap(widgets.Space(widgets.SpaceSM)),
		).Children(func() {
			ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceMD)), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				widgets.DialogTitle("Customize Keyboard Shortcuts")
				ui.Spacer()
				ui.Button(func() string {
					_ = keymap.Version()
					return keymap.Hint("Open keymap.json", keymap.OpenKeymap)
				}).Tooltip("The keys you set, as Zed keeps them: contexts, keys of two, actions").OnClick(func() {
					a.openKeymap()
				})
				widgets.SearchBox(k.filter, "Search actions or keys", 240).Label("Search actions").AutoFocus()
			})
			ui.Show(func() bool { return k.err.Get() != "" }, func() {
				widgets.FormError(k.err)
			})
			ui.DynamicOn(func() uint64 { return a.keymapFile.ver.Get() }, func(uint64) {
				for _, e := range a.keymapFile.errs {
					ui.Text(keymap.FileName+": "+e).Style(s.TextColor(s.Palette.Warning), widgets.FontSize(widgets.TextSmall))
				}
			})
			type listKey struct {
				filter string
				ver    uint64
			}
			widgets.ScrollPane(func() {
				ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceXS)), s.Padding(widgets.Pad(0, widgets.SpaceXXS))).Children(func() {
					ui.DynamicOn(func() listKey {
						return listKey{
							filter: strings.ToLower(strings.TrimSpace(k.filter.Get())),
							ver:    keymap.Version(),
						}
					}, func(lk listKey) {
						for _, scope := range keymap.Scopes {
							widgets.SectionHeading(scope.Label()+" · "+string(scope), widgets.HeadingSection).Style(s.Padding(widgets.Pad(widgets.SpaceSM, 0, widgets.SpaceXXS)))
							for _, cmd := range keymap.Commands {
								if cmd.Scope != scope || lk.filter != "" && !strings.Contains(strings.ToLower(cmd.Title+" "+cmd.ID+" "+keymap.Label(cmd.ID)), lk.filter) {
									continue
								}
								k.commandRow(a, c, cmd)
							}
						}
					})
				})
			})
			ui.Text("Add records the next key, then a second for two in a row, or ↵ to keep one; Esc stops. Changes are written to "+keymap.FileName+", whose comments they do not keep.").
				Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.NoShrink(true))
		})
	})
	return k.open
}

func (*keysEditor) onClose(*App) {}

func (k *keysEditor) commandRow(a *App, c *ui.Context, cmd keymap.Command) {
	changed := keymap.Changed(cmd.ID)
	ui.Row().Key("key-"+cmd.ID).Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Center), s.Padding(widgets.Pad(widgets.SpaceXS, 0))).Children(func() {
		ui.Column().Style(s.Grow(1), s.Shrink(1)).Children(func() {
			titleStyle := []s.Attr{widgets.FontSize(widgets.TextBody)}
			if changed {
				titleStyle = append(titleStyle, s.FontWeight(s.Bold))
			}
			ui.Text(cmd.Title).Style(titleStyle...)
			ui.Text(cmd.ID).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()))
		})
		bindings := keymap.Bindings(cmd.ID)
		for i, b := range bindings {
			idx := i
			label := b.Keys.Label()
			if b.Arg != 0 {
				label += " → " + strconv.Itoa(b.Arg)
			}
			if b.Scope != cmd.Scope {
				label += " (" + b.Scope.Label() + ")"
			}
			ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceXXS)), s.Align(s.Center), s.Padding(widgets.Pad(widgets.SpaceXXS, widgets.SpaceXXS, widgets.SpaceXXS, widgets.SpaceSM)), s.Radius(widgets.RadiusSmall), s.Background(widgets.HoverColor())).Children(func() {
				ui.Text(label).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextMeta))
				widgets.IconButton(widgets.IconX, "Remove "+label).OnClick(func() {
					a.setBindings(cmd.ID, slices.Delete(slices.Clone(bindings), idx, idx+1))
				})
			})
		}
		ui.Show(func() bool { return k.recording.Get() == cmd.ID }, func() {
			box := widgets.Appear(ui.Box().Key("recording").Focusable().AutoFocus().
				Style(s.Padding(widgets.Pad(widgets.SpaceXXS, widgets.SpaceSM)), s.Radius(widgets.RadiusSmall), s.BorderWidth(1), s.BorderColor(s.Palette.Accent)).
				Label("Press the key for " + cmd.Title))
			box.OnKey(func(ev ui.KeyEvent) bool { return k.record(a, ev) })
			box.Children(func() {
				ui.Text(func() string {
					if k.hasFirst.Get() {
						return k.first.Get().Label() + " — a second key, or ↵"
					}
					return "Press a key…"
				}).Style(widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()))
			})
			c.Post(func() {
				if box.Valid() && !box.Focused() {
					box.Focus()
				}
			})
		}, func() {
			widgets.Appear(ui.Button("Add").Key("add")).Tooltip("Record a key for this action").OnClick(func() {
				k.recording.Set(cmd.ID)
				k.err.Set("")
				k.hasFirst.Set(false)
			})
		})
		if changed {
			widgets.Appear(ui.Button("Reset").Key("reset")).Tooltip("Back to its own keys").OnClick(func() {
				errMsg := ""
				for _, b := range cmd.Default {
					if slices.Contains(keymap.Bindings(cmd.ID), b) {
						continue
					}
					if err := keymap.Allowed(cmd.ID, b.Keys); err != nil {
						errMsg = widgets.Sentence(err.Error())
					}
				}
				k.err.Set(errMsg)
				if errMsg == "" && !a.refuseKeymapWrite() {
					a.saveKeymap(keymap.Reset(cmd.ID))
				}
			})
		}
	})
}
