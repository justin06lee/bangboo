//go:build darwin && cgo

package local

/*
#cgo CFLAGS: -fobjc-arc -Wno-unused-command-line-argument
#cgo LDFLAGS: -framework Foundation -framework CoreMedia -framework CoreVideo -framework Accelerate -framework ScreenCaptureKit
#include "display_darwin_live.h"
*/
import "C"

import (
	"image"
	"sync"
	"time"
	"unsafe"
)

// The screen watched as it changes: a ScreenCaptureKit stream, started by
// the first frame asked for and stopped liveIdle after the last, so nothing
// runs while nobody watches. A whole screenshot per frame (CGDisplayCreateImage)
// takes some 60ms on a Mac mini, which held a live view to a dozen frames a
// second; a stream hands over its newest frame in a few.
const (
	liveFPS  = 30
	liveIdle = 3 * time.Second
	// How long a stream just started may take to deliver its first frame.
	liveFirst = 500 * time.Millisecond
	// After the stream would not start, the screenshot way is used until then.
	liveRetry = time.Minute
)

// liveC is the C side, as values, so a test can stand in for it.
type liveC struct {
	start func(w, h, fps int, cursor bool) int
	frame func(dst []byte, w, h int, seq *uint64) int
	stop  func()
}

var systemLive = liveC{
	start: func(w, h, fps int, cursor bool) int {
		c := C.int(0)
		if cursor {
			c = 1
		}
		return int(C.bb_live_start(C.int(w), C.int(h), C.int(fps), c))
	},
	frame: func(dst []byte, w, h int, seq *uint64) int {
		s := C.uint64_t(*seq)
		rc := int(C.bb_live_frame((*C.uint8_t)(unsafe.Pointer(&dst[0])), C.int(w), C.int(h), &s))
		*seq = uint64(s)
		return rc
	},
	stop: func() { C.bb_live_stop() },
}

const (
	liveOK      = int(C.BB_LIVE_OK)
	liveNone    = int(C.BB_LIVE_NONE)
	liveMissing = int(C.BB_LIVE_MISSING)
)

type liveStream struct {
	c liveC

	mu      sync.Mutex
	on      bool
	w, h    int
	cursor  bool
	seq     uint64
	last    *image.RGBA // the newest frame handed out
	off     *time.Timer
	failed  time.Time // when it last would not start
	missing bool      // this macOS has no ScreenCaptureKit
}

// frame is the newest picture of the screen at w x h, or nil when the stream
// can't give one and the caller should capture as before.
func (l *liveStream) frame(w, h int, cursor bool) *image.RGBA {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.missing || (!l.failed.IsZero() && time.Since(l.failed) < liveRetry) {
		return nil
	}
	if l.on && (l.w != w || l.h != h || l.cursor != cursor) {
		l.halt()
	}
	if !l.on {
		if rc := l.c.start(w, h, liveFPS, cursor); rc != liveOK {
			l.missing = rc == liveMissing
			l.failed = time.Now()
			return nil
		}
		l.on, l.w, l.h, l.cursor, l.seq, l.last = true, w, h, cursor, 0, nil
	}
	l.idleAfter()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	deadline := time.Now().Add(liveFirst)
	for {
		switch l.c.frame(img.Pix, w, h, &l.seq) {
		case liveOK:
			l.last = img
			return img
		case liveNone:
			if l.last != nil {
				return l.last
			}
			if time.Now().After(deadline) {
				return nil
			}
			time.Sleep(5 * time.Millisecond)
		default:
			// it stopped, or the screen changed size under it: start afresh next time
			l.halt()
			return nil
		}
	}
}

func (l *liveStream) idleAfter() {
	if l.off != nil {
		l.off.Stop()
	}
	l.off = time.AfterFunc(liveIdle, func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.halt()
	})
}

// halt stops the stream; l.mu is held.
func (l *liveStream) halt() {
	if l.on {
		l.c.stop()
	}
	l.on, l.last, l.seq = false, nil, 0
}
