//go:build !race

package dataview

import "time"

const maxLargeFrameTime = 250 * time.Millisecond
