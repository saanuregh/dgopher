package dbeaver

import (
	"reflect"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/secretcmd"
)

// readOne reads a project holding the one connection conn, saved as "c1".
func readOne(t *testing.T, conn string) Entry {
	t.Helper()
	p := writeProject(t, t.TempDir(), "General", `{"connections":{"c1":`+conn+`}}`, nil)
	got, err := Read(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d entries", len(got))
	}
	return got[0]
}

func TestImportBootstrapQueries(t *testing.T) {
	for _, c := range []struct {
		name, conn string
		want       db.OnConnect
		commit     db.CommitMode
		notes      []string
		skip       bool
	}{
		{
			name: "queries joined",
			conn: `{"provider":"postgresql","driver":"postgres-jdbc","name":"E","configuration":{"host":"h","bootstrap":{"query":["SET timezone = 'UTC';"," ","  SET search_path = app  "]}}}`,
			want: db.OnConnect{Statements: "SET timezone = 'UTC';\nSET search_path = app"},
		},
		{
			name:   "autocommit still maps",
			conn:   `{"provider":"postgresql","driver":"postgres-jdbc","name":"E","configuration":{"host":"h","type":"dev","bootstrap":{"autocommit":false,"query":["SET x = 1"]}}}`,
			want:   db.OnConnect{Statements: "SET x = 1"},
			commit: db.CommitManual,
		},
		{
			name:  "ignoreErrors noted",
			conn:  `{"provider":"postgresql","driver":"postgres-jdbc","name":"E","configuration":{"host":"h","bootstrap":{"ignoreErrors":true,"query":["SET x = 1"]}}}`,
			want:  db.OnConnect{Statements: "SET x = 1"},
			notes: []string{noteIgnoreErrors},
		},
		{
			name: "ignoreErrors without queries is silent",
			conn: `{"provider":"postgresql","driver":"postgres-jdbc","name":"E","configuration":{"host":"h","bootstrap":{"ignoreErrors":true}}}`,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := readOne(t, c.conn)
			if e.Skip != "" {
				t.Fatalf("skipped: %s", e.Skip)
			}
			if e.Config.OnConnect != c.want {
				t.Errorf("OnConnect = %+v, want %+v", e.Config.OnConnect, c.want)
			}
			if e.Config.Commit != c.commit {
				t.Errorf("Commit = %v, want %v", e.Config.Commit, c.commit)
			}
			if !reflect.DeepEqual(e.Notes, c.notes) {
				t.Errorf("Notes = %q, want %q", e.Notes, c.notes)
			}
		})
	}
}

