package widgets

// Characterization pins: what this package's engine-dependent rules
// give today, for each engine and for an ID no build knows. Each test
// reaches its rule through one local closure; when the rule moves into a
// per-engine method, re-point that closure and leave the pinned values
// alone. A value printed as "unpinned" is one the table lacks.

import (
	"fmt"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/testutil/pins"
)

var pinEngines = pins.Engines[db.Engine]()

// The tint of each engine's icon; grey for one without its own.
func TestPinEngineColor(t *testing.T) {
	color := func(e db.Engine) string {
		c := EngineColor(e)
		return fmt.Sprintf("#%02x%02x%02x%02x", c.R, c.G, c.B, c.A)
	}
	pins.Values(t, "engine color", map[string]string{
		"postgres":   "#336791ff",
		"mysql":      "#00758fff",
		"clickhouse": "#d4a10aff",
		"sqlite":     "#0f80ccff",
		"duckdb":     "#c49a00ff",
		"redis":      "#dc382dff",
		"unknown":    "#737373ff",
	}, func(add func(key, got string)) {
		for _, e := range pinEngines {
			add(string(e), color(e))
		}
	})
}
