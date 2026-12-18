package redis

import (
	"math"
	"strconv"
	"strings"

	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type newKeyForm struct {
	open    *ui.Signal[bool]
	typ     *ui.Signal[string]
	key     *ui.Signal[string]
	field   *ui.Signal[string]
	value   *ui.Signal[string]
	err     *ui.Signal[string]
	dismiss widgets.DismissGuard
}

func newNewKeyForm() *newKeyForm {
	return &newKeyForm{
		open:  ui.NewSignal(true),
		typ:   ui.NewSignal("string"),
		key:   ui.NewSignal(""),
		field: ui.NewSignal(""),
		value: ui.NewSignal(""),
		err:   ui.NewSignal(""),
	}
}

// newKeyTypes are the types of the keys the new key form makes.
var newKeyTypes = []string{"string", "hash", "list", "set", "zset"}

func (r *Tab) newKeyView(f *newKeyForm) {
	widgets.EnvModal(f.open, host.ConnConfig(r.a, r.conn), widgets.DialogSmall, func() {
		ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle("New Key")
			ui.Select(f.typ, newKeyTypes).Label("Type").OnChange(func() {
				f.err.Set("")
			})
			ui.TextInput(f.key).Placeholder("Key name, e.g. user:42").AutoFocus().Label("Key")
			ui.Show(func() bool { return f.typ.Get() == "hash" }, func() {
				ui.TextInput(f.field).Placeholder("Field").Label("Field")
			})
			ui.Show(func() bool { return f.typ.Get() == "zset" }, func() {
				ui.TextInput(f.field).Placeholder("Score").Label("Score")
			})
			ui.TextArea(f.value).Placeholder("Value").Lines(2, 8).Label("Value")
			ui.Show(func() bool { return f.err.Get() != "" }, func() {
				widgets.FormError(f.err)
			})
			widgets.DialogFooter(f.open, "Create", func() {
				key := f.key.Peek()
				if key == "" {
					return
				}
				f.err.Set("")
				field, value := f.field.Peek(), f.value.Peek()
				var args []string
				switch f.typ.Peek() {
				case "string":
					args = []string{"SET", key, value, "NX"}
				case "hash":
					args = []string{"HSET", key, field, value}
				case "list":
					args = []string{"RPUSH", key, value}
				case "set":
					args = []string{"SADD", key, value}
				case "zset":
					score := strings.TrimSpace(field)
					n, err := strconv.ParseFloat(score, 64)
					if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
						f.err.Set("Score must be a finite number.")
						return
					}
					args = []string{"ZADD", key, score, value}
				}
				f.dismiss.AllowClose()
				f.open.Set(false)
				r.write(args, func() {
					if !r.keySet[key] {
						r.keySet[key] = true
						r.keys = append(r.keys, key)
						r.bumpKeys()
					}
					r.open(key)
				})
			})
		})
	})
	f.dismiss.Keep(f.open, func() any {
		return [4]string{f.typ.Peek(), f.key.Peek(), f.field.Peek(), f.value.Peek()}
	}, nil)
	ui.Watch(f.open.Get, func(on, _ bool) {
		if !on && !f.open.Peek() && r.newKey.Peek() == f {
			r.newKey.Set(nil)
		}
	})
}
