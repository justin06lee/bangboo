//go:build darwin && cgo

package local

import (
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
)

// These drive the real code that makes and posts events, with the events kept
// and not posted: nothing here is sent to the screen the test runs on, which is
// someone's. So every test that presses anything starts from rig, and nothing
// that is not started from it may press anything. The clock, the double-click
// interval and the keyboard layout are the test's to say.

type rig struct {
	*macDisplay
	clock    time.Time
	arrivals [][2]float64
}

func newRig(t *testing.T) *rig {
	t.Helper()
	t.Cleanup(recordEvents())
	r := &rig{macDisplay: granted(), clock: time.Unix(1_000_000, 0)}
	r.now = func() time.Time { return r.clock }
	r.dblClick = func() time.Duration { return 500 * time.Millisecond }
	r.layoutOf = func() layout { return layout{} } // the US layout stands in
	r.arrived = func(x, y float64) error {
		r.arrivals = append(r.arrivals, [2]float64{x, y})
		return nil
	}
	if _, _, err := r.Size(); err != nil {
		t.Skip("no display:", err)
	}
	return r
}

func (r *rig) advance(ms int) { r.clock = r.clock.Add(time.Duration(ms) * time.Millisecond) }

func (r *rig) must(t *testing.T, errs ...error) {
	t.Helper()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

// click is a press and a release, as Desk makes one.
func (r *rig) click(t *testing.T, b Button) {
	t.Helper()
	r.must(t, r.Button(b, true), r.Button(b, false))
}

func types(evs []sentEvent) []int {
	var out []int
	for _, e := range evs {
		out = append(out, e.Type)
	}
	return out
}

func clicks(evs []sentEvent) []int64 {
	var out []int64
	for _, e := range evs {
		out = append(out, e.Clicks)
	}
	return out
}

func TestRecordedClick(t *testing.T) {
	r := newRig(t)
	px, py := r.pointer()
	r.click(t, Left)
	evs := recordedEvents()
	if !reflect.DeepEqual(types(evs), []int{evLeftDown, evLeftUp}) {
		t.Fatalf("events = %v", types(evs))
	}
	for i, e := range evs {
		if e.X != px || e.Y != py {
			t.Errorf("event %d is at %g,%g, the pointer is at %g,%g", i, e.X, e.Y, px, py)
		}
		if e.Clicks != 1 || e.Flags != 0 || e.Button != 0 {
			t.Errorf("event %d: clicks %d, flags %#x, button %d", i, e.Clicks, e.Flags, e.Button)
		}
	}
	if evs[0].Pressure != 1 || evs[1].Pressure != 0 {
		t.Errorf("pressure is %g down and %g up, want 1 and 0", evs[0].Pressure, evs[1].Pressure)
	}
}

func TestRecordedDoubleAndTripleClick(t *testing.T) {
	r := newRig(t)
	for i := 0; i < 3; i++ {
		r.click(t, Left)
		r.advance(60) // what Desk waits between the presses of a double click
	}
	evs := recordedEvents()
	if want := []int64{1, 1, 2, 2, 3, 3}; !reflect.DeepEqual(clicks(evs), want) {
		t.Errorf("click counts = %v, want %v: a release says what its press did", clicks(evs), want)
	}
}

func TestRecordedSlowClicksAreSingles(t *testing.T) {
	r := newRig(t)
	r.click(t, Left)
	r.advance(600)
	r.click(t, Left)
	if got, want := clicks(recordedEvents()), []int64{1, 1, 1, 1}; !reflect.DeepEqual(got, want) {
		t.Errorf("click counts = %v, want %v", got, want)
	}
}

func TestRecordedTheIntervalIsTheSystems(t *testing.T) {
	r := newRig(t)
	r.dblClick = func() time.Duration { return 2 * time.Second } // a slow setting
	r.click(t, Left)
	r.advance(1500)
	r.click(t, Left)
	if got, want := clicks(recordedEvents()), []int64{1, 1, 2, 2}; !reflect.DeepEqual(got, want) {
		t.Errorf("with a 2 s interval, click counts = %v, want %v", got, want)
	}
}

func TestRecordedOtherButtons(t *testing.T) {
	r := newRig(t)
	r.click(t, Right)
	r.click(t, Middle)
	evs := recordedEvents()
	if want := []int{evRightDown, evRightUp, evOtherDown, evOtherUp}; !reflect.DeepEqual(types(evs), want) {
		t.Fatalf("events = %v, want %v", types(evs), want)
	}
	if evs[0].Button != 1 || evs[2].Button != 2 {
		t.Errorf("button numbers: right %d, middle %d; want 1 and 2", evs[0].Button, evs[2].Button)
	}
	// Two buttons pressed in turn are not one run of clicks.
	if want := []int64{1, 1, 1, 1}; !reflect.DeepEqual(clicks(evs), want) {
		t.Errorf("click counts = %v, want %v", clicks(evs), want)
	}
}

func TestRecordedReleaseWithoutPress(t *testing.T) {
	r := newRig(t)
	r.must(t, r.Button(Left, false))
	evs := recordedEvents()
	if len(evs) != 1 || evs[0].Type != evLeftUp || evs[0].Clicks != 1 {
		t.Errorf("events = %+v", evs)
	}
}

func TestRecordedMoveAndDrag(t *testing.T) {
	r := newRig(t)
	px, py := r.pointer()
	r.must(t,
		r.MoveTo(100, 100),
		r.Button(Left, true),
		r.MoveTo(120, 110),
		r.MoveTo(140, 130),
		r.Button(Left, false),
		r.MoveTo(300, 300),
	)
	evs := recordedEvents()
	want := []int{evMoved, evLeftDown, evLeftDrag, evLeftDrag, evLeftUp, evMoved}
	if !reflect.DeepEqual(types(evs), want) {
		t.Fatalf("events = %v, want %v: while a button is down, movement is a drag", types(evs), want)
	}
	if evs[0].X != 100 || evs[0].Y != 100 || evs[0].DX != int64(100-px) || evs[0].DY != int64(100-py) {
		t.Errorf("first move = %+v, from %g,%g", evs[0], px, py)
	}
	for _, i := range []int{2, 3} {
		if evs[i].Clicks != 1 || evs[i].Pressure != 1 {
			t.Errorf("drag event %d: clicks %d, pressure %g", i, evs[i].Clicks, evs[i].Pressure)
		}
	}
	if evs[2].X != 120 || evs[2].Y != 110 || evs[3].X != 140 || evs[3].Y != 130 {
		t.Errorf("drag went to %g,%g then %g,%g", evs[2].X, evs[2].Y, evs[3].X, evs[3].Y)
	}
	// Every move waited for the pointer to be where it was sent, which is what
	// makes a click after a move a click there.
	wantArrivals := [][2]float64{{100, 100}, {120, 110}, {140, 130}, {300, 300}}
	if !reflect.DeepEqual(r.arrivals, wantArrivals) {
		t.Errorf("waited for %v, want %v", r.arrivals, wantArrivals)
	}
}

func TestRecordedDragWithOtherButtons(t *testing.T) {
	r := newRig(t)
	r.must(t, r.Button(Right, true), r.MoveTo(50, 50), r.Button(Right, false),
		r.Button(Middle, true), r.MoveTo(60, 60), r.Button(Middle, false))
	want := []int{evRightDown, evRightDrag, evRightUp, evOtherDown, evOtherDrag, evOtherUp}
	evs := recordedEvents()
	if !reflect.DeepEqual(types(evs), want) {
		t.Errorf("events = %v, want %v", types(evs), want)
	}
	if evs[4].Button != 2 {
		t.Errorf("a middle drag is button %d, want 2", evs[4].Button)
	}
}

func TestRecordedTwoButtonsDown(t *testing.T) {
	// The button pressed last is the one that drags, and letting it go hands
	// the drag back to the other.
	r := newRig(t)
	r.must(t, r.Button(Left, true), r.Button(Right, true), r.MoveTo(50, 50),
		r.Button(Right, false), r.MoveTo(60, 60), r.Button(Left, false), r.MoveTo(70, 70))
	want := []int{evLeftDown, evRightDown, evRightDrag, evRightUp, evLeftDrag, evLeftUp, evMoved}
	if got := types(recordedEvents()); !reflect.DeepEqual(got, want) {
		t.Errorf("events = %v, want %v", got, want)
	}
}

func TestRecordedPressedAgainWithoutRelease(t *testing.T) {
	r := newRig(t)
	r.must(t, r.Button(Left, true), r.Button(Left, true))
	if len(r.held) != 1 {
		t.Errorf("held = %v, want one left button, once", r.held)
	}
	r.must(t, r.Button(Left, false))
	if len(r.held) != 0 {
		t.Errorf("held = %v after the release", r.held)
	}
}

func TestMoveToSaysWhenThePointerDoesNotArrive(t *testing.T) {
	r := newRig(t)
	r.arrived = r.waitForPointer // the real wait, and nothing moves the real pointer
	w, _, _ := r.Size()
	px, _ := r.pointer()
	tx := 10
	if px < 200 {
		tx = w - 10
	}
	start := time.Now()
	err := r.MoveTo(tx, 500)
	if err == nil || !strings.Contains(err.Error(), "did not go to") {
		t.Fatalf("MoveTo = %v, want it to say the pointer did not arrive", err)
	}
	if took := time.Since(start); took < 250*time.Millisecond || took > 2*time.Second {
		t.Errorf("gave up after %v, want about 300 ms", took)
	}
}

func TestMoveToReturnsWhatTheWaitSays(t *testing.T) {
	r := newRig(t)
	r.arrived = func(x, y float64) error { return errMouseEvent }
	if err := r.MoveTo(10, 10); err != errMouseEvent {
		t.Errorf("MoveTo = %v", err)
	}
}

func TestRecordedModifiersOnTheMouse(t *testing.T) {
	// A click under shift or ctrl is what Desk makes of Modifiers: the keys go
	// down, the mouse is pressed, the keys go up. The mouse events carry them.
	r := newRig(t)
	r.must(t, r.KeyDown("shift"))
	r.click(t, Left)
	r.must(t, r.Scroll(0, 1), r.KeyUp("shift"))
	r.click(t, Left)
	var got []uint64
	for _, e := range recordedEvents() {
		if e.Type != evFlagsChanged {
			got = append(got, e.Flags)
		}
	}
	want := []uint64{flagShift, flagShift, flagShift, 0, 0}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("flags on the events = %#x, want %#x", got, want)
	}
}

