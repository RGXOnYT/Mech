//go:build !windows

package mech

import "errors"

// errNoDPAPI is returned for every seal/open attempt off Windows. There is
// deliberately no plaintext fallback: a silently unencrypted key file is a
// security bug wearing a convenience hat.
var errNoDPAPI = errors.New("keystore: Windows DPAPI is unavailable on this platform")

func protect([]byte) ([]byte, error) { return nil, errNoDPAPI }

func unprotect([]byte) ([]byte, error) { return nil, errNoDPAPI }
