//go:build !windows

package mech

import "fmt"

// CaptureScreen has no meaning without a desktop to capture.
func CaptureScreen() ([]byte, error) {
	return nil, fmt.Errorf("screenshots need Windows")
}
