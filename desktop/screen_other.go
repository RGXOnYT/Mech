//go:build !windows

package main

// workArea has no meaning without a desktop to measure. The window keeps the
// size it had.
func workArea() (int, int) { return 0, 0 }
