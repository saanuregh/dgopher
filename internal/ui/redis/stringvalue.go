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

	s "github.com/egoist/mygo/style"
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
	r.keyDetail.ensure()
	r.value.Set(value)
	r.whole.Set(whole)
	r.truncated.Set(len(value) > stringStart)
	r.editValue.Set(widgets.TextStart(value, stringStart))
	r.editDirty.Set(false)
	if isBinary(value, whole) {
		// The first stringStart bytes dump to more than the 4*stringStart
		// shown, so the rest need not be dumped.
		r.binaryHex.Set(widgets.TextStart(hex.Dump([]byte(value[:min(len(value), stringStart)])), 4*stringStart))
	} else {
		r.binaryHex.Set("")
	}
}

// binaryView shows a binary string's hex, read only.
func (r *Tab) binaryView(loadAll func()) {
	area := &r.valueArea
	area.Label, area.Language, area.ReadOnly = "Value", editor.LanguagePlain, true
	area.View(r.binaryHex).Style(s.Grow(1))
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text(binaryNote).Style(s.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.Shrink(1))
		loadAll()
	})
}

// loadWholeAsk is the size of a string above which Load All asks first.
const loadWholeAsk = 10 << 20

// askLoadWhole reads all of a string shown in part, asking first when it
// is large.
func (r *Tab) askLoadWhole() {
	info := r.info.Peek()
	if info.Length <= loadWholeAsk {
		r.loadWhole()
		return
	}
	sel := r.selected.Peek()
	size := widgets.HumanBytes(info.Length)
	v := safety.Verdict{Confirm: true, Reasons: []string{"The app reads all " + size + " of the value and keeps it in memory."}}
	r.a.AskConfirm(r.conn, v, "Load all "+size+" of "+sel+"?", "Load All", "GET "+sel, r.loadWhole).Harmless = true
}

// saveString writes a string's new value, keeping its time to live and
// refusing to overwrite a deleted or type-changed key: by SET XX GET
// KEEPTTL from Redis 6.2 (and Valkey), and by an atomic script before.
func (r *Tab) saveString(key, value string) {
	if r.serverVersion != "" {
		r.write(setKeepingTTL(key, value, r.serverVersion), r.loadKey)
		return
	}
	kv := r.conn.KV()
	if kv == nil {
		r.write(setKeepingTTL(key, value, ""), r.loadKey)
		return
	}
	r.a.Background(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		version := kv.ServerVersion(ctx)
		return func() {
			if r.closed {
				return
			}
			r.serverVersion = version
			r.write(setKeepingTTL(key, value, version), r.loadKey)
		}
	})
}

// saveStringScript atomically verifies the key still exists as a string
// and preserves its remaining TTL (clamping 0 ms to 1 ms so an expiring
// key is not persisted) on servers before Redis 6.2 that lack SET GET.
const saveStringScript = `local t = redis.call('TYPE', KEYS[1]).ok
if t == 'none' then return redis.error_reply('the key was deleted: reload it') end
if t ~= 'string' then return redis.error_reply('the key is no longer a string: reload it') end
local ttl = redis.call('PTTL', KEYS[1])
if ttl == -2 then return redis.error_reply('the key was deleted: reload it') end
if ttl == 0 then ttl = 1 end
if ttl > 0 then return redis.call('SET', KEYS[1], ARGV[1], 'PX', ttl) end
return redis.call('SET', KEYS[1], ARGV[1])`

// setKeepingTTL is the command that sets a string, guarding against
// concurrent deletion or type change and keeping its TTL; SET XX GET
// KEEPTTL when the version is >= 6.2 or unknown.
func setKeepingTTL(key, value, version string) []string {
	if versionBefore(version, 6, 2) {
		return []string{"EVAL", saveStringScript, "1", key, value}
	}
	return []string{"SET", key, value, "XX", "GET", "KEEPTTL"}
}

func versionBefore(version string, wantMajor, wantMinor int) bool {
	majorStr, rest, _ := strings.Cut(version, ".")
	major, err := strconv.Atoi(majorStr)
	if err != nil {
		return false
	}
	if major != wantMajor {
		return major < wantMajor
	}
	minorStr, _, _ := strings.Cut(rest, ".")
	minor, err := strconv.Atoi(minorStr)
	if err != nil {
		return false
	}
	return minor < wantMinor
}

