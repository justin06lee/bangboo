//go:build darwin && cgo

// What the macOS display needs from CoreGraphics, the Accessibility API and
// the keyboard layout services. It is C and not Go because the calls are
// variadic, take CF types or hold on to a pointer, none of which cgo does from
// Go; what to do with them is decided in Go.

#ifndef BANGBOO_DISPLAY_DARWIN_H
#define BANGBOO_DISPLAY_DARWIN_H

#include <stdint.h>

// Permissions. Neither call prompts.
int bb_screen_allowed(void);
int bb_ax_trusted(void);

// The main display in points, and the pointer in points.
void bb_main_size(double *w, double *h);
void bb_pointer(double *x, double *y);

// Capture. A display image is drawn into buf, w*h RGBA, sRGB, opaque, scaled
// to fit: a Retina display's pixels come down to points here.
enum { BB_CAP_DISPLAY = 0, BB_CAP_WINDOWS = 1 };
enum { BB_CAP_OK = 0, BB_CAP_MISSING = 1, BB_CAP_NULL = 2, BB_CAP_DRAW = 3 };
int bb_capture(int how, uint8_t *buf, int w, int h);
// The same for a PNG that screencapture wrote.
int bb_capture_file(const char *path, uint8_t *buf, int w, int h);

// Events. Each posts and returns 0, or -1 if the system would not make one.
enum { BB_MOVE = 0, BB_DOWN = 1, BB_UP = 2, BB_DRAG = 3 };
int bb_mouse(int kind, double x, double y, int button, int64_t click_state, uint64_t flags, double dx, double dy);
int bb_key(uint16_t code, int down, uint64_t flags, int flags_changed);
int bb_text(uint16_t code, uint64_t flags, const uint16_t *units, int n);
int bb_scroll(int32_t vertical, int32_t horizontal, uint64_t flags);

// Events can be kept instead of posted, for tests. Turning it on or off drops
// what was kept.
typedef struct {
	int type;
	uint16_t keycode;
	uint64_t flags;
	double x, y;
	int64_t button, click_state, dx, dy;
	double pressure;
	int64_t scroll_v, scroll_h;
	int n_units;
	uint16_t units[32];
} bb_event;
void bb_record(int on);
int bb_recorded(bb_event *out, int max);

// The seconds within which two presses are a double click.
double bb_double_click_interval(void);

// What the keyboard types, by key code: plain in plain[], with shift in
// shifted[], n codes each. Returns how many it filled, or -1.
int bb_layout(uint16_t *plain, uint16_t *shifted, int n);

// Windows, front to back. The strings are malloc'd and owned by the array.
typedef struct {
	uint32_t id;
	int32_t pid;
	int32_t layer;
	double alpha;
	double x, y, w, h;
	char *owner;
	char *title;
} bb_window;
// Returns how many, or -1. front_pid is the pid of the frontmost app, or -1
// when the Accessibility API is not there to say.
int bb_windows(bb_window **out, int32_t *front_pid);
void bb_windows_free(bb_window *ws, int n);

enum { BB_ACT_ACTIVATE = 0, BB_ACT_CLOSE = 1, BB_ACT_PROBE = 2 };
enum {
	BB_OK = 0,
	BB_NO_WINDOW = 1,        // no such window any more
	BB_NOT_TRUSTED = 2,      // Accessibility is not granted
	BB_NO_AX_WINDOW = 3,     // the app does not show that window to Accessibility
	BB_NO_CLOSE_BUTTON = 4,  // it has no close button to press
	BB_AX_FAILED = 5         // the app refused; detail is the AXError
};
// Acts on a window by its id. PROBE only finds the window the same way and
// says how in detail: 1 by id, 2 by position and size. Otherwise detail is
// the AXError when the app refused.
int bb_window_action(uint32_t id, int action, int *detail);

#endif
