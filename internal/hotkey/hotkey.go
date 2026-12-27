// Package hotkey registers a single global keyboard shortcut
// (Phase 3, IMPROVEMENT.md U7): the Quick Panel is reachable from
// any application with Ctrl+Shift+V, instead of only F1-while-focused
// or the system tray.
//
// Linux/X11 grabs the key on the root window via libX11 (cgo); on a
// pure Wayland session there is no X11 root window to grab from and
// registration fails with ErrNoDisplay — callers should treat that
// as "fall back to F1/tray", not as a fatal error. Windows uses
// RegisterHotKey with a dedicated message-loop goroutine. macOS
// needs Carbon/CGo event registration and currently reports
// ErrUnsupported.
package hotkey

import "errors"

// Modifier bitmask for Register.
const (
	ModShift uint = 1 << iota
	ModCtrl
	ModAlt
	ModSuper
)

// ErrUnsupported is returned on platforms without an implementation.
var ErrUnsupported = errors.New("global hotkey unsupported on this platform")

// ErrNoDisplay is returned when no usable display server connection
// exists (e.g. pure Wayland, or DISPLAY unset).
var ErrNoDisplay = errors.New("no display available for global hotkey")

// ErrInvalidKey is returned for keys outside the supported set
// (single ASCII letters and digits).
var ErrInvalidKey = errors.New("global hotkey key must be a single ASCII letter or digit")

// Register grabs modifiers+key globally and invokes callback (on an
// arbitrary goroutine — callers must marshal to their UI thread)
// whenever the combination is pressed. The returned function
// unregisters; calling it more than once is safe.
//
// On Linux the grab is best-effort: if another application already
// owns the combination, registration fails.
func Register(modifiers uint, key rune, callback func()) (func(), error) {
	if callback == nil {
		return nil, errors.New("hotkey callback is nil")
	}
	if !validKey(key) {
		return nil, ErrInvalidKey
	}
	return registerHotkey(modifiers, key, callback)
}

func validKey(key rune) bool {
	return (key >= 'a' && key <= 'z') || (key >= 'A' && key <= 'Z') || (key >= '0' && key <= '9')
}
