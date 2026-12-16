package safety

import (
	"testing"

	"dgopher/internal/db"
)

func TestReviewRedisStatefulAndRiskCommands(t *testing.T) {
	t.Parallel()
	dev := &db.Config{Name: "cache-dev", Engine: db.Redis, Env: db.Development}
	prod := &db.Config{Name: "cache-prod", Engine: db.Redis, Env: db.Production}
	ro := &db.Config{Name: "cache-ro", Engine: db.Redis, Env: db.Development, ReadOnly: true}
	kv := &db.KV{}

	// SWAPDB is no longer dead-blocked as stateful; it confirms on dev,
	// asks for the connection name on prod, and is blocked on read-only.
	if v := ReviewRedis(dev, kv, []string{"SWAPDB", "0", "1"}); v.Blocked != "" || !v.Confirm || v.TypeName || !v.Writes {
		t.Errorf("SWAPDB on dev = %+v", v)
	}
	if v := ReviewRedis(prod, kv, []string{"SWAPDB", "0", "1"}); v.Blocked != "" || !v.Confirm || !v.TypeName || !v.Writes {
		t.Errorf("SWAPDB on prod = %+v", v)
	}
	if v := ReviewRedis(ro, kv, []string{"SWAPDB", "0", "1"}); v.Blocked == "" || !v.Writes {
		t.Errorf("SWAPDB on read-only = %+v", v)
	}

	// Per-connection stateful commands are refused everywhere.
	for _, cmd := range [][]string{
		{"READONLY"}, {"READWRITE"}, {"ASKING"},
		{"UNSUBSCRIBE", "c"}, {"PUNSUBSCRIBE", "c*"}, {"SUNSUBSCRIBE", "c"},
		{"CLIENT", "CACHING", "YES"}, {"CLIENT", "SETINFO", "LIB-NAME", "x"}, {"CLIENT", "CAPA", "redirect"},
	} {
		if v := ReviewRedis(dev, kv, cmd); v.Blocked == "" {
			t.Errorf("%v on dev was not blocked: %+v", cmd, v)
		}
	}

	// High-risk ACL and MODULE subcommands require confirmation on dev,
	// connection name on prod, and are refused on read-only.
	for _, cmd := range [][]string{
		{"ACL", "SETUSER", "alice", "on"},
		{"ACL", "LOAD"},
		{"MODULE", "LOAD", "/x.so"},
		{"MODULE", "LOADEX", "/x.so"},
	} {
		if v := ReviewRedis(dev, kv, cmd); v.Blocked != "" || !v.Confirm || v.TypeName || !v.Writes {
			t.Errorf("%v on dev = %+v", cmd, v)
		}
		if v := ReviewRedis(prod, kv, cmd); v.Blocked != "" || !v.Confirm || !v.TypeName || !v.Writes {
			t.Errorf("%v on prod = %+v", cmd, v)
		}
		if v := ReviewRedis(ro, kv, cmd); v.Blocked == "" {
			t.Errorf("%v on read-only = %+v", cmd, v)
		}
	}

	// CONFIG HELP is read-only and never flagged as changing server config.
	for _, cfg := range []*db.Config{dev, prod, ro} {
		if v := ReviewRedis(cfg, kv, []string{"CONFIG", "HELP"}); v.Blocked != "" || v.Confirm || v.Writes {
			t.Errorf("CONFIG HELP on %s = %+v", cfg.Name, v)
		}
	}
}
