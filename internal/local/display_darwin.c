//go:build darwin && cgo

#include "display_darwin.h"

#include <ApplicationServices/ApplicationServices.h>
#include <Carbon/Carbon.h>
#include <dlfcn.h>
#include <pthread.h>
#include <stdlib.h>
#include <string.h>

// ---- permissions ----------------------------------------------------------

int bb_screen_allowed(void) { return CGPreflightScreenCaptureAccess() ? 1 : 0; }
int bb_ax_trusted(void) { return AXIsProcessTrusted() ? 1 : 0; }

// ---- the display ----------------------------------------------------------

void bb_main_size(double *w, double *h) {
	CGRect b = CGDisplayBounds(CGMainDisplayID());
	*w = b.size.width;
	*h = b.size.height;
}

void bb_pointer(double *x, double *y) {
	CGEventRef e = CGEventCreate(NULL);
	CGPoint p = e ? CGEventGetLocation(e) : CGPointZero;
	if (e) CFRelease(e);
	*x = p.x;
	*y = p.y;
}

// ---- capture --------------------------------------------------------------

// Drawn into a context of the size wanted, so that CoreGraphics does the
// scaling and the color conversion to sRGB in one pass: on a Retina display the
// image is twice the size of the screen in each direction.
static int draw_into(CGImageRef img, uint8_t *buf, int w, int h) {
	CGColorSpaceRef cs = CGColorSpaceCreateWithName(kCGColorSpaceSRGB);
	CGContextRef ctx = CGBitmapContextCreate(buf, (size_t)w, (size_t)h, 8, (size_t)w * 4, cs,
	                                         kCGImageAlphaNoneSkipLast | kCGBitmapByteOrder32Big);
	CGColorSpaceRelease(cs);
	if (!ctx) return BB_CAP_DRAW;
	CGContextSetInterpolationQuality(ctx, kCGInterpolationHigh);
	CGContextDrawImage(ctx, CGRectMake(0, 0, w, h), img);
	CGContextRelease(ctx);
	// The fourth byte is skipped and not written, and a screen is opaque.
	for (size_t i = 3, n = (size_t)w * h * 4; i < n; i += 4) buf[i] = 255;
	return BB_CAP_OK;
}

// Both of these are marked unavailable in the macOS 15 SDK, in favor of
// ScreenCaptureKit, and still work: they are found at run time, which is what
// lets the code build at all, and which lets a macOS that has finally dropped
// them fall back to screencapture and not fail to start.
typedef CGImageRef (*display_image_fn)(CGDirectDisplayID);
typedef CGImageRef (*window_image_fn)(CGRect, CGWindowListOption, CGWindowID, CGWindowImageOption);

int bb_capture(int how, uint8_t *buf, int w, int h) {
	CGImageRef img = NULL;
	CGDirectDisplayID main = CGMainDisplayID();
	if (how == BB_CAP_DISPLAY) {
		display_image_fn f = (display_image_fn)dlsym(RTLD_DEFAULT, "CGDisplayCreateImage");
		if (!f) return BB_CAP_MISSING;
		img = f(main);
	} else {
		window_image_fn f = (window_image_fn)dlsym(RTLD_DEFAULT, "CGWindowListCreateImage");
		if (!f) return BB_CAP_MISSING;
		img = f(CGDisplayBounds(main), kCGWindowListOptionOnScreenOnly, kCGNullWindowID, kCGWindowImageDefault);
	}
	if (!img) return BB_CAP_NULL;
	int rc = draw_into(img, buf, w, h);
	CGImageRelease(img);
	return rc;
}

int bb_capture_file(const char *path, uint8_t *buf, int w, int h) {
	CFURLRef url = CFURLCreateFromFileSystemRepresentation(NULL, (const UInt8 *)path, (CFIndex)strlen(path), false);
	if (!url) return BB_CAP_NULL;
	CGImageSourceRef src = CGImageSourceCreateWithURL(url, NULL);
	CFRelease(url);
	if (!src) return BB_CAP_NULL;
	CGImageRef img = CGImageSourceCreateImageAtIndex(src, 0, NULL);
	CFRelease(src);
	if (!img) return BB_CAP_NULL;
	int rc = draw_into(img, buf, w, h);
	CGImageRelease(img);
	return rc;
}

// ---- events ---------------------------------------------------------------

// The events come from the HID system state, and every event has its flags set
// outright, so that the modifiers a person happens to be holding do not leak
// into what is posted, and the ones we hold do not depend on the system
// noticing them.
static CGEventSourceRef g_source;
static pthread_once_t g_source_once = PTHREAD_ONCE_INIT;
static void make_source(void) { g_source = CGEventSourceCreate(kCGEventSourceStateHIDSystemState); }
static CGEventSourceRef event_source(void) {
	pthread_once(&g_source_once, make_source);
	return g_source;
}

