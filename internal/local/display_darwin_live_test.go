//go:build darwin && cgo

package local

import (
	"sync"
	"testing"
	"time"
)

// fakeLive is ScreenCaptureKit as a test answers for it.
type fakeLive struct {
	mu      sync.Mutex
	startRC int
	starts  int
	stops   int
	seq     uint64
}

func (f *fakeLive) c() liveC {
	return liveC{
		start: func(w, h, fps int, cursor bool) int {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.starts++
			return f.startRC
		},
		frame: func(dst []byte, w, h int, seq *uint64) int {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.seq == *seq {
				return liveNone
			}
			dst[0] = byte(f.seq)
			*seq = f.seq
			return liveOK
		},
		stop: func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.stops++
		},
	}
}

func TestLiveStreamStartsOnceAndHandsOverTheNewestFrame(t *testing.T) {
	f := &fakeLive{startRC: liveOK, seq: 1}
	l := liveStream{c: f.c()}
	a := l.frame(4, 2, true)
	if a == nil || a.Pix[0] != 1 {
		t.Fatalf("first frame: %v", a)
	}
	// unchanged: the same frame again, no new start
	if b := l.frame(4, 2, true); b != a {
		t.Fatalf("an unchanged screen should hand back the last frame")
	}
	f.mu.Lock()
	f.seq = 2
	f.mu.Unlock()
	if c := l.frame(4, 2, true); c == nil || c.Pix[0] != 2 || c == a {
		t.Fatalf("a changed screen is a new frame: %v", c)
	}
	if f.starts != 1 {
		t.Fatalf("started %d times, want once", f.starts)
	}
	// another size starts it again at that size
	l.frame(8, 4, true)
	if f.starts != 2 || f.stops != 1 {
		t.Fatalf("resized: starts %d stops %d", f.starts, f.stops)
	}
}

func TestLiveStreamFallsBackWhenItCannotStart(t *testing.T) {
	f := &fakeLive{startRC: liveMissing, seq: 1}
	l := liveStream{c: f.c()}
	if l.frame(4, 2, true) != nil || l.frame(4, 2, true) != nil {
		t.Fatal("no ScreenCaptureKit: the caller captures as before")
	}
	if f.starts != 1 {
		t.Fatalf("a macOS without it is asked once, not %d times", f.starts)
	}
}

func TestLiveStreamStopsWhenNobodyWatches(t *testing.T) {
	f := &fakeLive{startRC: liveOK, seq: 1}
	l := liveStream{c: f.c()}
	l.frame(4, 2, true)
	time.Sleep(liveIdle + 200*time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stops != 1 {
		t.Fatalf("stops %d after %v idle, want 1", f.stops, liveIdle)
	}
}
