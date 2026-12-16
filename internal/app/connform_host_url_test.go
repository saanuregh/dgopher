package app

import (
	"dgopher/internal/project"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

const leakyURL = "postgres://alice:s3cretpw@db.example.com/billing?sslmode=maybe"

// A URL pasted into Host that cannot be read does not stay there: the
// host goes back to what it was, the reason shows without the URL, and
// what Save writes holds no part of its password.
func TestBadURLInHostIsNotSaved(t *testing.T) {
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.focus = fieldHost
	f.bumpFocus()
	tt.Frame()
	f.cfg.Host = "" // the field emptied, then the paste
	f.sync()
	tt.Frame()
	tt.Type(leakyURL)
	tt.Frame()
	if strings.Contains(f.cfg.Host, "s3cretpw") || f.hostURLErr == "" {
		t.Fatalf("host %q, reason %q", f.cfg.Host, f.hostURLErr)
	}
	f.env, f.envChosen = 2, true
	f.sync()
	tt.Frame()
	f.saveConnForm(a, false)
	tt.Frame()
	for _, text := range tt.Texts() {
		if strings.Contains(text, "s3cretpw") {
			t.Fatalf("the screen shows the password: %q", text)
		}
	}
	data, _ := os.ReadFile(filepath.Join(a.projects[0].Dir, project.File))
	if strings.Contains(string(data), "s3cretpw") {
		t.Fatalf("%s holds the password: %s", project.File, data)
	}
	for _, cn := range a.conns {
		if strings.Contains(cn.Config.Name+cn.Config.ID+cn.Config.Host, "s3cretpw") {
			t.Fatalf("the connection holds the password: %+v", cn.Config)
		}
	}
	for _, ev := range auditEvents(t, a) {
		if strings.Contains(fmt.Sprint(ev), "s3cretpw") {
			t.Fatalf("the audit log holds the password: %+v", ev)
		}
	}
}

// A host that still holds a URL, as one typed by hand, is refused under
// Host with words that do not repeat it; nor do the header, the card or
// the name made from the host show it.
func TestHostHoldingURLRefusesSave(t *testing.T) {
	t.Parallel()
	for _, host := range []string{"postgres://db.example.com", "alice:s3cretpw@db.example.com"} {
		a := newTestApp(t)
		tt, f := openSheet(t, a, 1200, 840, nil)
		f.cfg.Host, f.envChosen = host, true
		f.sync()
		tt.Frame()
		if strings.Contains(f.config().Name, "db.example.com") {
			t.Errorf("%s: the derived name is %q", host, f.config().Name)
		}
		f.saveConnForm(a, false)
		tt.Frame()
		if f.errField != fieldHost || f.err != "Host holds a URL: paste it into the search box, or type the host's name." || len(a.conns) != 0 {
			t.Errorf("%s: refused %q about %d, %d saved", host, f.err, f.errField, len(a.conns))
		}
		for _, text := range tt.Texts() {
			if strings.Contains(text, "db.example.com") && text != host {
				t.Errorf("%s: shown as %q", host, text)
			}
		}
	}
}

// Typing a URL into Host by hand leaves it as typed: only a paste or
// Enter reads it.
func TestTypingURLInHostDoesNotGarble(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Host, f.focus = "", fieldHost
	f.sync()
	f.bumpFocus()
	tt.Frame()
	const typed = "postgres://db.example.com"
	for _, r := range typed {
		tt.Type(string(r))
		tt.Frame()
	}
	if f.cfg.Host != typed || f.engine != "PostgreSQL" || f.hostURLErr != "" {
		t.Fatalf("host %q, engine %q, reason %q", f.cfg.Host, f.engine, f.hostURLErr)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if f.cfg.Host != "db.example.com" {
		t.Fatalf("Enter did not read it: host %q", f.cfg.Host)
	}
}
