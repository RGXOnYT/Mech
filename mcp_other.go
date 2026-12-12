//go:build !windows

package mech

import "os/exec"

// hideConsole is a no-op off Windows: there is no console to hide.
func hideConsole(cmd *exec.Cmd) {}
