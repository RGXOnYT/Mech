package mech

import "strings"

// Transcript search. The window searches the transcript it is showing; the
// count is per session, so it is recomputed whenever the transcript or the
// active tab changes.

// refreshSearch recomputes the match count for the active transcript.
func (a *App) refreshSearch() {
	n := 0
	if s := a.mgr.ActiveSession(); s != nil && a.searchQuery != "" {
		q := strings.ToLower(a.searchQuery)
		for _, e := range s.Transcript {
			if strings.Contains(strings.ToLower(e.Text), q) ||
				strings.Contains(strings.ToLower(e.Summary), q) {
				n++
			}
		}
	}
	a.searchTotal = n
	if a.searchMatch >= n {
		a.searchMatch = 0
	}
}

// searchNext moves to the next match, wrapping at the end.
func (a *App) searchNext() {
	if a.searchTotal == 0 {
		a.status = "No matches"
		return
	}
	a.searchMatch = (a.searchMatch + 1) % a.searchTotal
	a.scrollToMatch()
}

// searchPrev moves to the previous match, wrapping at the start.
func (a *App) searchPrev() {
	if a.searchTotal == 0 {
		return
	}
	a.searchMatch--
	if a.searchMatch < 0 {
		a.searchMatch = a.searchTotal - 1
	}
	a.scrollToMatch()
}

// scrollToMatch puts the current match in view.
func (a *App) scrollToMatch() {
	s := a.mgr.ActiveSession()
	if s == nil || a.searchTotal == 0 {
		return
	}
	q := strings.ToLower(a.searchQuery)
	seen := 0
	for i, e := range s.Transcript {
		if strings.Contains(strings.ToLower(e.Text), q) ||
			strings.Contains(strings.ToLower(e.Summary), q) {
			if seen == a.searchMatch {
				a.scroll = i
				return
			}
			seen++
		}
	}
}
