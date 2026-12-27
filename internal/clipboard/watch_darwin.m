// NSPasteboard changeCount accessor for the macOS clipboard
// watcher (watch_darwin_cgo.go). Compiled only under cgo on darwin.
#import <AppKit/AppKit.h>

long fyclip_pasteboard_change_count(void) {
	NSPasteboard *pb = [NSPasteboard generalPasteboard];
	return (long)[pb changeCount];
}
