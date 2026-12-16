package redis

import (
	"slices"
	"strings"
	"sync"
	"testing"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
)

func bruteCountUnder(keys []string, prefix string) int {
	n := 0
	for _, k := range keys {
		if strings.HasPrefix(k, prefix) {
			n++
		}
	}
	return n
}

func TestTreeFolderCounts(t *testing.T) {
	cases := []struct {
		name     string
		sep      string
		keys     []string
		prefixes []string
	}{
		{
			name: "nested default separator",
			sep:  "",
			keys: []string{
				"app:auth:token:1",
				"app:auth:token:2",
				"app:auth:session",
				"app:cache:1",
				"plain",
			},
			prefixes: []string{"", "app:", "app:auth:", "app:auth:token:", "app:cache:", "missing:"},
		},
		{
			name: "trailing, leading, consecutive separators and empty key",
			sep:  ":",
			keys: []string{
				"",
				":",
				":lead",
				"a:",
				"a:1",
				"a:b:",
				"a:b:1",
				"a::",
				"a::b",
			},
			prefixes: []string{"", ":", "a:", "a:b:", "a::", "other:"},
		},
		{
			name: "multi-char separator",
			sep:  "::",
			keys: []string{
				"a::b::1",
				"a::b::",
				"a:::b",
				"a::::c",
				"plain",
			},
			prefixes: []string{"", "a::", "a::b::", "a::::", "missing::"},
		},
		{
			name: "dot separator",
			sep:  ".",
			keys: []string{
				"svc.eu.api",
				"svc.eu.db",
				"svc.us.api",
				"colon:key",
			},
			prefixes: []string{"", "svc.", "svc.eu.", "svc.us.", "missing."},
		},
	}

	r := &Tab{
		conn:    &connection.Conn{Config: db.Config{Engine: db.Redis}},
		keyTree: keyTree{treeKey: -1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r.conn.Config.KeySeparator = tc.sep
			r.keys = slices.Clone(tc.keys)
			r.keySet = make(map[string]bool, len(tc.keys))
			for _, k := range tc.keys {
				r.keySet[k] = true
			}
			r.treeKey = -1
			r.buildTree()

			// Every folder emitted into r.children must match brute-force prefix count.
			for _, list := range r.children {
				for _, node := range list {
					if isFolder(node, r) {
						got := r.countUnder(node)
						want := bruteCountUnder(tc.keys, node)
						if got != want {
							t.Errorf("countUnder(%q) = %d, want %d", node, got, want)
						}
					}
				}
			}
			for _, p := range tc.prefixes {
				got := r.countUnder(p)
				want := bruteCountUnder(tc.keys, p)
				if got != want {
					t.Errorf("countUnder(%q) = %d, want %d", p, got, want)
				}
			}
		})
	}
}

func TestTreeFolderCountsAfterKeyUpdates(t *testing.T) {
	var mu sync.Mutex
	serverKeys := []string{
		"app:auth:token:1",
		"app:auth:token:2",
		"app:auth:session",
		"app:cache:1",
		"plain",
	}
	f := newFakeRedis(t, func(args []string) any {
		switch strings.ToUpper(args[0]) {
		case "SCAN":
			mu.Lock()
			out := slices.Clone(serverKeys)
			mu.Unlock()
			return []any{"0", out}
		case "DBSIZE":
			mu.Lock()
			n := int64(len(serverKeys))
			mu.Unlock()
			return n
		case "UNLINK", "DEL":
			return int64(1)
		}
		return unhandled{}
	})

	a, tt, _, r := openFake(t, f, db.Development)
	testutil.WaitFor(t, tt, "initial keys", func() bool { return len(r.keys) == 5 })
	tt.Frame()

	check := func(stage string, want map[string]int) {
		t.Helper()
		for prefix, w := range want {
			if got := r.countUnder(prefix); got != w {
				t.Errorf("%s: countUnder(%q) = %d, want %d", stage, prefix, got, w)
			}
		}
	}

	check("initial", map[string]int{
		"app:":            4,
		"app:auth:":       3,
		"app:auth:token:": 2,
		"app:cache:":      1,
		"missing:":        0,
	})

	// Delete one key in a nested folder.
	r.selected.Set("app:auth:token:1")
	r.askDelete("app:auth:token:1")
	if a.Discard == nil {
		t.Fatal("delete confirmation not requested")
	}
	a.Discard()
	a.Discard = nil
	testutil.WaitFor(t, tt, "first delete", func() bool { return len(r.keys) == 4 })
	tt.Frame()

	check("after deleting app:auth:token:1", map[string]int{
		"app:":            3,
		"app:auth:":       2,
		"app:auth:token:": 1,
		"app:cache:":      1,
	})

	// Delete the only key in app:cache:.
	r.selected.Set("app:cache:1")
	r.askDelete("app:cache:1")
	if a.Discard == nil {
		t.Fatal("delete confirmation not requested")
	}
	a.Discard()
	a.Discard = nil
	testutil.WaitFor(t, tt, "second delete", func() bool { return len(r.keys) == 3 })
	tt.Frame()

	check("after deleting app:cache:1", map[string]int{
		"app:":            2,
		"app:auth:":       2,
		"app:auth:token:": 1,
		"app:cache:":      0,
	})

	// Rescan with a completely different set of keys.
	mu.Lock()
	serverKeys = []string{"new:1", "new:sub:2"}
	mu.Unlock()
	r.rescan()
	testutil.WaitFor(t, tt, "rescan", func() bool { return !r.scanning.Peek() && r.scanDone.Peek() && len(r.keys) == 2 })
	tt.Frame()

	check("after rescan", map[string]int{
		"app:":      0,
		"app:auth:": 0,
		"new:":      2,
		"new:sub:":  1,
	})
}
