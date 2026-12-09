//go:build windows

package mech

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// DPAPI flags. UI_FORBIDDEN keeps a modal prompt from hanging the app; it does
// not affect scope. LOCAL_MACHINE is deliberately never set — that would make
// the blob readable by every account on the box.
const dpapiFlags = windows.CRYPTPROTECT_UI_FORBIDDEN

// protect seals plaintext with DPAPI in user scope.
func protect(plain []byte) ([]byte, error) {
	var in windows.DataBlob
	in.Size = uint32(len(plain))
	if len(plain) > 0 {
		in.Data = &plain[0]
	}

	var out windows.DataBlob
	if err := windows.CryptProtectData(&in, nil, nil, 0, nil, dpapiFlags, &out); err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))

	// Copy out before the deferred free: the returned slice must not alias
	// DPAPI-owned memory.
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil
}

// unprotect opens a DPAPI blob. A blob sealed by another account or a
// tampered one fails here, and callers treat that as an empty store.
func unprotect(blob []byte) ([]byte, error) {
	var in windows.DataBlob
	in.Size = uint32(len(blob))
	if len(blob) > 0 {
		in.Data = &blob[0]
	}

	var out windows.DataBlob
	if err := windows.CryptUnprotectData(&in, nil, nil, 0, nil, dpapiFlags, &out); err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))

	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil
}
