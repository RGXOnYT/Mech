//go:build windows

package mech

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// Computer use (Hermes-style): drive the real desktop — move/click/type/keys
// via SendInput, screenshot via the existing capture. Every action is a
// tool call, so the approval gate asks first; this file only executes
// what was approved. Coordinates are physical screen pixels.
//
// The INPUT structs are defined locally: golang.org/x/sys/windows no
// longer exports the SendInput types at the paths older code used.

type winKEYBDINPUT struct {
	Vk        uint16
	Scan      uint16
	Flags     uint32
	Time      uint32
	ExtraInfo uintptr
}

type winMOUSEINPUT struct {
	Dx        int32
	Dy        int32
	MouseData uint32
	DwFlags   uint32
	Time      uint32
	ExtraInfo uintptr
}

type winHARDWAREINPUT struct {
	Msg    uint32
	ParamL uint16
	ParamH uint16
}

type winINPUT struct {
	Type  uint32
	Dummy struct {
		Mi winMOUSEINPUT
		Ki winKEYBDINPUT
		Hi winHARDWAREINPUT
	}
}

const (
	inputMouse    = 0
	inputKeyboard = 1

	mouseEventfMove     = 0x0001
	mouseEventfLeftDown = 0x0002
	mouseEventfLeftUp   = 0x0004
	mouseEventfWheel    = 0x0800
	mouseEventfAbsolute = 0x8000

	keyEventfKeyUp   = 0x0002
	keyEventfUnicode = 0x0004
	// smCXScreen/smCYScreen live in screen_windows.go (same package).
)

var (
	user32DLL     = syscall.NewLazyDLL("user32.dll")
	procSendInput = user32DLL.NewProc("SendInput")
	// procGetSystemMetrics lives in screen_windows.go (same package).
)

func sendInputs(inputs []winINPUT) {
	if len(inputs) == 0 {
		return
	}
	procSendInput.Call(uintptr(len(inputs)), uintptr(unsafe.Pointer(&inputs[0])), uintptr(unsafe.Sizeof(inputs[0])))
}

func getSystemMetric(idx int) int {
	r, _, _ := procGetSystemMetrics.Call(uintptr(idx))
	return int(int32(r))
}

// ComputerAction runs one computer-use action. Screenshot goes through
// the shared capture; everything else is SendInput.
func (w *Workspace) ComputerAction(action string, x, y, dy int, text, key, path string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "screenshot":
		data, err := CaptureScreen()
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(path) == "" {
			path = "computer-screenshot.png"
		}
		_ = CaptureSnapshot(w, "computer", []string{path})
		full, err := w.Resolve(path)
		if err != nil {
			return "", err
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(full, data, 0o644); err != nil {
			return "", err
		}
		return fmt.Sprintf("screenshot saved to %s (%d bytes)", path, len(data)), nil
	case "move":
		moveMouse(x, y)
		return fmt.Sprintf("moved mouse to %d,%d", x, y), nil
	case "click":
		moveMouse(x, y)
		sendInputs([]winINPUT{mouseInput(mouseEventfLeftDown, 0, 0, 0), mouseInput(mouseEventfLeftUp, 0, 0, 0)})
		return fmt.Sprintf("clicked at %d,%d", x, y), nil
	case "type":
		if text == "" {
			return "", fmt.Errorf("computer type needs text")
		}
		var inputs []winINPUT
		for _, r := range text {
			inputs = append(inputs, keyUnicodeInput(r, false), keyUnicodeInput(r, true))
		}
		sendInputs(inputs)
		return fmt.Sprintf("typed %q", text), nil
	case "key":
		if strings.TrimSpace(key) == "" {
			return "", fmt.Errorf("computer key needs a key (e.g. ctrl+c, enter, f5)")
		}
		if err := sendKeyCombo(key); err != nil {
			return "", err
		}
		return "pressed " + key, nil
	case "scroll":
		if dy == 0 {
			dy = -3
		}
		sendInputs([]winINPUT{mouseInput(mouseEventfWheel, 0, 0, uint32(dy*120))})
		return fmt.Sprintf("scrolled %+d click(s)", dy), nil
	default:
		return "", fmt.Errorf("unknown computer action %q (screenshot, click, move, type, key, scroll)", action)
	}
}

