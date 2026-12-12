//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// launchedFromTerminal reports whether our parent process is an interactive
// shell — the difference between `mech` typed at a prompt in a project
// folder and mech double-clicked (parent: explorer.exe), whose cwd is
// meaningless. The shell's cwd is the workspace the operator means.
func launchedFromTerminal() bool {
	ppid := os.Getppid()
	if ppid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(ppid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 512)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return false
	}
	name := strings.ToLower(filepath.Base(windows.UTF16ToString(buf[:size])))
	switch name {
	case "cmd.exe", "powershell.exe", "pwsh.exe", "windowsterminal.exe", "wt.exe", "code.exe", "cursor.exe":
		return true
	}
	return false
}
