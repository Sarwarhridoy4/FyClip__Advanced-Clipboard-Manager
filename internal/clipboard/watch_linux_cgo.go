//go:build linux && cgo

package clipboard

/*
#cgo linux LDFLAGS: -lX11 -lXfixes
#include <X11/Xlib.h>
#include <X11/extensions/Xfixes.h>
#include <poll.h>
#include <stdlib.h>

// Select for selection-owner change notifications on the root
// window; returns the XFixes event base or -1 when unavailable.
static int fyclip_xfixes_select(Display *dpy, Atom sel) {
	int evbase = 0, errbase = 0;
	if (!XFixesQueryExtension(dpy, &evbase, &errbase)) return -1;
	XFixesSelectSelectionInput(dpy, DefaultRootWindow(dpy), sel,
		XFixesSetSelectionOwnerNotifyMask);
	XSync(dpy, False);
	return evbase;
}

// Returns 1 when the selection changed, 0 on timeout, -1 when the
// display connection died. Polls the X connection fd so the Go
// goroutine stays stoppable (a blocking XNextEvent cannot be
// safely interrupted by closing the display from another thread).
static int fyclip_poll_selection(Display *dpy, Atom sel, int evbase, int timeout_ms) {
	for (;;) {
		while (XPending(dpy) > 0) {
			XEvent ev;
			XNextEvent(dpy, &ev);
			if (ev.type == evbase + XFixesSelectionNotify) {
				XFixesSelectionNotifyEvent *e = (XFixesSelectionNotifyEvent *)&ev;
				if (e->selection == sel) return 1;
			}
		}
		struct pollfd pfd;
		pfd.fd = ConnectionNumber(dpy);
		pfd.events = POLLIN;
		pfd.revents = 0;
		int r = poll(&pfd, 1, timeout_ms);
		if (r == 0) return 0;
		if (r < 0) continue; // EINTR etc: re-check pending/stop
		if (pfd.revents & (POLLERR | POLLHUP | POLLNVAL)) return -1;
		if (!(pfd.revents & POLLIN)) return 0;
	}
}
*/
import "C"

import (
	"context"
	"sync"
	"sync/atomic"
	"unsafe"
)

// WatchChanges (cgo Linux): wl-clipboard FIFO watcher on Wayland,
// XFixes selection-owner events on X11. Either way: no idle polling
// reads while the clipboard is unchanged.
func (nc *NativeClipboard) WatchChanges(ctx context.Context, onChange, onDead func()) (func(), bool) {
	if nc.useWlclip {
		return watchWlClipboard(ctx, onChange, onDead)
	}
	return watchX11Clipboard(ctx, onChange, onDead)
}

func watchX11Clipboard(ctx context.Context, onChange, onDead func()) (func(), bool) {
	dpy := C.XOpenDisplay(nil)
	if dpy == nil {
		name := C.CString(":0")
		dpy = C.XOpenDisplay(name)
		C.free(unsafe.Pointer(name))
	}
	if dpy == nil {
		return nil, false
	}
	selName := C.CString("CLIPBOARD")
	sel := C.XInternAtom(dpy, selName, C.False)
	C.free(unsafe.Pointer(selName))

	evbase := C.fyclip_xfixes_select(dpy, sel)
	if evbase < 0 {
		C.XCloseDisplay(dpy)
		return nil, false
	}

	var stopped atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		for !stopped.Load() {
			if ctx.Err() != nil {
				return
			}
			r := C.fyclip_poll_selection(dpy, sel, evbase, 200)
			if r > 0 {
				onChange()
			} else if r < 0 {
				return
			}
		}
	}()
	go func() {
		<-done
		if !stopped.Load() && ctx.Err() == nil && onDead != nil {
			onDead()
		}
	}()

	var once sync.Once
	return func() {
		once.Do(func() {
			stopped.Store(true)
			<-done // bounded by the 200ms poll timeout
			C.XCloseDisplay(dpy)
		})
	}, true
}