// Events can be kept instead of posted, which is how a test drives the real
// code, from a chord to a drag, with nothing sent to anyone's screen.
static pthread_mutex_t g_rec_lock = PTHREAD_MUTEX_INITIALIZER;
static int g_recording;
enum { MAX_RECORDED = 256 };
static CGEventRef g_rec[MAX_RECORDED];
static int g_nrec;

static void post(CGEventRef e) {
	pthread_mutex_lock(&g_rec_lock);
	int recording = g_recording;
	if (recording && g_nrec < MAX_RECORDED) g_rec[g_nrec++] = e, e = NULL;
	pthread_mutex_unlock(&g_rec_lock);
	if (recording) {
		if (e) CFRelease(e);
		return;
	}
	CGEventPost(kCGHIDEventTap, e);
	CFRelease(e);
}

void bb_record(int on) {
	pthread_mutex_lock(&g_rec_lock);
	for (int i = 0; i < g_nrec; i++) CFRelease(g_rec[i]);
	g_nrec = 0;
	g_recording = on;
	pthread_mutex_unlock(&g_rec_lock);
}

int bb_recorded(bb_event *out, int max) {
	pthread_mutex_lock(&g_rec_lock);
	int n = g_nrec < max ? g_nrec : max;
	for (int i = 0; i < n; i++) {
		CGEventRef e = g_rec[i];
		bb_event *o = &out[i];
		memset(o, 0, sizeof *o);
		CGPoint p = CGEventGetLocation(e);
		o->type = (int)CGEventGetType(e);
		o->keycode = (uint16_t)CGEventGetIntegerValueField(e, kCGKeyboardEventKeycode);
		o->flags = (uint64_t)CGEventGetFlags(e);
		o->x = p.x;
		o->y = p.y;
		o->button = CGEventGetIntegerValueField(e, kCGMouseEventButtonNumber);
		o->click_state = CGEventGetIntegerValueField(e, kCGMouseEventClickState);
		o->dx = CGEventGetIntegerValueField(e, kCGMouseEventDeltaX);
		o->dy = CGEventGetIntegerValueField(e, kCGMouseEventDeltaY);
		o->pressure = CGEventGetDoubleValueField(e, kCGMouseEventPressure);
		o->scroll_v = CGEventGetIntegerValueField(e, kCGScrollWheelEventDeltaAxis1);
		o->scroll_h = CGEventGetIntegerValueField(e, kCGScrollWheelEventDeltaAxis2);
		UniCharCount len = 0;
		if (o->type == kCGEventKeyDown || o->type == kCGEventKeyUp) {
			CGEventKeyboardGetUnicodeString(e, 32, &len, (UniChar *)o->units);
		}
		o->n_units = (int)len;
	}
	pthread_mutex_unlock(&g_rec_lock);
	return n;
}

int bb_mouse(int kind, double x, double y, int button, int64_t click_state, uint64_t flags, double dx, double dy) {
	CGEventType type;
	CGMouseButton b = button == 0 ? kCGMouseButtonLeft : button == 1 ? kCGMouseButtonRight : kCGMouseButtonCenter;
	switch (kind) {
	case BB_MOVE:
		type = kCGEventMouseMoved;
		b = kCGMouseButtonLeft;
		break;
	case BB_DOWN:
		type = button == 0 ? kCGEventLeftMouseDown : button == 1 ? kCGEventRightMouseDown : kCGEventOtherMouseDown;
		break;
	case BB_UP:
		type = button == 0 ? kCGEventLeftMouseUp : button == 1 ? kCGEventRightMouseUp : kCGEventOtherMouseUp;
		break;
	default:
		type = button == 0 ? kCGEventLeftMouseDragged : button == 1 ? kCGEventRightMouseDragged : kCGEventOtherMouseDragged;
		break;
	}
	CGEventRef e = CGEventCreateMouseEvent(event_source(), type, CGPointMake(x, y), b);
	if (!e) return -1;
	CGEventSetFlags(e, (CGEventFlags)flags);
	if (kind != BB_MOVE) {
		// The click count is read off the event, not worked out by the receiver.
		CGEventSetIntegerValueField(e, kCGMouseEventClickState, click_state);
		CGEventSetDoubleValueField(e, kCGMouseEventPressure, kind == BB_UP ? 0.0 : 1.0);
	}
	// Some applications drag by the deltas and not by where the pointer is.
	CGEventSetIntegerValueField(e, kCGMouseEventDeltaX, (int64_t)dx);
	CGEventSetIntegerValueField(e, kCGMouseEventDeltaY, (int64_t)dy);
	post(e);
	return 0;
}

