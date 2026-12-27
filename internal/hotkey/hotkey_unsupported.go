//go:build (!linux && !windows && !darwin) || (!cgo && !windows)

package hotkey

// registerHotkey is unimplemented here: Linux without cgo, macOS
// without cgo, and other platforms. The cgo macOS build uses
// hotkey_darwin_cgo.go instead.
func registerHotkey(modifiers uint, key rune, callback func()) (func(), error) {
	return nil, ErrUnsupported
}
