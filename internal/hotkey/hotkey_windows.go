//go:build windows

package hotkey

import (
	"errors"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	modAlt      = 0x0001
	modCtrl     = 0x0002
	modShift    = 0x0004
	modWin      = 0x0008
	modNoRepeat = 0x4000

	wmHotkey = 0x0312
	pmRemove = 0x0001

	hotkeyID = 0xf000 + 1
)

// x/sys/windows is a syscall-level package: it does not wrap the
// Win32 window/message APIs, so call user32 directly.
var (
	user32                 = windows.NewLazySystemDLL("user32.dll")
	procCreateWindowExW    = user32.NewProc("CreateWindowExW")
	procDestroyWindow      = user32.NewProc("DestroyWindow")
	procRegisterHotKey     = user32.NewProc("RegisterHotKey")
	procUnregisterHotKey   = user32.NewProc("UnregisterHotKey")
	procPeekMessageW       = user32.NewProc("PeekMessageW")
	procTranslateMessage   = user32.NewProc("TranslateMessage")
	procDispatchMessageW   = user32.NewProc("DispatchMessageW")
)

// winMsg mirrors the Win32 MSG structure (x64 layout).
type winMsg struct {
	hwnd    windows.Handle
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	ptX     int32
	ptY     int32
}

func windowsModifiers(m uint) uint32 {
	var out uint32
	if m&ModShift != 0 {
		out |= modShift
	}
	if m&ModCtrl != 0 {
		out |= modCtrl
	}
	if m&ModAlt != 0 {
		out |= modAlt
	}
	if m&ModSuper != 0 {
		out |= modWin
	}
	return out | modNoRepeat
}

func createHiddenWindow() (windows.Handle, error) {
	className, err := windows.UTF16PtrFromString("STATIC")
	if err != nil {
		return 0, err
	}
	r1, _, callErr := procCreateWindowExW.Call(
		0, uintptr(unsafe.Pointer(className)), 0, 0,
		0, 0, 0, 0, 0, 0, 0, 0)
	if r1 == 0 {
		if callErr != nil {
			return 0, callErr
		}
		return 0, errors.New("CreateWindowExW failed")
	}
	return windows.Handle(r1), nil
}

func registerHotkey(modifiers uint, key rune, callback func()) (func(), error) {
	// Virtual-key codes: '0'-'9' and 'A'-'Z' are contiguous.
	var vk uint32
	switch {
	case key >= 'a' && key <= 'z':
		vk = uint32(key - 'a' + 'A')
	case key >= 'A' && key <= 'Z':
		vk = uint32(key)
	case key >= '0' && key <= '9':
		vk = uint32(key)
	}

	// Register from a dedicated goroutine that also pumps messages;
	// RegisterHotKey attaches to the calling thread's queue.
	type result struct {
		err  error
		hwnd windows.Handle
	}
	resCh := make(chan result, 1)
	quit := make(chan struct{})
	go func() {
		hwnd, err := createHiddenWindow()
		if err == nil {
			r1, _, callErr := procRegisterHotKey.Call(
				uintptr(hwnd), uintptr(hotkeyID), uintptr(windowsModifiers(modifiers)), uintptr(vk))
			if r1 == 0 {
				err = callErr
				if err == nil {
					err = errors.New("RegisterHotKey failed (hotkey may be taken)")
				}
			}
		}
		resCh <- result{err: err, hwnd: hwnd}
		if err != nil {
			if hwnd != 0 {
				procDestroyWindow.Call(uintptr(hwnd))
			}
			return
		}
		var msg winMsg
		for {
			// PeekMessage in a loop so quit is observed promptly.
			r1, _, _ := procPeekMessageW.Call(
				uintptr(unsafe.Pointer(&msg)), uintptr(hwnd), 0, 0, pmRemove)
			if r1 != 0 {
				if msg.message == wmHotkey && msg.wParam == hotkeyID {
					callback()
					continue
				}
				procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
				procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
				continue
			}
			select {
			case <-quit:
				procUnregisterHotKey.Call(uintptr(hwnd), uintptr(hotkeyID))
				procDestroyWindow.Call(uintptr(hwnd))
				return
			default:
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	res := <-resCh
	if res.err != nil {
		// Thread already returned (err != nil path exits the goroutine).
		return nil, res.err
	}
	var once atomic.Bool
	return func() {
		if !once.CompareAndSwap(false, true) {
			return
		}
		close(quit)
	}, nil
}
