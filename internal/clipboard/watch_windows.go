//go:build windows

package clipboard

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// WM_CLIPBOARDUPDATE: broadcast to clipboard-format listeners
// whenever the clipboard content changes.
const wmClipboardUpdate = 0x031D

const pmRemove = 0x0001

// x/sys/windows does not wrap the Win32 window/message APIs, so
// call user32 directly.
var (
	clipUser32                      = windows.NewLazySystemDLL("user32.dll")
	procCreateWindowExW             = clipUser32.NewProc("CreateWindowExW")
	procDestroyWindow               = clipUser32.NewProc("DestroyWindow")
	procPeekMessageW                = clipUser32.NewProc("PeekMessageW")
	procTranslateMessage            = clipUser32.NewProc("TranslateMessage")
	procDispatchMessageW            = clipUser32.NewProc("DispatchMessageW")
	procAddClipboardFormatListener  = clipUser32.NewProc("AddClipboardFormatListener")
	procRemoveClipboardFormatListener = clipUser32.NewProc("RemoveClipboardFormatListener")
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

// WatchChanges (Windows): registers a hidden window as a clipboard
// format listener and forwards WM_CLIPBOARDUPDATE events — no
// polling while idle (Phase 3).
func (nc *NativeClipboard) WatchChanges(ctx context.Context, onChange, onDead func()) (func(), bool) {
	hwnd, err := createHiddenWindow()
	if err != nil {
		return nil, false
	}
	r1, _, _ := procAddClipboardFormatListener.Call(uintptr(hwnd))
	if r1 == 0 {
		procDestroyWindow.Call(uintptr(hwnd))
		return nil, false
	}

	var stopped atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		var msg winMsg
		for !stopped.Load() && ctx.Err() == nil {
			r1, _, _ := procPeekMessageW.Call(
				uintptr(unsafe.Pointer(&msg)), uintptr(hwnd), 0, 0, pmRemove)
			if r1 != 0 {
				if msg.message == wmClipboardUpdate {
					onChange()
					continue
				}
				procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
				procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
				continue
			}
			time.Sleep(2 * time.Millisecond)
		}
		procRemoveClipboardFormatListener.Call(uintptr(hwnd))
		procDestroyWindow.Call(uintptr(hwnd))
	}()

	var once sync.Once
	return func() {
		once.Do(func() {
			stopped.Store(true)
			<-done
		})
	}, true
}