int bb_key(uint16_t code, int down, uint64_t flags, int flags_changed) {
	CGEventRef e = CGEventCreateKeyboardEvent(event_source(), (CGKeyCode)code, down ? true : false);
	if (!e) return -1;
	// A modifier is not a key going down to the system but a change of flags,
	// which is what a keyboard sends for it.
	if (flags_changed) CGEventSetType(e, kCGEventFlagsChanged);
	CGEventSetFlags(e, (CGEventFlags)flags);
	post(e);
	return 0;
}

int bb_text(uint16_t code, uint64_t flags, const uint16_t *units, int n) {
	for (int down = 1; down >= 0; down--) {
		CGEventRef e = CGEventCreateKeyboardEvent(event_source(), (CGKeyCode)code, down ? true : false);
		if (!e) return -1;
		CGEventSetFlags(e, (CGEventFlags)flags);
		if (n > 0) CGEventKeyboardSetUnicodeString(e, (UniCharCount)n, (const UniChar *)units);
		post(e);
	}
	return 0;
}

int bb_scroll(int32_t vertical, int32_t horizontal, uint64_t flags) {
	CGEventRef e = CGEventCreateScrollWheelEvent(event_source(), kCGScrollEventUnitLine, 2, vertical, horizontal);
	if (!e) return -1;
	CGEventSetFlags(e, (CGEventFlags)flags);
	post(e);
	return 0;
}

double bb_double_click_interval(void) {
	double secs = 0.5;
	CFPropertyListRef v = CFPreferencesCopyValue(CFSTR("com.apple.mouse.doubleClickThreshold"),
	                                             kCFPreferencesAnyApplication, kCFPreferencesCurrentUser,
	                                             kCFPreferencesAnyHost);
	if (v) {
		double d;
		if (CFGetTypeID(v) == CFNumberGetTypeID() && CFNumberGetValue((CFNumberRef)v, kCFNumberDoubleType, &d) &&
		    d > 0 && d < 10)
			secs = d;
		CFRelease(v);
	}
	return secs;
}

int bb_layout(uint16_t *plain, uint16_t *shifted, int n) {
	// The ASCII-capable layout and not the current one: with a Cyrillic layout
	// selected, ctrl+c is still the key that types a c on the Latin one, which
	// is how macOS itself finds a shortcut.
	TISInputSourceRef src = TISCopyCurrentASCIICapableKeyboardLayoutInputSource();
	if (!src) return -1;
	CFDataRef data = (CFDataRef)TISGetInputSourceProperty(src, kTISPropertyUnicodeKeyLayoutData);
	if (!data) {
		CFRelease(src);
		return -1;
	}
	const UCKeyboardLayout *layout = (const UCKeyboardLayout *)CFDataGetBytePtr(data);
	UInt32 kbd = CGEventSourceGetKeyboardType(event_source());
	for (int code = 0; code < n; code++) {
		for (int with_shift = 0; with_shift < 2; with_shift++) {
			UInt32 dead = 0;
			UniChar chars[4];
			UniCharCount len = 0;
			OSStatus st = UCKeyTranslate(layout, (UInt16)code, kUCKeyActionDown,
			                             with_shift ? (shiftKey >> 8) & 0xFF : 0, kbd,
			                             kUCKeyTranslateNoDeadKeysBit, &dead, 4, &len, chars);
			(with_shift ? shifted : plain)[code] = (st == noErr && len == 1) ? chars[0] : 0;
		}
	}
	CFRelease(src);
	return n;
}

// ---- windows --------------------------------------------------------------

static double dict_number(CFDictionaryRef d, CFStringRef key, double dflt) {
	CFNumberRef n = (CFNumberRef)CFDictionaryGetValue(d, key);
	double v;
	if (n && CFGetTypeID(n) == CFNumberGetTypeID() && CFNumberGetValue(n, kCFNumberDoubleType, &v)) return v;
	return dflt;
}

static char *utf8_copy(CFStringRef s) {
	if (!s || CFGetTypeID(s) != CFStringGetTypeID()) return strdup("");
	CFIndex cap = CFStringGetMaximumSizeForEncoding(CFStringGetLength(s), kCFStringEncodingUTF8) + 1;
	char *buf = malloc((size_t)cap);
	if (!buf) return NULL;
	if (!CFStringGetCString(s, buf, cap, kCFStringEncodingUTF8)) buf[0] = 0;
	return buf;
}