func TestImportShellCommands(t *testing.T) {
	for _, c := range []struct {
		name, conn string
		want       db.OnConnect
		notes      []string
	}{
		{
			name:  "waited before command",
			conn:  `{"provider":"postgresql","driver":"postgres-jdbc","name":"E","configuration":{"host":"h","events":{"BEFORE_CONNECT":{"enabled":true,"wait-process":true,"terminate-at-disconnect":true,"command":"vpn up"},"AFTER_DISCONNECT":{"enabled":true,"command":"vpn down"}}}}`,
			want:  db.OnConnect{Before: "vpn up", After: "vpn down"},
			notes: []string{"DGopher asks before its commands first run on this computer"},
		},
		{
			name:  "kept running until disconnect",
			conn:  `{"provider":"postgresql","driver":"postgres-jdbc","name":"E","configuration":{"host":"h","events":{"BEFORE_CONNECT":{"enabled":true,"wait-process":false,"terminate-at-disconnect":true,"command":"ssh -N -L 5432:db:5432 bastion"}}}}`,
			want:  db.OnConnect{Before: "ssh -N -L 5432:db:5432 bastion", KeepRunning: true},
			notes: []string{"DGopher asks before its commands first run on this computer"},
		},
		{
			name:  "neither waited nor terminated",
			conn:  `{"provider":"postgresql","driver":"postgres-jdbc","name":"E","configuration":{"host":"h","events":{"BEFORE_CONNECT":{"enabled":true,"command":"touch x"}}}}`,
			want:  db.OnConnect{Before: "touch x"},
			notes: []string{"DGopher asks before its commands first run on this computer"},
		},
		{
			name: "disabled events ignored",
			conn: `{"provider":"postgresql","driver":"postgres-jdbc","name":"E","configuration":{"host":"h","events":{"BEFORE_CONNECT":{"enabled":false,"command":"a"},"AFTER_CONNECT":{"enabled":false,"command":"b"},"AFTER_DISCONNECT":{"enabled":false,"command":"c"}}}}`,
		},
		{
			name:  "unsplittable command dropped",
			conn:  `{"provider":"postgresql","driver":"postgres-jdbc","name":"E","configuration":{"host":"h","events":{"BEFORE_CONNECT":{"enabled":true,"command":"echo 'open"}}}}`,
			notes: []string{"DBeaver's before-connect command was not imported: " + splitErr(t, "echo 'open")},
		},
		{
			name:  "file engine takes no commands",
			conn:  `{"provider":"sqlite","driver":"sqlite_jdbc","name":"E","configuration":{"database":"/tmp/x.db","events":{"BEFORE_CONNECT":{"enabled":true,"command":"a"},"AFTER_DISCONNECT":{"enabled":true,"command":"b"}}}}`,
			notes: []string{"DBeaver's before-connect command was not imported: a file opens without commands", "DBeaver's after-disconnect command was not imported: a file opens without commands"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := readOne(t, c.conn)
			if e.Skip != "" {
				t.Fatalf("skipped: %s", e.Skip)
			}
			if e.Config.OnConnect != c.want {
				t.Errorf("OnConnect = %+v, want %+v", e.Config.OnConnect, c.want)
			}
			if !reflect.DeepEqual(e.Notes, c.notes) {
				t.Errorf("Notes = %q, want %q", e.Notes, c.notes)
			}
		})
	}
}

func TestImportSkippedEventsNoted(t *testing.T) {
	e := readOne(t, `{"provider":"postgresql","driver":"postgres-jdbc","name":"E","configuration":{"host":"h","events":{
		"BEFORE_CONNECT":{"enabled":true,"workingDirectory":"/tmp","command":"sh tunnel.sh ${host} ${port}"},
		"AFTER_CONNECT":{"enabled":true,"command":"x"},
		"BEFORE_DISCONNECT":{"enabled":true,"command":"y"}}}}`)
	if e.Skip != "" {
		t.Fatalf("skipped: %s", e.Skip)
	}
	want := db.OnConnect{Before: "sh tunnel.sh ${host} ${port}"}
	if e.Config.OnConnect != want {
		t.Errorf("OnConnect = %+v, want %+v", e.Config.OnConnect, want)
	}
	notes := []string{
		"DBeaver's before-connect command uses ${…} variables, which DGopher does not fill in; edit it",
		"DBeaver's before-connect command ran in /tmp; DGopher starts it in its own working folder, so give full paths",
		"DBeaver's after-connect command was not imported; DGopher has no such step",
		"DBeaver's before-disconnect command was not imported; DGopher has no such step",
		"DGopher asks before its commands first run on this computer",
	}
	if !reflect.DeepEqual(e.Notes, notes) {
		t.Errorf("Notes =\n%q\nwant\n%q", e.Notes, notes)
	}
}

// Every engine DBeaver maps to has SQL today, so the mapper is checked
// directly for one without.
func TestImportStatementsNeedSQL(t *testing.T) {
	cfg := db.Config{Engine: db.Redis}
	var conf configuration
	conf.Bootstrap.Query = []string{"SET x = 1"}
	notes := mapOnConnect(&cfg, conf)
	if cfg.OnConnect.Statements != "" {
		t.Errorf("Statements = %q, want none", cfg.OnConnect.Statements)
	}
	want := []string{"DBeaver's bootstrap queries were not imported; Redis has no SQL"}
	if !reflect.DeepEqual(notes, want) {
		t.Errorf("notes = %q, want %q", notes, want)
	}
}

func splitErr(t *testing.T, line string) string {
	t.Helper()
	_, err := secretcmd.Split(line)
	if err == nil {
		t.Fatalf("%q splits", line)
	}
	return err.Error()
}