func TestRecordedChord(t *testing.T) {
	r := newRig(t)
	r.must(t, r.KeyDown("ctrl+l"))
	down := recordedEvents()
	want := []sentEvent{{Type: evFlagsChanged, Key: 59, Flags: flagControl}, {Type: evKeyDown, Key: 37, Flags: flagControl}}
	if !sameKeys(down, want) {
		t.Errorf("KeyDown = %+v, want %+v", down, want)
	}
	clearRecorded()
	r.must(t, r.KeyUp("ctrl+l"))
	up := recordedEvents()
	want = []sentEvent{{Type: evKeyUp, Key: 37, Flags: flagControl}, {Type: evFlagsChanged, Key: 59, Flags: 0}}
	if !sameKeys(up, want) {
		t.Errorf("KeyUp = %+v, want %+v", up, want)
	}
	if r.flags != 0 {
		t.Errorf("modifiers still held: %#x", r.flags)
	}
}

// sameKeys compares what matters about key events: type, key code, flags.
func sameKeys(got, want []sentEvent) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i].Type != want[i].Type || got[i].Key != want[i].Key || got[i].Flags != want[i].Flags {
			return false
		}
	}
	return true
}

func TestRecordedHoldModifiersOnly(t *testing.T) {
	r := newRig(t)
	r.must(t, r.KeyDown("ctrl+shift"))
	if r.flags != flagControl|flagShift {
		t.Errorf("held = %#x", r.flags)
	}
	want := []sentEvent{
		{Type: evFlagsChanged, Key: 59, Flags: flagControl},
		{Type: evFlagsChanged, Key: 56, Flags: flagControl | flagShift},
	}
	if got := recordedEvents(); !sameKeys(got, want) {
		t.Errorf("KeyDown = %+v, want %+v", got, want)
	}
	// What is pressed while they are held is pressed under them.
	clearRecorded()
	r.must(t, r.KeyDown("t"), r.KeyUp("t"))
	want = []sentEvent{
		{Type: evKeyDown, Key: 17, Flags: flagControl | flagShift},
		{Type: evKeyUp, Key: 17, Flags: flagControl | flagShift},
	}
	if got := recordedEvents(); !sameKeys(got, want) {
		t.Errorf("t under ctrl+shift = %+v, want %+v", got, want)
	}
	clearRecorded()
	r.must(t, r.KeyUp("ctrl+shift"))
	want = []sentEvent{
		{Type: evFlagsChanged, Key: 56, Flags: flagControl},
		{Type: evFlagsChanged, Key: 59, Flags: 0},
	}
	if got := recordedEvents(); !sameKeys(got, want) || r.flags != 0 {
		t.Errorf("KeyUp = %+v, held %#x; want %+v and nothing held", got, r.flags, want)
	}
}

