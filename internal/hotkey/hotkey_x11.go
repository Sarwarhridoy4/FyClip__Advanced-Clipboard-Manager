//go:build linux && cgo

package hotkey

/*
#cgo linux LDFLAGS: -lX11
#include <X11/Xlib.h>
#include <poll.h>
#include <stdlib.h>

static int fyclip_grab(Display *dpy, unsigned int modifiers, unsigned int keysym) {
	Window root = DefaultRootWindow(dpy);
	// Grab lock/key modifiers too, so CapsLock/NumLock don't break it.
	XGrabKey(dpy, XKeysymToKeycode(dpy, keysym), modifiers, root, False,
		GrabModeAsync, GrabModeAsync);
	XGrabKey(dpy, XKeysymToKeycode(dpy, keysym), modifiers | LockMask, root, False,
		GrabModeAsync, GrabModeAsync);
	XGrabKey(dpy, XKeysymToKeycode(dpy, keysym), modifiers | Mod2Mask, root, False,
		GrabModeAsync, GrabModeAsync);
	XGrabKey(dpy, XKeysymToKeycode(dpy, keysym), modifiers | LockMask | Mod2Mask, root, False,
		GrabModeAsync, GrabModeAsync);
	return XFlush(dpy);
}

static void fyclip_ungrab(Display *dpy, unsigned int modifiers, unsigned int keysym) {
	Window root = DefaultRootWindow(dpy);
	KeyCode kc = XKeysymToKeycode(dpy, keysym);
	XUngrabKey(dpy, kc, modifiers, root);
	XUngrabKey(dpy, kc, modifiers | LockMask, root);
	XUngrabKey(dpy, kc, modifiers | Mod2Mask, root);
	XUngrabKey(dpy, kc, modifiers | LockMask | Mod2Mask, root);
	XFlush(dpy);
}

// Polls the X connection for the grabbed keypress. Returns 1 on a
// hit, 0 on timeout, -1 if the display connection died. Poll-based
// (rather than blocking XNextEvent) so the Go goroutine can stop
// cleanly while another goroutine closes the display afterwards.
static int fyclip_wait_key_poll(Display *dpy, unsigned int keysym, int timeout_ms) {
	for (;;) {
		while (XPending(dpy) > 0) {
			XEvent ev;
			XNextEvent(dpy, &ev);
			if (ev.type == KeyPress && ev.xkey.keycode == XKeysymToKeycode(dpy, keysym)) {
				return 1;
			}
		}
		struct pollfd pfd;
		pfd.fd = ConnectionNumber(dpy);
		pfd.events = POLLIN;
		pfd.revents = 0;
		int r = poll(&pfd, 1, timeout_ms);
		if (r == 0) return 0;
		if (r < 0) continue;
		if (pfd.revents & (POLLERR | POLLHUP | POLLNVAL)) return -1;
		if (!(pfd.revents & POLLIN)) return 0;
	}
}

static int fyclip_last_error = 0;
static int fyclip_error_handler(Display *dpy, XErrorEvent *ev) {
	(void)dpy;
	fyclip_last_error = ev->error_code;
	return 0;
}

static int fyclip_grab_with_error(Display *dpy, unsigned int modifiers, unsigned int keysym) {
	int (*prev)(Display *, XErrorEvent *) = XSetErrorHandler(fyclip_error_handler);
	fyclip_last_error = 0;
	fyclip_grab(dpy, modifiers, keysym);
	XSync(dpy, False);
	XSetErrorHandler(prev);
	return fyclip_last_error;
}
*/
import "C"

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"unsafe"
)

// x11Modifiers maps our portable bitmask onto X11 modifier masks.
func x11Modifiers(m uint) uint {
	var out uint
	if m&ModShift != 0 {
		out |= uint(C.ShiftMask)
	}
	if m&ModCtrl != 0 {
		out |= uint(C.ControlMask)
	}
	if m&ModAlt != 0 {
		out |= uint(C.Mod1Mask)
	}
	if m&ModSuper != 0 {
		out |= uint(C.Mod4Mask)
	}
	return out
}

func registerHotkey(modifiers uint, key rune, callback func()) (func(), error) {
	cname := C.CString(":0")
	dpy := C.XOpenDisplay(cname)
	C.free(unsafe.Pointer(cname))
	if dpy == nil {
		// Try the environment display (handles Wayland's XWayland,
		// where DISPLAY is usually :0 but may differ).
		cname = C.CString("")
		dpy = C.XOpenDisplay(cname)
		C.free(unsafe.Pointer(cname))
	}
	if dpy == nil {
		return nil, ErrNoDisplay
	}
	// X11 errors arrive asynchronously via the default error
	// handler, which prints and exits the process. Install a
	// recording handler: register the key, then check whether the
	// grab failed (BadAccess) and return an error instead of dying.
	// The handler is C-side state; only one hotkey is supported.
	keysym := C.KeySym(uint(rune(strings.ToUpper(string(key))[0])))
	if err := grabOrError(dpy, x11Modifiers(modifiers), uint(keysym)); err != nil {
		C.XCloseDisplay(dpy)
		return nil, err
	}

	done := make(chan struct{})
	var closed atomic.Bool
	go func() {
		defer close(done)
		for !closed.Load() {
			r := C.fyclip_wait_key_poll(dpy, C.uint(keysym), 100)
			if r > 0 {
				if !closed.Load() {
					callback()
				}
			} else if r < 0 {
				return
			}
		}
	}()

	var once atomic.Bool
	unregister := func() {
		if !once.CompareAndSwap(false, true) {
			return
		}
		closed.Store(true)
		<-done // listener exited (bounded by the 100ms poll)
		C.fyclip_ungrab(dpy, C.uint(x11Modifiers(modifiers)), C.uint(keysym))
		C.XCloseDisplay(dpy)
	}
	return unregister, nil
}

func grabOrError(dpy *C.Display, modifiers, keysym uint) error {
	// XSetErrorHandler returns the previous handler; our handler
	// records the error code into a C global the helper reads.
	if C.fyclip_grab_with_error(dpy, C.uint(modifiers), C.uint(keysym)) != 0 {
		return errors.New("hotkey already registered by another application")
	}
	return nil
}
