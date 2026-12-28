package app

import (
	"fmt"

	"github.com/ebitengine/purego"
	"github.com/egoist/mygo"
)

// programName is the StartupWMClass of the desktop entry that mygo build
// writes.
const programName = "dgopher"

// setProgramName names the program for GTK, which names the windows' app
// id on Wayland and class on X11 after it. MyGo would name it after
// os.Executable, which is the dynamic loader when that runs the binary, as
// the NixOS package does; it keeps a name set before mygo.App.Run.
// Development builds keep MyGo's name: mygo dev writes a desktop entry of
// its own, named after its executable.
func setProgramName() error {
	if mygo.IsDev() {
		return nil
	}
	glib, err := purego.Dlopen("libglib-2.0.so.0", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return fmt.Errorf("load GLib: %w", err)
	}
	set, err := purego.Dlsym(glib, "g_set_prgname")
	if err != nil {
		return fmt.Errorf("find g_set_prgname: %w", err)
	}
	var setPrgname func(name string)
	purego.RegisterFunc(&setPrgname, set)
	setPrgname(programName)
	return nil
}