func TestRecordedKeys(t *testing.T) {
	// The chords a desk is asked for most, as the events they become.
	for _, tc := range []struct {
		chord string
		want  []sentEvent // for KeyDown
	}{
		{"alt+F4", []sentEvent{{Type: evFlagsChanged, Key: 58, Flags: flagOption}, {Type: evKeyDown, Key: 118, Flags: flagOption | flagFn}}},
		{"super+space", []sentEvent{{Type: evFlagsChanged, Key: 55, Flags: flagCommand}, {Type: evKeyDown, Key: 49, Flags: flagCommand}}},
		{"super+shift+4", []sentEvent{{Type: evFlagsChanged, Key: 55, Flags: flagCommand}, {Type: evFlagsChanged, Key: 56, Flags: flagCommand | flagShift}, {Type: evKeyDown, Key: 21, Flags: flagCommand | flagShift}}},
		{"Return", []sentEvent{{Type: evKeyDown, Key: 36}}},
		{"Escape", []sentEvent{{Type: evKeyDown, Key: 53}}},
		{"BackSpace", []sentEvent{{Type: evKeyDown, Key: 51}}},
		{"Delete", []sentEvent{{Type: evKeyDown, Key: 117, Flags: flagFn}}},
		{"Tab", []sentEvent{{Type: evKeyDown, Key: 48}}},
		{"Page_Down", []sentEvent{{Type: evKeyDown, Key: 121, Flags: flagFn}}},
		{"Left", []sentEvent{{Type: evKeyDown, Key: 123, Flags: flagFn | flagNumPad}}},
		{"F5", []sentEvent{{Type: evKeyDown, Key: 96, Flags: flagFn}}},
		{"L", []sentEvent{{Type: evKeyDown, Key: 37, Flags: flagShift}}},
		{"shift", []sentEvent{{Type: evFlagsChanged, Key: 56, Flags: flagShift}}},
	} {
		t.Run(tc.chord, func(t *testing.T) {
			r := newRig(t)
			r.must(t, r.KeyDown(tc.chord))
			if got := recordedEvents(); !sameKeys(got, tc.want) {
				t.Errorf("KeyDown(%q) = %+v, want %+v", tc.chord, got, tc.want)
			}
			// And letting go always ends with nothing held.
			r.must(t, r.KeyUp(tc.chord))
			if r.flags != 0 {
				t.Errorf("after KeyUp(%q) modifiers are held: %#x", tc.chord, r.flags)
			}
		})
	}
}

