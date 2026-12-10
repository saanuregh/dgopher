// Package pins checks the engine pins: tables of the exact value each
// engine-dependent rule gives, keyed by engine. It imports nothing of the
// module, so the db package's own tests can use it.
package pins

import "testing"

// Engines are the engine IDs every pin covers: six engines and one no
// build knows. The IDs are db's, spelled out because db cannot be imported.
func Engines[E ~string]() []E {
	return []E{"postgres", "mysql", "clickhouse", "sqlite", "duckdb", "redis", "unknown"}
}

// Values checks the values produce gives against want, by key: each key
// given must be pinned with the same value, and each pinned key given. A
// value printed as "unpinned" is one the table lacks.
func Values(t *testing.T, name string, want map[string]string, produce func(add func(key, got string))) {
	t.Helper()
	seen := map[string]bool{}
	produce(func(key, got string) {
		t.Helper()
		if seen[key] {
			t.Fatalf("%s: key %q given twice", name, key)
		}
		seen[key] = true
		w, ok := want[key]
		switch {
		case !ok:
			t.Errorf("unpinned %s: %q: %q,", name, key, got)
		case got != w:
			t.Errorf("%s %s changed:\n got  %q\n want %q", name, key, got, w)
		}
	})
	for key := range want {
		if !seen[key] {
			t.Errorf("%s: %q is pinned but no longer given", name, key)
		}
	}
}
