//go:build !unix && !windows

package duckhome

import "os"

func lockFile(*os.File) error   { return nil }
func unlockFile(*os.File) error { return nil }