func TestRecordedKeyUsesTheLayout(t *testing.T) {
	r := newRig(t)
	r.layoutOf = func() layout { return layoutFrom([]uint16{8: 'j', 38: 'c'}, nil) } // Dvorak's c and j
	r.must(t, r.KeyDown("super+c"))
	want := []sentEvent{{Type: evFlagsChanged, Key: 55, Flags: flagCommand}, {Type: evKeyDown, Key: 38, Flags: flagCommand}}
	if got := recordedEvents(); !sameKeys(got, want) {
		t.Errorf("cmd+c on Dvorak = %+v, want %+v", got, want)
	}
}

func TestRecordedLayoutIsLookedUpAgainWhenOld(t *testing.T) {
	r := newRig(t)
	calls := 0
	r.layoutOf = func() layout { calls++; return layout{} }
	r.must(t, r.KeyDown("a"), r.KeyUp("a"))
	if calls != 1 {
		t.Errorf("layout looked up %d times for two chords in a row, want 1", calls)
	}
	r.advance(3000)
	r.must(t, r.KeyDown("a"), r.KeyUp("a"))
	if calls != 2 {
		t.Errorf("layout looked up %d times after 3 s, want 2", calls)
	}
}

type keyText struct {
	typ   int
	key   uint16
	flags uint64
	text  string
}

// texts is what was typed. Return and Tab are sent with no string, and what the
// system reads back for an event that has none is its own guess, so it is not
// part of what is compared: their key code says what they are.
func texts(evs []sentEvent) []keyText {
	var out []keyText
	for _, e := range evs {
		text := e.Text
		if e.Key == keyReturn || e.Key == keyTab {
			text = ""
		}
		out = append(out, keyText{e.Type, e.Key, e.Flags, text})
	}
	return out
}

