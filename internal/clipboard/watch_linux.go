//go:build linux && !cgo

package clipboard

import "context"

// WatchChanges (no-cgo Linux): the wl-clipboard FIFO watcher needs
// no cgo; the X11/XFixes watcher does, so pure X11 sessions fall
// back to polling in no-cgo builds.
func (nc *NativeClipboard) WatchChanges(ctx context.Context, onChange, onDead func()) (func(), bool) {
	if nc.useWlclip {
		return watchWlClipboard(ctx, onChange, onDead)
	}
	return nil, false
}
