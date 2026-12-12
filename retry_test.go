package mech

import (
	"testing"
	"time"
)

// The retry ladder: powers of two up to 16s, then +1s steps — never
// doubling forever into minutes of dead air.
func TestRetryDelayLadder(t *testing.T) {
	want := []time.Duration{1, 2, 4, 8, 16, 17, 18, 19, 20}
	for i, w := range want {
		if got := retryDelay(i+1, time.Second); got != w*time.Second {
			t.Errorf("attempt %d delay = %v, want %ds", i+1, got, w)
		}
	}
	if got := retryDelay(3, 100*time.Millisecond); got != 400*time.Millisecond {
		t.Errorf("scaled delay = %v, want 400ms", got)
	}
	if maxAttempts != 12 {
		t.Errorf("maxAttempts = %d, want 12 (the ladder needs room to climb)", maxAttempts)
	}
}
