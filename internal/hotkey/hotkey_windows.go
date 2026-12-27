//go:build windows

package hotkey

import (
	"sync/atomic"
	"time"

	"golang.org/x/sys/windows"
)

const (
	modAlt   = 0x0001
	modCtrl  = 0x0002
	modShift = 0x0004
	modWin   = 0x0008
	modNoRepeat = 0x4000

	wmHotkey = 0x0312

	hotkeyID = 0xf000 + 1
)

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
		// Hidden owner window so messages have somewhere to go.
		className, _ := windows.UTF16PtrFromString("STATIC")
		hwnd, err := windows.CreateWindowEx(0, className, nil, 0, 0, 0, 0, 0, 0, 0, 0, nil)
		if err == nil {
			err = windows.RegisterHotKey(hwnd, hotkeyID, windowsModifiers(modifiers), vk)
		}
		resCh <- result{err: err, hwnd: hwnd}
		if err != nil {
			if hwnd != 0 {
				_ = windows.DestroyWindow(hwnd)
			}
			return
		}
		var msg windows.Msg
		for {
			// PeekMessage with a short timeout so quit is observed.
			ret, _, _ := windows.PeekMessage(&msg, hwnd, 0, 0, windows.PM_REMOVE)
			if ret != 0 {
				if msg.Message == wmHotkey && int(msg.WParam) == hotkeyID {
					callback()
					continue
				}
				windows.TranslateMessage(&msg)
				windows.DispatchMessage(&msg)
				continue
			}
			select {
			case <-quit:
				windows.UnregisterHotKey(hwnd, hotkeyID)
				_ = windows.DestroyWindow(hwnd)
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
