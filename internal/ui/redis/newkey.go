package redis

import (
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo/ui"
)

type newKeyForm struct {
	open    bool
	typ     string
	key     string
	field   string
	value   string
	dismiss widgets.DismissGuard
}

// newKeyTypes are the types of the keys the new key form makes.
var newKeyTypes = []string{"string", "hash", "list", "set", "zset"}

func (r *Tab) newKeyView(c *ui.Context) {
	f := r.newKey
	if f == nil {
		return
	}
	dlg := widgets.Modal(c, &f.open, widgets.DialogSmall, func() {
		ui.Column(c).Gap(10).Children(func() {
			widgets.DialogTitle(c, "New Key")
			ui.Select(c, &f.typ, newKeyTypes).Label("Type")
			ui.TextInput(c, &f.key).Placeholder("Key name, e.g. user:42").AutoFocus().Label("Key")
			if f.typ == "hash" {
				ui.TextInput(c, &f.field).Placeholder("Field").Label("Field")
			}
			if f.typ == "zset" {
				ui.TextInput(c, &f.field).Placeholder("Score").Label("Score")
			}
			ui.TextArea(c, &f.value).Placeholder("Value").Lines(2, 8).Label("Value")
			if widgets.DialogFooter(c, &f.open, "Create", false) && f.key != "" {
				var args []string
				switch f.typ {
				case "string":
					args = []string{"SET", f.key, f.value, "NX"}
				case "hash":
					args = []string{"HSET", f.key, f.field, f.value}
				case "list":
					args = []string{"RPUSH", f.key, f.value}
				case "set":
					args = []string{"SADD", f.key, f.value}
				case "zset":
					args = []string{"ZADD", f.key, f.field, f.value}
				}
				key := f.key
				f.open = false
				r.write(args, func() {
					if !r.keySet[key] {
						r.keySet[key] = true
						r.keys = append(r.keys, key)
						r.treeKey = -1
					}
					r.open(key)
				})
			}
		})
	})
	f.dismiss.Keep(c, dlg, &f.open, [4]string{f.typ, f.key, f.field, f.value}, false)
	if !f.open {
		r.newKey = nil
	}
}
