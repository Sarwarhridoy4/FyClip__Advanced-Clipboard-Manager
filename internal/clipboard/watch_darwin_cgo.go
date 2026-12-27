//go:build darwin && cgo

package clipboard

/*
#cgo darwin LDFLAGS: -framework AppKit
long fyclip_pasteboard_change_count(void);
*/
import "C"

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// WatchChanges (cgo macOS): NSPasteboard offers no change
// notification to other processes; changeCount is the documented
// mechanism (what Maccy/Paste poll). Reading it is an in-process
// counter check — no process spawns and no payload reads while
// idle, unlike the exec-based polling used elsewhere (Phase 3).
// The payload itself is read through the normal path only after a
// change is observed. The loop cannot die unexpectedly, so onDead
// is never invoked.
func (nc *NativeClipboard) WatchChanges(ctx context.Context, onChange, onDead func()) (func(), bool) {
	var stopped atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		last := C.fyclip_pasteboard_change_count()
		t := time.NewTicker(100 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if stopped.Load() {
					return
				}
				if c := C.fyclip_pasteboard_change_count(); c != last {
					last = c
					onChange()
				}
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			stopped.Store(true)
			<-done
		})
	}, true
}
