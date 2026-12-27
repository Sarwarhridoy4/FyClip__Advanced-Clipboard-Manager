//go:build (!linux && !windows && !darwin) || (darwin && !cgo)

package clipboard

import "context"

// WatchChanges is unavailable on this platform/build: the monitor
// falls back to adaptive polling.
func (nc *NativeClipboard) WatchChanges(ctx context.Context, onChange, onDead func()) (func(), bool) {
	return nil, false
}
