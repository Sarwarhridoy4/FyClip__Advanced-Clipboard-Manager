//go:build darwin && cgo

package hotkey

/*
#cgo darwin LDFLAGS: -framework Carbon
long fyclip_hotkey_register(unsigned int modifiers, unsigned int keycode, void (*callback)(void));
void fyclip_hotkey_unregister(void);
void fyclipHotkeyFired(void);
*/
import "C"

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
)

// Carbon modifier bits (HIToolbox/Events.h values).
const (
	carbonCmd     = 256
	carbonShift   = 512
	carbonOption  = 2048
	carbonControl = 4096
)

// kVK_ANSI_* key codes (HIToolbox/Events.h).
var darwinKeycodes = map[rune]uint32{
	'a': 0, 's': 1, 'd': 2, 'f': 3, 'g': 5, 'h': 4, 'j': 38, 'k': 40,
	'l': 37, 'q': 12, 'w': 13, 'e': 14, 'r': 15, 't': 17, 'y': 16,
	'u': 32, 'i': 34, 'o': 31, 'p': 35, 'b': 11, 'n': 45, 'm': 46,
	'z': 6, 'x': 7, 'c': 8, 'v': 9,
	'1': 18, '2': 19, '3': 20, '4': 21, '5': 23, '6': 22, '7': 26,
	'8': 28, '9': 25, '0': 29,
}

var darwinCallback atomic.Value // stores func()

// fyclipHotkeyFired is invoked from the Carbon event handler (main
// thread) whenever the hotkey fires.
//
//export fyclipHotkeyFired
func fyclipHotkeyFired() {
	if v := darwinCallback.Load(); v != nil {
		if cb, ok := v.(func()); ok && cb != nil {
			cb()
		}
	}
}

func carbonModifiers(m uint) uint32 {
	var out uint32
	if m&ModShift != 0 {
		out |= carbonShift
	}
	if m&ModCtrl != 0 {
		out |= carbonControl
	}
	if m&ModAlt != 0 {
		out |= carbonOption
	}
	if m&ModSuper != 0 {
		out |= carbonCmd
	}
	return out
}

func registerHotkey(modifiers uint, key rune, callback func()) (func(), error) {
	keycode, ok := darwinKeycodes[rune(strings.ToLower(string(key))[0])]
	if !ok {
		return nil, ErrInvalidKey
	}
	darwinCallback.Store(callback)
	status := C.fyclip_hotkey_register(C.uint(carbonModifiers(modifiers)), C.uint(keycode), C.fyclipHotkeyFired)
	if status != 0 {
		darwinCallback.Store(func() {})
		return nil, fmt.Errorf("RegisterEventHotKey failed: OSStatus %d", int(status))
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			C.fyclip_hotkey_unregister()
			darwinCallback.Store(func() {})
		})
	}, nil
}
