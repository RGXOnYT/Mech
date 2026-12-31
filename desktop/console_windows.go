//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

// hideConsole keeps a helper process (yt-dlp, explorer) from flashing a
// console window in front of the frameless GUI. CREATE_NO_WINDOW.
func hideConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000}
}
