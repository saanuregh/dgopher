//go:build !race

package testutil

import "time"

const waitTimeout = 20 * time.Second
