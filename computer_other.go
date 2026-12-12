//go:build !windows

package mech

import "fmt"

// ComputerAction is Windows-only (SendInput); elsewhere it says so plainly
// instead of pretending.
func (w *Workspace) ComputerAction(action string, x, y, dy int, text, key, path string) (string, error) {
	return "", fmt.Errorf("the computer tool is Windows-only on this build")
}
