package db

import (
	"context"
	"slices"
	"testing"

	"dgopher/internal/testutil/redisserver"
	"dgopher/internal/testutil/servers"
)

// TestIntegrationRedisCommandDocs reads the commands' help as redis-cli
// shows it.
func TestIntegrationRedisCommandDocs(t *testing.T) {
	servers.Integration(t)
	rs := redisserver.Get(t)
	ctx := context.Background()
	k, err := OpenRedis(ctx, Config{Name: "r", Engine: Engine(rs.Engine), Host: redisserver.Host, Port: rs.Port}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	docs, err := k.CommandDocs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for name, syntax := range map[string]string{
		"HSET":       "key field value [field value ...]",
		"CONFIG GET": "parameter [parameter ...]",
		"DEL":        "key [key ...]",
	} {
		if got := docs[name].Syntax; got != syntax {
			t.Errorf("%s: %q, want %q", name, got, syntax)
		}
	}
	if d, ok := DocFor(docs, []string{"config", "get", "x"}); !ok || d.Name != "CONFIG GET" || d.Summary == "" {
		t.Errorf("CONFIG GET's help: %+v", d)
	}
	// Newer servers have more HGET commands: these two, in order, first.
	got := CompleteCommand(docs, "hge")
	if len(got) < 2 || got[0] != "HGET" || got[1] != "HGETALL" || !slices.IsSorted(got) || slices.ContainsFunc(got, func(n string) bool { return n[:3] != "HGE" }) {
		t.Errorf("completions of hge: %v", got)
	}
	// Valkey's SET can also set only while the value is, or is not, one
	// given (IFEQ, and from 9.2 IFNE): compose.yaml's Valkey is 9.2.
	t.Run("SET", func(t *testing.T) {
		syntax := "key value [NX | XX] [GET] [EX seconds | PX milliseconds | EXAT unix-time-seconds | PXAT unix-time-milliseconds | KEEPTTL]"
		if rs.Valkey() {
			syntax = "key value [NX | XX | IFEQ comparison-value | IFNE comparison-not-equal] [GET] [EX seconds | PX milliseconds | EXAT unix-time-seconds | PXAT unix-time-milliseconds | KEEPTTL]"
		}
		if got := docs["SET"].Syntax; got != syntax {
			t.Errorf("SET: %q, want %q", got, syntax)
		}
	})
}

func TestRedisStatefulAndRiskCommands(t *testing.T) {
	t.Parallel()
	if why := StatefulCommand([]string{"SWAPDB", "0", "1"}); why != "" {
		t.Errorf("SWAPDB should not be blocked as stateful, got %q", why)
	}
	for _, args := range [][]string{
		{"READONLY"},
		{"readonly"},
		{"READWRITE"},
		{"ASKING"},
		{"UNSUBSCRIBE", "ch"},
		{"PUNSUBSCRIBE", "ch*"},
		{"SUNSUBSCRIBE", "ch"},
		{"CLIENT", "CACHING", "YES"},
		{"client", "setinfo", "LIB-NAME", "dgopher"},
		{"CLIENT", "CAPA", "redirect"},
	} {
		if why := StatefulCommand(args); why == "" {
			t.Errorf("StatefulCommand(%v) = \"\", want non-empty", args)
		}
	}
	for _, c := range []struct {
		args []string
		risk bool
	}{
		{[]string{"SWAPDB", "0", "1"}, true},
		{[]string{"ACL", "SETUSER", "bob", "on"}, true},
		{[]string{"acl", "load"}, true},
		{[]string{"MODULE", "LOAD", "/tmp/mod.so"}, true},
		{[]string{"module", "loadex", "/tmp/mod.so"}, true},
		{[]string{"CONFIG", "HELP"}, false},
		{[]string{"config", "help"}, false},
		{[]string{"CONFIG", "GET", "maxmemory"}, false},
		{[]string{"CONFIG", "SET", "maxmemory", "100mb"}, true},
		{[]string{"CONFIG", "REWRITE"}, true},
	} {
		if got := RiskOf(c.args) != ""; got != c.risk {
			t.Errorf("RiskOf(%v) asks %v, want %v", c.args, got, c.risk)
		}
	}
}
