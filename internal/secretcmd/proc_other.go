//go:build !unix

package secretcmd

import "os/exec"

func isolateProcess(*exec.Cmd) {}
