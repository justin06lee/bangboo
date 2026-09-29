//go:build darwin && cgo

package local

/*
#include "display_darwin.h"
#include <ApplicationServices/ApplicationServices.h>
*/
import "C"

import "unicode/utf16"

// CGEventType, as an event that was kept says what it is. Checked against the
// system's own numbers, since a test that reads the wrong one proves nothing.
const (
	evLeftDown     = 1
	evLeftUp       = 2
	evRightDown    = 3
	evRightUp      = 4
	evMoved        = 5
	evLeftDrag     = 6
	evRightDrag    = 7
	evKeyDown      = 10
	evKeyUp        = 11
	evFlagsChanged = 12
	evScroll       = 22
	evOtherDown    = 25
	evOtherUp      = 26
	evOtherDrag    = 27
)

const _ = uint(C.kCGEventLeftMouseDown-evLeftDown) + uint(evLeftDown-C.kCGEventLeftMouseDown) +
	uint(C.kCGEventLeftMouseUp-evLeftUp) + uint(evLeftUp-C.kCGEventLeftMouseUp) +
	uint(C.kCGEventRightMouseDown-evRightDown) + uint(evRightDown-C.kCGEventRightMouseDown) +
	uint(C.kCGEventRightMouseUp-evRightUp) + uint(evRightUp-C.kCGEventRightMouseUp) +
	uint(C.kCGEventMouseMoved-evMoved) + uint(evMoved-C.kCGEventMouseMoved) +
	uint(C.kCGEventLeftMouseDragged-evLeftDrag) + uint(evLeftDrag-C.kCGEventLeftMouseDragged) +
	uint(C.kCGEventRightMouseDragged-evRightDrag) + uint(evRightDrag-C.kCGEventRightMouseDragged) +
	uint(C.kCGEventKeyDown-evKeyDown) + uint(evKeyDown-C.kCGEventKeyDown) +
	uint(C.kCGEventKeyUp-evKeyUp) + uint(evKeyUp-C.kCGEventKeyUp) +
	uint(C.kCGEventFlagsChanged-evFlagsChanged) + uint(evFlagsChanged-C.kCGEventFlagsChanged) +
	uint(C.kCGEventScrollWheel-evScroll) + uint(evScroll-C.kCGEventScrollWheel) +
	uint(C.kCGEventOtherMouseDown-evOtherDown) + uint(evOtherDown-C.kCGEventOtherMouseDown) +
	uint(C.kCGEventOtherMouseUp-evOtherUp) + uint(evOtherUp-C.kCGEventOtherMouseUp) +
	uint(C.kCGEventOtherMouseDragged-evOtherDrag) + uint(evOtherDrag-C.kCGEventOtherMouseDragged)

// sentEvent is an event that was made and kept, and not posted.
type sentEvent struct {
	Type     int
	Key      uint16
	Flags    uint64
	X, Y     float64
	Button   int64
	Clicks   int64
	DX, DY   int64
	Pressure float64
	ScrollV  int64
	ScrollH  int64
	Text     string
}

// recordEvents makes everything that would be posted be kept instead, until
// the returned function is called. Tests that drive input do it first, and
// only then: what is not recorded is sent to the screen the test runs on.
func recordEvents() (stop func()) {
	C.bb_record(1)
	return func() { C.bb_record(0) }
}

func recordedEvents() []sentEvent {
	var buf [256]C.bb_event
	n := int(C.bb_recorded(&buf[0], 256))
	out := make([]sentEvent, n)
	for i := range out {
		e := &buf[i]
		units := make([]uint16, e.n_units)
		for j := range units {
			units[j] = uint16(e.units[j])
		}
		out[i] = sentEvent{
			Type: int(e._type), Key: uint16(e.keycode), Flags: uint64(e.flags),
			X: float64(e.x), Y: float64(e.y),
			Button: int64(e.button), Clicks: int64(e.click_state), DX: int64(e.dx), DY: int64(e.dy),
			Pressure: float64(e.pressure), ScrollV: int64(e.scroll_v), ScrollH: int64(e.scroll_h),
			Text: string(utf16.Decode(units)),
		}
	}
	return out
}

// clearRecorded forgets what was kept, and goes on keeping.
func clearRecorded() { C.bb_record(1) }
