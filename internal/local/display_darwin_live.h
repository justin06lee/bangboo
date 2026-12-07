// The screen as a live stream (ScreenCaptureKit), for watching it: frames as
// the screen changes, at up to the rate asked, without taking a whole
// screenshot for each one.
#ifndef BB_DISPLAY_DARWIN_LIVE_H
#define BB_DISPLAY_DARWIN_LIVE_H

#include <stdint.h>

enum {
	BB_LIVE_OK = 0,
	BB_LIVE_NONE = 1,     // no frame newer than the one asked past
	BB_LIVE_MISSING = -1, // this macOS has no ScreenCaptureKit
	BB_LIVE_FAILED = -2,  // it would not start, or it stopped
	BB_LIVE_SIZE = -3,    // the frame is not the size asked for
};

// Start the main display's stream at w x h, at most fps frames a second, the
// pointer drawn in when cursor. Waits for it to start, up to a few seconds.
int bb_live_start(int w, int h, int fps, int cursor);
// Copy the newest frame, as RGBA w x h, into dst, if it is newer than *seq;
// *seq becomes its number.
int bb_live_frame(uint8_t *dst, int w, int h, uint64_t *seq);
void bb_live_stop(void);

#endif
