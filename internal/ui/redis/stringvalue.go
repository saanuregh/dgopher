package redis

import (
	"context"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"dgopher/internal/decode"
	"dgopher/internal/keymap"
	"dgopher/internal/safety"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// binaryNote says why a string shows as hex.
const binaryNote = "Not UTF-8: shown as hex, read only."

// isBinary reports whether a string's bytes are not UTF-8, which a text
// area would edit as other bytes. Shown in part, its start may end
// within a character.
func isBinary(value string, whole bool) bool {
	if !whole {
		for i := 0; i < utf8.UTFMax && len(value) > 0; i++ {
			if utf8.ValidString(value) {
				return false
			}
			value = value[:len(value)-1]
		}
	}
	return !utf8.ValidString(value)
}

// setStringValue keeps a string read, and its hex when it is binary.
func (r *Tab) setStringValue(value string, whole bool) {
	r.value, r.whole = value, whole
	r.truncated = len(value) > stringStart
	r.editValue, r.editDirty = widgets.TextStart(value, stringStart), false
	r.binaryHex = ""
	if isBinary(value, whole) {
		// The first stringStart bytes dump to more than the 4*stringStart
		// shown, so the rest need not be dumped.
		r.binaryHex = widgets.TextStart(hex.Dump([]byte(value[:min(len(value), stringStart)])), 4*stringStart)
	}
}

// binaryView shows a binary string's hex, read only.
func (r *Tab) binaryView(c *ui.Context, loadAll func(c *ui.Context)) {
	pal := widgets.PaletteOf(c)
	area := &r.valueArea
	area.Label, area.Language, area.ReadOnly = "Value", editor.LanguagePlain, true
	el, _ := area.View(c, &r.binaryHex)
	el.Grow(1)
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, binaryNote).FontSize(widgets.TextSmall).TextColor(pal.Muted).Shrink(1)
		loadAll(c)
	})
}

// loadWholeAsk is the size of a string above which Load All asks first.
const loadWholeAsk = 10 << 20

// askLoadWhole reads all of a string shown in part, asking first when it
// is large.
func (r *Tab) askLoadWhole() {
	if r.info.Length <= loadWholeAsk {
		r.loadWhole()
		return
	}
	size := widgets.HumanBytes(r.info.Length)
	v := safety.Verdict{Confirm: true, Reasons: []string{"The app reads all " + size + " of the value and keeps it in memory."}}
	r.a.AskConfirm(r.conn, v, "Load all "+size+" of "+r.selected+"?", "Load All", "GET "+r.selected, r.loadWhole).Harmless = true
}

// saveString writes a string's new value, keeping its time to live: by
// KEEPTTL from Redis 6, and before by a script that sets it again.
func (r *Tab) saveString(key, value string) {
	if r.serverVersion != "" {
		r.write(setKeepingTTL(key, value, r.serverVersion), r.loadKey)
		return
	}
	kv := r.conn.KV()
	r.a.Background(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		version := kv.ServerVersion(ctx)
		return func() {
			r.serverVersion = version
			r.write(setKeepingTTL(key, value, version), r.loadKey)
		}
	})
}

// keepTTLScript sets a string, then its time to live again, as KEEPTTL
// does, which Redis before 6 lacks.
const keepTTLScript = `local ttl = redis.call('PTTL', KEYS[1])
if ttl > 0 then return redis.call('SET', KEYS[1], ARGV[1], 'PX', ttl) end
return redis.call('SET', KEYS[1], ARGV[1])`

// setKeepingTTL is the command that sets a string and keeps its time to
// live on a server of version; KEEPTTL when the version is unknown.
func setKeepingTTL(key, value, version string) []string {
	major, _, _ := strings.Cut(version, ".")
	if n, err := strconv.Atoi(major); err == nil && n < 6 {
		return []string{"EVAL", keepTTLScript, "1", key, value}
	}
	return []string{"SET", key, value, "KEEPTTL"}
}

// ttlInvalid says how a key's TTL is typed.
const ttlInvalid = "TTL is whole seconds: empty removes it."

// stringView shows a string key's value, editable where it is UTF-8,
// read whole, within stringStart and the connection is not read-only.
func (r *Tab) stringView(c *ui.Context, a Host) {
	pal := widgets.PaletteOf(c)
	ro := r.conn.Config.ReadOnly
	key := r.selected
	editable := !ro && r.whole && !r.truncated
	ui.Column(c).Grow(1).Padding(10, 14).Gap(8).Children(func() {
		// Decoded, a value is read only; shown in part, it is not
		// decoded, as its start alone does not decode.
		if r.whole && r.strView.view(c, r.value, "Value", r.a.Background) {
			return
		}
		loadAll := func(c *ui.Context) {
			if !r.whole && widgets.Clicked(ui.Button(c, "Load All"), widgets.When(r.loadingKey, "The key is being read")) {
				r.askLoadWhole()
			}
		}
		if r.binaryHex != "" {
			r.binaryView(c, loadAll)
			return
		}
		// A string shown in part or truncated to stringStart is not saved: its rest would go.
		area := &r.valueArea
		area.Label, area.Language, area.ReadOnly = "Value", editor.LanguageDetected, !editable
		el, changed := area.View(c, &r.editValue)
		el.Grow(1)
		if changed {
			r.editDirty = r.editValue != r.value
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			switch {
			case !r.whole:
				note := fmt.Sprintf("Showing the first %s of %s.", widgets.HumanBytes(int64(len(r.value))), widgets.HumanBytes(r.info.Length))
				if f := decode.Detect([]byte(r.value)); f != "" {
					note += " It looks like " + string(f) + ": loaded whole, it shows decoded."
				}
				ui.Text(c, note).FontSize(widgets.TextSmall).TextColor(pal.Muted).Shrink(1)
			case r.truncated:
				note := fmt.Sprintf("Loaded %s (first %s shown): too large to edit here; copy it or set it with SET in the console.", widgets.HumanBytes(int64(len(r.value))), widgets.HumanBytes(stringStart))
				ui.Text(c, note).FontSize(widgets.TextSmall).TextColor(pal.Muted).Shrink(1)
				if ui.Button(c, "Copy All").Clicked() {
					a.WriteClipboard(r.value)
				}
			}
			loadAll(c)
			if editable {
				if pretty := dataview.PrettyValue(r.editValue); pretty != r.editValue && ui.Button(c, "Format JSON").Clicked() {
					r.editValue = pretty
					r.editDirty = r.editValue != r.value
				}
			}
			ui.Spacer(c)
			if r.editDirty && editable {
				if widgets.Appear(ui.Button(c.Key("value-revert"), "Revert")).Clicked() {
					r.editValue, r.editDirty = r.value, false
				}
				if widgets.Appear(ui.PrimaryButton(c.Key("value-save"), "Save")).Clicked() || a.KeysTo(r) && keymap.Pressed(c, keymap.Save) {
					r.saveString(key, r.editValue)
				}
			}
		})
	})
}
