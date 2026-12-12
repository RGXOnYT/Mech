//go:build windows

package mech

import (
	"os/exec"
	"syscall"
)

// hideConsole keeps MCP server processes from flashing a console window
// when the parent is the frameless GUI. CREATE_NO_WINDOW.
func hideConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000}
}