func mouseInput(flags uint32, dx, dy int32, data uint32) winINPUT {
	var in winINPUT
	in.Type = inputMouse
	in.Dummy.Mi = winMOUSEINPUT{Dx: dx, Dy: dy, MouseData: data, DwFlags: flags}
	return in
}

func keyUnicodeInput(r rune, up bool) winINPUT {
	flags := uint32(keyEventfUnicode)
	if up {
		flags |= keyEventfKeyUp
	}
	var in winINPUT
	in.Type = inputKeyboard
	in.Dummy.Ki = winKEYBDINPUT{Scan: uint16(r), Flags: flags}
	return in
}

func keyCodeInput(vk uint16, up bool) winINPUT {
	flags := uint32(0)
	if up {
		flags = keyEventfKeyUp
	}
	var in winINPUT
	in.Type = inputKeyboard
	in.Dummy.Ki = winKEYBDINPUT{Vk: vk, Flags: flags}
	return in
}

func moveMouse(x, y int) {
	sw := getSystemMetric(smCXScreen)
	sh := getSystemMetric(smCYScreen)
	if sw <= 1 {
		sw = 1
	}
	if sh <= 1 {
		sh = 1
	}
	dx := int32(x * 65535 / (sw - 1))
	dy := int32(y * 65535 / (sh - 1))
	sendInputs([]winINPUT{mouseInput(mouseEventfMove|mouseEventfAbsolute, dx, dy, 0)})
}

var comboModifiers = map[string]uint16{
	"ctrl": 0x11, "control": 0x11,
	"shift": 0x10,
	"alt":   0x12,
	"win":   0x5B, "cmd": 0x5B, "super": 0x5B, "meta": 0x5B,
}

var comboKeys = map[string]uint16{
	"enter": 0x0D, "tab": 0x09, "esc": 0x1B, "escape": 0x1B, "space": 0x20,
	"backspace": 0x08, "delete": 0x2E, "del": 0x2E,
	"up": 0x26, "down": 0x28, "left": 0x25, "right": 0x27,
	"home": 0x24, "end": 0x23, "pageup": 0x21, "pagedown": 0x22,
}

func sendKeyCombo(combo string) error {
	parts := strings.Split(strings.ToLower(combo), "+")
	var mods []uint16
	var key uint16
	seenKey := false
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if vk, ok := comboModifiers[p]; ok {
			mods = append(mods, vk)
			continue
		}
		if seenKey {
			return fmt.Errorf("key combo %q has more than one key", combo)
		}
		seenKey = true
		switch {
		case len(p) == 1 && p[0] >= 'a' && p[0] <= 'z':
			key = uint16(p[0] - 'a' + 'A')
		case len(p) == 1 && p[0] >= '0' && p[0] <= '9':
			key = uint16(p[0])
		case p[0] == 'f' && len(p) >= 2:
			var n int
			if _, err := fmt.Sscanf(p, "f%d", &n); err == nil && n >= 1 && n <= 12 {
				key = uint16(0x70 + n - 1)
			} else {
				return fmt.Errorf("unknown key %q", p)
			}
		default:
			vk, ok := comboKeys[p]
			if !ok {
				return fmt.Errorf("unknown key %q", p)
			}
			key = vk
		}
	}
	if !seenKey {
		return fmt.Errorf("key combo %q has no key", combo)
	}
	var inputs []winINPUT
	for _, m := range mods {
		inputs = append(inputs, keyCodeInput(m, false))
	}
	inputs = append(inputs, keyCodeInput(key, false), keyCodeInput(key, true))
	for i := len(mods) - 1; i >= 0; i-- {
		inputs = append(inputs, keyCodeInput(mods[i], true))
	}
	sendInputs(inputs)
	return nil
}
