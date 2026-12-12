//go:build !windows

package main

// launchedFromTerminal is Windows-only detection; elsewhere the explicit
// flag/arg/env still work, and the cwd heuristic is skipped.
func launchedFromTerminal() bool { return false }
