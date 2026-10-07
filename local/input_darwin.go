//go:build darwin

package local

import (
	"fmt"
	"math"
	"time"
)

// The parts of driving the mouse and keyboard that are decisions and not calls
// into the system, kept apart so that they can be tested.

// clickSlop is how far, in points, a press may be from the first press of a
// run and still be part of the same double or triple click.
const clickSlop = 5.0

// clickTracker counts clicks the way macOS wants them counted. Nothing does it
// for a synthesized event: an application reads the click count off the event,
// so a double click is two events that say 1 and 2.
type clickTracker struct {
	btn  Button
	x, y float64 // where the run began, so that a slow crawl is not one click
	at   time.Time
	n    int
}

// press is the click count for a press of b at x, y at the time at, given the
// system's double-click interval, which is measured from press to press.
func (t *clickTracker) press(b Button, x, y float64, at time.Time, within time.Duration) int {
	if t.n > 0 && b == t.btn && at.Sub(t.at) <= within &&
		math.Abs(x-t.x) <= clickSlop && math.Abs(y-t.y) <= clickSlop {
		t.n++
	} else {
		t.btn, t.x, t.y, t.n = b, x, y, 1
	}
	t.at = at
	return t.n
}

// cgButton is the number CoreGraphics gives a button: 0 left, 1 right, 2 the
// rest, which is the wrong way round for anyone who counts left, middle, right.
func cgButton(b Button) (int, error) {
	switch b {
	case Left:
		return 0, nil
	case Right:
		return 1, nil
	case Middle:
		return 2, nil
	}
	return 0, fmt.Errorf("unknown button %d: left, middle or right", int(b))
}

// checkPoint refuses a point off the main display. The pointer would go there
// (onto another display, or nowhere), but nothing in a screenshot of the main
// display can be a reason to, so it is a mistake to say so and not to follow.
func checkPoint(x, y, w, h int) error {
	if x < 0 || y < 0 || x >= w || y >= h {
		return fmt.Errorf("%d,%d is off the screen, which is %dx%d: x is 0 to %d and y is 0 to %d", x, y, w, h, w-1, h-1)
	}
	return nil
}

// linesPerNotch is how far a wheel notch is: about three lines, as the desk's
// callers count, and as a mouse wheel does.
const linesPerNotch = 3

// maxNotches keeps a slip of a zero from sending the page to the end of the world.
const maxNotches = 1000

// scrollLines is a scroll in notches, where positive dy is further down the
// page and positive dx further right, as the lines CoreGraphics takes for its
// two wheels. Its positive is the other way, up and left, as it is for the
// deltas of every scroll event in AppKit, so both are turned round here.
func scrollLines(dx, dy int) (vertical, horizontal int32) {
	lines := func(n int) int32 {
		n = min(max(n, -maxNotches), maxNotches)
		return int32(-n * linesPerNotch)
	}
	return lines(dy), lines(dx)
}

// typeStep is one thing typed: a key, or a run of characters that no key makes.
// A key is Return, Tab, or a character that a key of the layout makes, which
// is sent as that key with the character on it; a run is only its characters.
type typeStep struct {
	code  uint16
	flags uint64
	text  []uint16 // UTF-16; empty for Return and Tab, whose keys say enough
	key   bool     // sent as the key with code
}

// maxRun is how many UTF-16 units go in one event: applications are known to
// cut a longer string short, and 20 is what none of them do.
const maxRun = 20

// typePlan is what typing text takes. Characters that a key of the layout
// makes are sent as that key, because to an application that reads key codes
// (a web page's shortcuts, an editor's vim mode) "j" is a J key and not a
// letter that came from nowhere. The rest, which is anything from é to an
// emoji, goes in runs of characters and needs no key. Newlines are Return and
// tabs are Tab; other control characters are typed as nothing.
func typePlan(text string, lay layout) []typeStep {
	var (
		steps []typeStep
		run   []uint16
	)
	flush := func() {
		if len(run) > 0 {
			steps = append(steps, typeStep{text: run})
			run = nil
		}
	}
	// With a layout in hand a character it has no key for is not typed with the
	// ANSI key that happens to make it on a US keyboard: that is another key
	// here. Without one, the US layout is the best guess there is.
	find := func(r rune) (keyPress, bool) {
		if len(lay) == 0 {
			k, ok := ansiKeys[r]
			return k, ok
		}
		k, ok := lay[r]
		return k, ok
	}
	rs := []rune(text)
	for i, r := range rs {
		switch {
		case r == '\r' && i+1 < len(rs) && rs[i+1] == '\n':
			// \r\n is one Return, and the \n makes it.
		case r == '\n' || r == '\r':
			flush()
			steps = append(steps, typeStep{code: keyReturn, key: true})
		case r == '\t':
			flush()
			steps = append(steps, typeStep{code: keyTab, key: true})
		case r == ' ':
			flush()
			steps = append(steps, typeStep{code: keySpace, text: units(r), key: true})
		case r < 0x20 || r == 0x7f:
		default:
			if k, ok := find(r); ok {
				flush()
				steps = append(steps, typeStep{code: k.code, flags: k.flags, text: units(r), key: true})
				continue
			}
			u := units(r)
			if len(run)+len(u) > maxRun {
				flush()
			}
			run = append(run, u...)
		}
	}
	flush()
	return steps
}