func TestRecordedType(t *testing.T) {
	r := newRig(t)
	r.must(t, r.Type("Hi!\n\tü"))
	pair := func(key uint16, flags uint64, text string) []keyText {
		return []keyText{{evKeyDown, key, flags, text}, {evKeyUp, key, flags, text}}
	}
	var want []keyText
	want = append(want, pair(4, flagShift, "H")...)  // H is shift and the h key
	want = append(want, pair(34, 0, "i")...)         // i
	want = append(want, pair(18, flagShift, "!")...) // ! is shift and the 1 key
	want = append(want, pair(36, 0, "")...)          // \n is the Return key
	want = append(want, pair(48, 0, "")...)          // \t is the Tab key
	want = append(want, pair(0, 0, "ü")...)          // no key makes it, so it is only the character
	if got := texts(recordedEvents()); !reflect.DeepEqual(got, want) {
		t.Errorf("Type = %v\nwant   %v", got, want)
	}
}

func TestRecordedTypeIsInRuns(t *testing.T) {
	r := newRig(t)
	r.must(t, r.Type(strings.Repeat("日", 45)))
	evs := recordedEvents()
	if len(evs) != 6 {
		t.Fatalf("%d events, want a press and release for each of three runs", len(evs))
	}
	var lens []int
	for i, e := range evs {
		if i%2 == 0 {
			lens = append(lens, len([]rune(e.Text)))
		}
		if e.Key != 0 || e.Flags != 0 {
			t.Errorf("event %d has key %d, flags %#x: a run is only characters", i, e.Key, e.Flags)
		}
	}
	if !reflect.DeepEqual(lens, []int{20, 20, 5}) {
		t.Errorf("runs of %v characters, want 20, 20, 5", lens)
	}
}

func TestRecordedTypeEmoji(t *testing.T) {
	r := newRig(t)
	r.must(t, r.Type("a😀"))
	got := texts(recordedEvents())
	if len(got) != 4 || got[2].text != "😀" || got[3].text != "😀" {
		t.Errorf("got %v", got)
	}
}

func TestRecordedTypeUnderHeldModifiers(t *testing.T) {
	r := newRig(t)
	r.must(t, r.KeyDown("ctrl"))
	clearRecorded()
	r.must(t, r.Type("a"))
	for _, e := range recordedEvents() {
		if e.Flags != flagControl {
			t.Errorf("a typed under a held ctrl carries %#x", e.Flags)
		}
	}
}

func TestRecordedScroll(t *testing.T) {
	// Down and right are positive to the desk and negative to CoreGraphics, and
	// a notch is three lines.
	for _, tc := range []struct {
		dx, dy       int
		wantV, wantH int64
	}{
		{0, 1, -3, 0},
		{0, -2, 6, 0},
		{1, 0, 0, -3},
		{-1, 0, 0, 3},
		{2, 4, -12, -6},
	} {
		r := newRig(t)
		px, py := r.pointer()
		r.must(t, r.Scroll(tc.dx, tc.dy))
		evs := recordedEvents()
		if len(evs) != 1 || evs[0].Type != evScroll || evs[0].ScrollV != tc.wantV || evs[0].ScrollH != tc.wantH {
			t.Errorf("Scroll(%d, %d) = %+v, want vertical %d and horizontal %d", tc.dx, tc.dy, evs, tc.wantV, tc.wantH)
			continue
		}
		// The window server sends a scroll to whatever is at the event's place.
		if math.Abs(evs[0].X-px) > 1 || math.Abs(evs[0].Y-py) > 1 {
			t.Errorf("Scroll event is at %g,%g, the pointer is at %g,%g", evs[0].X, evs[0].Y, px, py)
		}
	}
}

func TestRecordedNothingIsPostedForARefusal(t *testing.T) {
	r := newRig(t)
	_ = r.KeyDown("ctrl+nosuchkey")
	_ = r.MoveTo(-5, -5)
	_ = r.Button(9, true)
	_ = r.Scroll(0, 0)
	_ = r.Type("")
	if evs := recordedEvents(); len(evs) != 0 {
		t.Errorf("a refusal posted %+v", evs)
	}
}
