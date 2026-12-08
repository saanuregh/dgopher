package db

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestOnConnectValidate(t *testing.T) {
	server := Config{Name: "x", Engine: Postgres, Host: "h"}
	file := Config{Name: "f", Engine: SQLite, Database: "/tmp/a.db"}
	redis := Config{Name: "r", Engine: Redis, Host: "h"}
	cases := []struct {
		name string
		base Config
		on   OnConnect
		bad  string
	}{
		{"none", server, OnConnect{}, ""},
		{"wait for end", server, OnConnect{Before: "wg-quick up corp", After: "wg-quick down corp"}, ""},
		{"keep running ready", server, OnConnect{Before: "kubectl port-forward svc/pg 15432:5432", KeepRunning: true, ReadyAt: "127.0.0.1:15432", ReadyWithin: 20}, ""},
		{"keep running, no address", server, OnConnect{Before: "cloud-sql-proxy x", KeepRunning: true}, ""},
		{"unclosed quote", server, OnConnect{Before: `sh -c 'echo`}, "Run before"},
		{"after unclosed quote", server, OnConnect{After: `sh -c "x`}, "Run after"},
		{"ready without keep running", server, OnConnect{Before: "x", ReadyAt: "127.0.0.1:1"}, "keeps running"},
		{"ready not host:port", server, OnConnect{Before: "x", KeepRunning: true, ReadyAt: "localhost"}, "host:port"},
		{"ready bad port", server, OnConnect{Before: "x", KeepRunning: true, ReadyAt: "localhost:70000"}, "host:port"},
		{"within too long", server, OnConnect{Before: "x", KeepRunning: true, ReadyWithin: 301}, "0 to 300"},
		{"keep running without command", server, OnConnect{KeepRunning: true}, "needs a Run before command"},
		{"statements", server, OnConnect{Statements: "SET search_path = app;"}, ""},
		{"file statements", file, OnConnect{Statements: "PRAGMA foreign_keys = ON;"}, ""},
		{"file command", file, OnConnect{Before: "x"}, "file"},
		{"redis statements", redis, OnConnect{Statements: "SELECT 1"}, "SQL"},
		{"redis command", redis, OnConnect{Before: "kubectl port-forward svc/r 6379"}, ""},
	}
	for _, tc := range cases {
		c := tc.base
		c.OnConnect = tc.on
		err := c.Validate()
		switch {
		case tc.bad == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.bad != "" && (err == nil || !strings.Contains(err.Error(), tc.bad)):
			t.Errorf("%s: got %v, want an error saying %q", tc.name, err, tc.bad)
		}
	}
}

func TestOnConnectJSONRoundTrip(t *testing.T) {
	c := Config{ID: "a", Name: "a", Engine: Postgres, Host: "h", OnConnect: OnConnect{
		Before: "kubectl port-forward svc/pg 15432:5432", KeepRunning: true, ReadyAt: "127.0.0.1:15432", ReadyWithin: 20,
		After: "true", Statements: "SET search_path = app;\nSET TIME ZONE 'UTC';",
	}}
	c.SSH.Alias = "bastion" // resolution's, never saved
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "bastion") {
		t.Errorf("the resolved alias was saved: %s", b)
	}
	var back Config
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if back.OnConnect != c.OnConnect {
		t.Errorf("got %+v, want %+v", back.OnConnect, c.OnConnect)
	}
	plain, _ := json.Marshal(Config{ID: "b", Name: "b", Engine: Postgres, Host: "h"})
	if strings.Contains(string(plain), "onConnect") {
		t.Errorf("an empty OnConnect was saved: %s", plain)
	}
}

func TestOnConnectStatementsSplit(t *testing.T) {
	c := Config{Engine: Postgres, OnConnect: OnConnect{Statements: "SET search_path = 'a;b';\n-- a note\nSET TIME ZONE 'UTC'"}}
	got := c.OnConnectStatements()
	if len(got) != 2 || got[0] != "SET search_path = 'a;b'" || got[1] != "SET TIME ZONE 'UTC'" {
		t.Fatalf("got %q", got)
	}
	if got := (&Config{Engine: Redis, OnConnect: OnConnect{Statements: "x"}}).OnConnectStatements(); got != nil {
		t.Errorf("Redis got %q", got)
	}
}

func TestHopOfNewStages(t *testing.T) {
	stmt := &StatementError{N: 2, Of: 3, Text: "SET ROLE x", Err: errors.New("permission denied")}
	if got := HopOf(fmt.Errorf("open: %w", stmt)); got != StageStatements {
		t.Errorf("statement error at %v", got)
	}
	if got := stmt.Error(); got != "statement 2 of 3 failed: permission denied" {
		t.Errorf("Error() = %q", got)
	}
	if got := HopOf(&CommandError{Err: errors.New("ended with status 1")}); got != StageCommand {
		t.Errorf("command error at %v", got)
	}
	order := []ConnectStage{StageSecrets, StageCommand, StageProxy, StageSSH, StageServer, StageStatements, StageDone}
	for i := 1; i < len(order); i++ {
		if order[i] <= order[i-1] {
			t.Errorf("%v is not after %v", order[i].Label(), order[i-1].Label())
		}
	}
	if StageCommand.Label() != "Command" || StageStatements.Label() != "Statements" {
		t.Errorf("labels %q %q", StageCommand.Label(), StageStatements.Label())
	}
}
