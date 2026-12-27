// Carbon RegisterEventHotKey glue for the macOS global hotkey
// (hotkey_darwin_cgo.go). Compiled only under cgo on darwin.
#import <Carbon/Carbon.h>

static EventHotKeyRef gHotKeyRef = NULL;
static EventHandlerRef gHandlerRef = NULL;
static void (*gCallback)(void) = NULL;

static OSStatus FyclipHotKeyHandler(EventHandlerCallRef inHandlerCallRef,
									EventRef inEvent, void *inUserData) {
	(void)inHandlerCallRef;
	(void)inEvent;
	(void)inUserData;
	if (gCallback != NULL) {
		gCallback();
	}
	return noErr;
}

// Registers a system-wide hotkey. modifiers are Carbon modifier
// bits (cmdKey/shiftKey/optionKey/controlKey). Returns the OSStatus
// (0 == noErr) from RegisterEventHotKey.
long fyclip_hotkey_register(unsigned int modifiers, unsigned int keycode,
							void (*callback)(void)) {
	gCallback = callback;

	EventTypeSpec spec;
	spec.eventClass = kEventClassKeyboard;
	spec.eventKind = kEventHotKeyPressed;
	OSStatus status = InstallApplicationEventHandler(FyclipHotKeyHandler, 1,
													 &spec, NULL, &gHandlerRef);
	if (status != noErr) {
		return (long)status;
	}

	EventHotKeyID hid;
	hid.signature = (OSType)(('F' << 24) | ('C' << 16) | ('L' << 8) | 'A');
	hid.id = 1;
	status = RegisterEventHotKey((UInt32)keycode, (UInt32)modifiers, hid,
								 GetApplicationEventTarget(), 0, &gHotKeyRef);
	return (long)status;
}

void fyclip_hotkey_unregister(void) {
	if (gHotKeyRef != NULL) {
		UnregisterEventHotKey(gHotKeyRef);
		gHotKeyRef = NULL;
	}
	if (gHandlerRef != NULL) {
		RemoveEventHandler(gHandlerRef);
		gHandlerRef = NULL;
	}
	gCallback = NULL;
}
