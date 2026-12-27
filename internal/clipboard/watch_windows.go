//go:build windows

package clipboard

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/windows"
)

// WM_CLIPBOARDUPDATE: broadcast to clipboard-format listeners
// whenever the clipboard content changes.
const wmClipboardUpdate = 0x031D

// WatchChanges (Windows): registers a hidden window as a clipboard
// format listener and forwards WM_CLIPBOARDUPDATE events — no
// polling while idle (Phase 3).
func (nc *NativeClipboard) WatchChanges(ctx context.Context, onChange, onDead func()) (func(), bool) {
	className, err := windows.UTF16PtrFromString("STATIC")
	if err != nil {
		return nil, false
	}
	hwnd, err := windows.CreateWindowEx(0, className, nil, 0, 0, 0, 0, 0, 0, 0, 0, nil)
	if err != nil {
		return nil, false
	}
	if err := windows.AddClipboardFormatListener(hwnd); err != nil {
		_ = windows.DestroyWindow(hwnd)
		return nil, false
	}

	var stopped atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		var msg windows.Msg
		for !stopped.Load() && ctx.Err() == nil {
			ret, _ := windows.PeekMessage(&msg, hwnd, 0, 0, windows.PM_REMOVE)
			if ret != 0 {
				if msg.Message == wmClipboardUpdate {
					onChange()
					continue
				}
				windows.TranslateMessage(&msg)
				windows.DispatchMessage(&msg)
				continue
			}
			time.Sleep(2 * time.Millisecond)
		}
		_ = windows.RemoveClipboardFormatListener(hwnd)
		_ = windows.DestroyWindow(hwnd)
	}()

	var once sync.Once
	return func() {
		once.Do(func() {
			stopped.Store(true)
			<-done
		})
	}, true
}