// ttlInvalid says how a key's TTL is typed.
const ttlInvalid = "TTL is whole seconds: empty removes it."

// stringView shows a string key's value, editable where it is UTF-8,
// read whole, within stringStart and the connection is not read-only.
func (r *Tab) stringView(a Host) {
	ro := r.conn.Config.ReadOnly
	editable := func() bool { return !ro && r.whole.Get() && !r.truncated.Get() }
	loadAll := func() {
		ui.Show(func() bool { return !r.whole.Get() }, func() {
			widgets.OnClick(ui.Button("Load All"), func() string {
				return widgets.When(r.loadingKey.Get(), "The key is being read")
			}, r.askLoadWhole)
		})
	}
	rawView := func() {
		ui.Show(func() bool { return r.binaryHex.Get() != "" }, func() {
			r.binaryView(loadAll)
		}, func() {
			// A string shown in part or truncated to stringStart is not saved: its rest would go.
			area := &r.valueArea
			area.Label, area.Language, area.ReadOnly = "Value", editor.LanguageDetected, !ui.Untrack(editable)
			area.View(r.editValue, func(v string) {
				r.editDirty.Set(v != r.value.Peek())
			}).Style(s.Grow(1))
			ui.Watch(editable, func(ed, _ bool) {
				area.ReadOnly = !ed
				area.Refresh()
			})
			keymap.OnWhen(keymap.Save, func() bool {
				return a.KeysTo(r) && r.editDirty.Peek() && !ro && r.whole.Peek() && !r.truncated.Peek()
			}, func() {
				r.saveString(r.selected.Peek(), r.editValue.Peek())
			})
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Show(func() bool { return !r.whole.Get() }, func() {
					ui.Text(func() string {
						val := r.value.Get()
						note := fmt.Sprintf("Showing the first %s of %s.", widgets.HumanBytes(int64(len(val))), widgets.HumanBytes(r.info.Get().Length))
						if f := decode.Detect([]byte(val)); f != "" {
							note += " It looks like " + string(f) + ": loaded whole, it shows decoded."
						}
						return note
					}).Style(s.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.Shrink(1))
				}, func() {
					ui.Show(r.truncated, func() {
						ui.Text(func() string {
							return fmt.Sprintf("Loaded %s (first %s shown): too large to edit here; copy it or set it with SET in the console.", widgets.HumanBytes(int64(len(r.value.Get()))), widgets.HumanBytes(stringStart))
						}).Style(s.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.Shrink(1))
						ui.Button("Copy All").OnClick(func() {
							a.WriteClipboard(r.value.Peek())
						})
					})
				})
				loadAll()
				ui.Show(func() bool {
					if !editable() {
						return false
					}
					v := r.editValue.Get()
					return dataview.PrettyValue(v) != v
				}, func() {
					ui.Button("Format JSON").OnClick(func() {
						pretty := dataview.PrettyValue(r.editValue.Peek())
						r.editValue.Set(pretty)
						r.editDirty.Set(pretty != r.value.Peek())
					})
				})
				ui.Spacer()
				ui.Show(func() bool { return r.editDirty.Get() && editable() }, func() {
					widgets.Appear(ui.Button("Revert").Key("value-revert")).OnClick(func() {
						r.editValue.Set(r.value.Peek())
						r.editDirty.Set(false)
					})
					widgets.Appear(ui.PrimaryButton("Save").Key("value-save")).OnClick(func() {
						r.saveString(r.selected.Peek(), r.editValue.Peek())
					})
				})
			})
		})
	}
	ui.Column().Style(s.Grow(1), s.Padding(10, 14), s.Gap(8)).Children(func() {
		// Decoded, a value is read only; shown in part, it is not
		// decoded, as its start alone does not decode.
		ui.Show(r.whole, func() {
			r.strView.view(r.value.Get, "Value", r.a.Background, rawView)
		}, rawView)
	})
}