// The pid of the app that has the keyboard. Only the Accessibility API says,
// and it may be slow to when an app hangs, so it is not waited on for long.
static int32_t front_pid(void) {
	if (!AXIsProcessTrusted()) return -1;
	int32_t pid = -1;
	AXUIElementRef sys = AXUIElementCreateSystemWide();
	if (!sys) return -1;
	AXUIElementSetMessagingTimeout(sys, 1.0);
	CFTypeRef app = NULL;
	if (AXUIElementCopyAttributeValue(sys, kAXFocusedApplicationAttribute, &app) == kAXErrorSuccess && app) {
		pid_t p;
		if (AXUIElementGetPid((AXUIElementRef)app, &p) == kAXErrorSuccess) pid = (int32_t)p;
		CFRelease(app);
	}
	CFRelease(sys);
	return pid;
}

int bb_windows(bb_window **out, int32_t *front) {
	*out = NULL;
	*front = -1;
	CFArrayRef list = CGWindowListCopyWindowInfo(kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements,
	                                             kCGNullWindowID);
	if (!list) return -1;
	CFIndex n = CFArrayGetCount(list);
	bb_window *ws = calloc(n > 0 ? (size_t)n : 1, sizeof(bb_window));
	if (!ws) {
		CFRelease(list);
		return -1;
	}
	int k = 0;
	for (CFIndex i = 0; i < n; i++) {
		CFDictionaryRef d = (CFDictionaryRef)CFArrayGetValueAtIndex(list, i);
		CGRect r = CGRectZero;
		CFDictionaryRef bd = (CFDictionaryRef)CFDictionaryGetValue(d, kCGWindowBounds);
		if (!bd || !CGRectMakeWithDictionaryRepresentation(bd, &r)) continue;
		bb_window *w = &ws[k++];
		w->id = (uint32_t)dict_number(d, kCGWindowNumber, 0);
		w->pid = (int32_t)dict_number(d, kCGWindowOwnerPID, -1);
		w->layer = (int32_t)dict_number(d, kCGWindowLayer, 0);
		w->alpha = dict_number(d, kCGWindowAlpha, 1);
		w->x = r.origin.x;
		w->y = r.origin.y;
		w->w = r.size.width;
		w->h = r.size.height;
		w->owner = utf8_copy((CFStringRef)CFDictionaryGetValue(d, kCGWindowOwnerName));
		// Without Screen Recording there is no name, and that is not an error.
		w->title = utf8_copy((CFStringRef)CFDictionaryGetValue(d, kCGWindowName));
	}
	CFRelease(list);
	*front = front_pid();
	*out = ws;
	return k;
}

void bb_windows_free(bb_window *ws, int n) {
	if (!ws) return;
	for (int i = 0; i < n; i++) {
		free(ws[i].owner);
		free(ws[i].title);
	}
	free(ws);
}

static int ax_rect(AXUIElementRef w, CGRect *r) {
	CFTypeRef p = NULL, s = NULL;
	CGPoint pt;
	CGSize sz;
	int ok = 0;
	if (AXUIElementCopyAttributeValue(w, kAXPositionAttribute, &p) == kAXErrorSuccess && p &&
	    AXUIElementCopyAttributeValue(w, kAXSizeAttribute, &s) == kAXErrorSuccess && s &&
	    AXValueGetValue((AXValueRef)p, kAXValueTypeCGPoint, &pt) && AXValueGetValue((AXValueRef)s, kAXValueTypeCGSize, &sz)) {
		*r = CGRectMake(pt.x, pt.y, sz.width, sz.height);
		ok = 1;
	}
	if (p) CFRelease(p);
	if (s) CFRelease(s);
	return ok;
}

static int near(double a, double b) { return a - b < 2 && b - a < 2; }

