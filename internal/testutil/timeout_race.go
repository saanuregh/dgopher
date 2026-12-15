//go:build race

package testutil

import "time"

// Race instrumentation slows headless UI layout/paint frames ~4-5x on CI.
const waitTimeout = 60 * time.Second
