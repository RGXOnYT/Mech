//go:build windows

package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// The desktop's work area is the screen minus the taskbar. A window is never
// restored larger than this: a window taller than the display puts its bottom
// off screen, which is what full screen used to leave behind.
var (
	user32               = windows.NewLazySystemDLL("user32.dll")
	procSystemParameters = user32.NewProc("SystemParametersInfoW")
)

const spiGetWorkArea = 0x0030

type winRect struct{ Left, Top, Right, Bottom int32 }

// workArea returns the size of the work area, or 0,0 when it cannot be read.
func workArea() (int, int) {
	var r winRect
	ret, _, _ := procSystemParameters.Call(uintptr(spiGetWorkArea), 0, uintptr(unsafe.Pointer(&r)), 0)
	if ret == 0 {
		return 0, 0
	}
	return int(r.Right - r.Left), int(r.Bottom - r.Top)
}