// The Accessibility element for a window that CoreGraphics knows by number.
// There is a private call that says which window an element is, which is what
// every window manager for macOS uses, and it is looked for and not linked, so
// that its going away costs the exact match and not the program. Without it
// the window is the one in that app with the same place, size and title.
static AXUIElementRef ax_find_window(AXUIElementRef app, uint32_t id, CGRect bounds, CFStringRef title, int *how) {
	CFArrayRef wins = NULL;
	if (AXUIElementCopyAttributeValue(app, kAXWindowsAttribute, (CFTypeRef *)&wins) != kAXErrorSuccess || !wins) return NULL;
	AXUIElementRef found = NULL;
	CFIndex n = CFArrayGetCount(wins);

	typedef AXError (*window_id_fn)(AXUIElementRef, CGWindowID *);
	window_id_fn window_id = (window_id_fn)dlsym(RTLD_DEFAULT, "_AXUIElementGetWindow");
	for (CFIndex i = 0; window_id && !found && i < n; i++) {
		AXUIElementRef w = (AXUIElementRef)CFArrayGetValueAtIndex(wins, i);
		CGWindowID wid = 0;
		if (window_id(w, &wid) == kAXErrorSuccess && wid == id) {
			found = (AXUIElementRef)CFRetain(w);
			*how = 1;
		}
	}
	for (CFIndex i = 0; !found && i < n; i++) {
		AXUIElementRef w = (AXUIElementRef)CFArrayGetValueAtIndex(wins, i);
		CGRect r;
		if (!ax_rect(w, &r) || !near(r.origin.x, bounds.origin.x) || !near(r.origin.y, bounds.origin.y) ||
		    !near(r.size.width, bounds.size.width) || !near(r.size.height, bounds.size.height))
			continue;
		CFTypeRef t = NULL;
		int same = 1;
		if (title && CFStringGetLength(title) > 0 &&
		    AXUIElementCopyAttributeValue(w, kAXTitleAttribute, &t) == kAXErrorSuccess && t) {
			same = CFGetTypeID(t) == CFStringGetTypeID() && CFStringCompare((CFStringRef)t, title, 0) == kCFCompareEqualTo;
		}
		if (t) CFRelease(t);
		if (same) {
			found = (AXUIElementRef)CFRetain(w);
			*how = 2;
		}
	}
	CFRelease(wins);
	return found;
}

int bb_window_action(uint32_t id, int action, int *detail) {
	*detail = 0;
	CFArrayRef list = CGWindowListCopyWindowInfo(kCGWindowListOptionIncludingWindow, id);
	CFDictionaryRef info = NULL;
	for (CFIndex i = 0; list && i < CFArrayGetCount(list); i++) {
		CFDictionaryRef d = (CFDictionaryRef)CFArrayGetValueAtIndex(list, i);
		if ((uint32_t)dict_number(d, kCGWindowNumber, 0) == id) info = d;
	}
	if (!info) {
		if (list) CFRelease(list);
		return BB_NO_WINDOW;
	}
	if (!AXIsProcessTrusted()) {
		CFRelease(list);
		return BB_NOT_TRUSTED;
	}
	pid_t pid = (pid_t)dict_number(info, kCGWindowOwnerPID, -1);
	CGRect bounds = CGRectZero;
	CFDictionaryRef bd = (CFDictionaryRef)CFDictionaryGetValue(info, kCGWindowBounds);
	if (bd) CGRectMakeWithDictionaryRepresentation(bd, &bounds);
	CFStringRef title = (CFStringRef)CFDictionaryGetValue(info, kCGWindowName);

	AXUIElementRef app = AXUIElementCreateApplication(pid);
	// A hung app would otherwise take six seconds to say so.
	AXUIElementSetMessagingTimeout(app, 2.0);
	int how = 0;
	AXUIElementRef win = ax_find_window(app, id, bounds, title, &how);
	CFRelease(list);
	if (!win) {
		CFRelease(app);
		return BB_NO_AX_WINDOW;
	}

	int rc = BB_OK;
	if (action == BB_ACT_PROBE) {
		*detail = how;
	} else if (action == BB_ACT_ACTIVATE) {
		// The app comes forward first, and then the window is raised within it:
		// the other way round, the app's own last window is what comes up.
		AXError front = AXUIElementSetAttributeValue(app, kAXFrontmostAttribute, kCFBooleanTrue);
		AXError raise = AXUIElementPerformAction(win, kAXRaiseAction);
		AXUIElementSetAttributeValue(win, kAXMainAttribute, kCFBooleanTrue);
		AXUIElementSetAttributeValue(win, kAXFocusedAttribute, kCFBooleanTrue);
		if (front != kAXErrorSuccess && raise != kAXErrorSuccess) {
			*detail = (int)raise;
			rc = BB_AX_FAILED;
		}
	} else {
		CFTypeRef button = NULL;
		if (AXUIElementCopyAttributeValue(win, kAXCloseButtonAttribute, &button) != kAXErrorSuccess || !button) {
			rc = BB_NO_CLOSE_BUTTON;
		} else {
			AXError press = AXUIElementPerformAction((AXUIElementRef)button, kAXPressAction);
			if (press != kAXErrorSuccess) {
				*detail = (int)press;
				rc = BB_AX_FAILED;
			}
			CFRelease(button);
		}
	}
	CFRelease(win);
	CFRelease(app);
	return rc;
}
