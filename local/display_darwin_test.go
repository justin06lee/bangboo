//go:build darwin && cgo

package local

import (
	"image/png"
	"os"
	"strings"
	"testing"
	"time"
)

// denied is a display the system has granted nothing to, so that what it says
// to that can be tested on a machine that has granted everything.
func denied() *macDisplay {
	return newMac(trust{screen: func() bool { return false }, ax: func() bool { return false }})
}

// granted is a display told that everything is granted, for the mistakes that
// are refused before anything is posted. Nothing that could reach the real
// keyboard or mouse may be called on it.
func granted() *macDisplay {
	return newMac(trust{screen: func() bool { return true }, ax: func() bool { return true }})
}

func TestDeniedScreenRecording(t *testing.T) {
	img, err := denied().Capture(true)
	if err != errScreenRecording || img != nil {
		t.Errorf("Capture = %v, %v; want the Screen Recording error and no image", img, err)
	}
}

func TestDeniedAccessibility(t *testing.T) {
	d := denied()
	for name, err := range map[string]error{
		"MoveTo":       d.MoveTo(5, 5),
		"Button down":  d.Button(Left, true),
		"Button up":    d.Button(Left, false),
		"Scroll":       d.Scroll(0, 3),
		"KeyDown":      d.KeyDown("ctrl+l"),
		"KeyUp":        d.KeyUp("ctrl+l"),
		"Type":         d.Type("hello"),
		"WindowAction": d.WindowAction("1", "close"),
	} {
		if err == nil || !strings.Contains(err.Error(), "Accessibility is not granted") ||
			!strings.Contains(err.Error(), "the app running bangboo") {
			t.Errorf("%s = %v; want the Accessibility error", name, err)
		}
	}
	// Nothing was held down by having been refused.
	if len(d.held) != 0 || d.flags != 0 {
		t.Errorf("a refused call left state behind: held %v, flags %#x", d.held, d.flags)
	}
	// Things that need no permission do not ask for one.
	if _, _, err := d.Size(); err != nil {
		t.Errorf("Size = %v", err)
	}
	if _, _, err := d.Pointer(); err != nil {
		t.Errorf("Pointer = %v", err)
	}
	if _, err := d.Windows(); err != nil {
		t.Errorf("Windows = %v; titles are missing without Screen Recording, not the list", err)
	}
}

func TestMistakesAreRefusedBeforeAnythingIsPosted(t *testing.T) {
	d := granted()
	w, h, err := d.Size()
	if err != nil {
		t.Skip("no display:", err)
	}
	for name, err := range map[string]error{
		"off the right":  d.MoveTo(w, 0),
		"off the bottom": d.MoveTo(0, h),
		"off the left":   d.MoveTo(-1, 0),
		"far away":       d.MoveTo(100000, 100000),
		"button 0":       d.Button(0, true),
		"button 4":       d.Button(4, false),
		"empty chord":    d.KeyDown(""),
		"unknown key":    d.KeyDown("ctrl+nosuchkey"),
		"unknown up":     d.KeyUp("nosuchkey"),
		"empty key":      d.KeyDown("ctrl+"),
		"bad window id":  d.WindowAction("not-a-number", "close"),
		"bad action":     d.WindowAction("1", "minimize"),
		"negative id":    d.WindowAction("-1", "activate"),
	} {
		if err == nil {
			t.Errorf("%s was not refused", name)
		}
	}
	// Nothing to do is nothing done.
	if err := d.Scroll(0, 0); err != nil {
		t.Errorf("Scroll(0,0) = %v", err)
	}
	if err := d.Type(""); err != nil {
		t.Errorf("Type(\"\") = %v", err)
	}
	// A window that does not exist is said not to, and is not acted on.
	if err := d.WindowAction("4294967295", "close"); err == nil || !strings.Contains(err.Error(), "gone") {
		t.Errorf("a window that is not there = %v", err)
	}
	if len(d.held) != 0 || d.flags != 0 {
		t.Errorf("refused calls left state behind: held %v, flags %#x", d.held, d.flags)
	}
}

func TestSizeAndPointerAgree(t *testing.T) {
	d := denied()
	w, h, err := d.Size()
	if err != nil {
		t.Skip("no display:", err)
	}
	x, y, _ := d.Pointer()
	if w < 100 || h < 100 {
		t.Errorf("size %dx%d is not a display", w, h)
	}
	// The pointer is on the display it is measured against; on another display
	// it could be anywhere, and that is not an error, so this only checks the
	// common case.
	if x < -20000 || y < -20000 {
		t.Errorf("pointer at %d,%d is nowhere", x, y)
	}
}

func TestBadCaptureWay(t *testing.T) {
	t.Setenv(captureEnv, "telepathy")
	d := granted()
	if _, err := d.Capture(false); err == nil || !strings.Contains(err.Error(), "telepathy") {
		t.Errorf("an unknown way to capture = %v, want it named", err)
	}
}

func TestCaptureOrder(t *testing.T) {
	d := granted()
	if got := d.order(); len(got) != 3 || got[0] != howDisplay || got[2] != howCLI {
		t.Errorf("order = %v", got)
	}
	d.good = howCLI
	d.missing[howDisplay] = true
	got := d.order()
	if len(got) != 2 || got[0] != howCLI || got[1] != howWindows {
		t.Errorf("after the CLI worked and display was found missing, order = %v", got)
	}
	d.forced = howWindows
	if got := d.order(); len(got) != 1 || got[0] != howWindows {
		t.Errorf("forced = %v", got)
	}
}

// ---- against the real screen ----------------------------------------------

func live(t *testing.T) *macDisplay {
	t.Helper()
	if os.Getenv("BANGBOO_LIVE") != "1" {
		t.Skip("set BANGBOO_LIVE=1 to run against the real screen")
	}
	return newMac(systemTrust)
}

// The live tests are written for both worlds: an app that has been granted the
// permissions, and one that has not, which is what most users start as. In
// each they check that what happens is the right thing, and log what it said.

func TestLiveCapture(t *testing.T) {
	d := live(t)
	w, h, err := d.Size()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("main display is %dx%d points", w, h)
	if !systemTrust.screen() {
		_, err := d.Capture(true)
		if err != errScreenRecording {
			t.Fatalf("without Screen Recording, Capture = %v", err)
		}
		t.Logf("without Screen Recording, Capture says:\n%s", err)
		return
	}
	for _, how := range []captureHow{"", howDisplay, howWindows, howCLI} {
		d := newMac(systemTrust)
		d.forced = how
		name := string(how)
		if name == "" {
			name = "default"
		}
		if _, err := d.Capture(false); err != nil { // the first is slow, and not what a second costs
			t.Errorf("%s: %v", name, err)
			continue
		}
		const n = 8
		start := time.Now()
		for i := 0; i < n; i++ {
			frame, err := d.Capture(true)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if b := frame.Bounds(); b.Dx() != w || b.Dy() != h {
				t.Fatalf("%s: frame is %dx%d, want %dx%d", name, b.Dx(), b.Dy(), w, h)
			}
			if i == n-1 {
				path := "/tmp/bangboo-live-" + name + ".png"
				f, err := os.Create(path)
				if err != nil {
					t.Fatal(err)
				}
				if err := png.Encode(f, frame); err != nil {
					t.Fatal(err)
				}
				f.Close()
				t.Logf("%s: saved %s", name, path)
			}
		}
		t.Logf("%s: %.1f ms per frame (mean of %d)", name, float64(time.Since(start).Microseconds())/1000/n, n)
	}
}

func TestLiveWindows(t *testing.T) {
	d := live(t)
	ws, err := d.Windows()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d windows", len(ws))
	active, titled := 0, 0
	for _, w := range ws {
		if w.Active {
			active++
		}
		if w.Title != "" {
			titled++
		}
		if w.ID == "" || w.Width < 1 || w.Height < 1 || w.Class == "" {
			t.Errorf("window %+v is not a window", w)
		}
	}
	if active > 1 {
		t.Errorf("%d windows are active", active)
	}
	t.Logf("%d active, %d with a title (titles need Screen Recording)", active, titled)
	if systemTrust.screen() && len(ws) > 0 && titled == 0 {
		t.Errorf("Screen Recording is granted and no window has a title")
	}
	if !systemTrust.ax() {
		err := d.WindowAction(ws[0].ID, "activate")
		if err == nil || !strings.Contains(err.Error(), "Accessibility is not granted") {
			t.Errorf("without Accessibility, WindowAction = %v", err)
		}
		t.Logf("without Accessibility, WindowAction says:\n%v", err)
		return
	}
	// Finding each window the way activate and close would, and doing nothing to it.
	var byID, byGeometry, unreachable int
	for _, w := range ws {
		how, err := d.probeWindow(w.ID)
		switch {
		case err != nil:
			unreachable++
			t.Logf("window %s (%s): %v", w.ID, w.Class, err)
		case how == 1:
			byID++
		default:
			byGeometry++
		}
	}
	t.Logf("found for an action: %d by number, %d by place and size, %d not at all", byID, byGeometry, unreachable)
}

func TestLivePointer(t *testing.T) {
	d := live(t)
	x, y, err := d.Pointer()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("pointer at %d,%d", x, y)
	w, _, _ := d.Size()
	if !systemTrust.ax() {
		err := d.MoveTo(x, y)
		if err == nil || !strings.Contains(err.Error(), "Accessibility is not granted") {
			t.Fatalf("without Accessibility, MoveTo = %v", err)
		}
		t.Logf("without Accessibility, MoveTo says:\n%v", err)
		return
	}
	// A few points aside and back, which is all a test may do to someone's pointer.
	dx := 3
	if x+dx >= w {
		dx = -3
	}
	for _, to := range []struct{ x, y int }{{x + dx, y}, {x, y}} {
		if err := d.MoveTo(to.x, to.y); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
		gx, gy, _ := d.Pointer()
		if abs(gx-to.x) > 1 || abs(gy-to.y) > 1 {
			t.Errorf("moved to %d,%d and the pointer is at %d,%d", to.x, to.y, gx, gy)
		}
	}
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// The keyboard layout and the double-click interval are read from the system by
// code that runs off the main thread, in a process that has no run loop, which
// is where these are known to be unhappy. Reading them changes nothing.
func TestLiveLayoutAndInterval(t *testing.T) {
	live(t)
	l := systemLayout()
	t.Logf("layout has %d characters", len(l))
	if len(l) == 0 {
		t.Fatal("the system gave no keyboard layout")
	}
	for _, r := range "abcxyz0189" {
		if _, ok := l[r]; !ok {
			t.Errorf("no key types %q", r)
		}
	}
	// On the US layout it is the ANSI table, which is the check that the table is right.
	differ := 0
	for r, k := range ansiKeys {
		if l[r] != k {
			differ++
		}
	}
	t.Logf("%d of %d characters are on other keys than the US layout has them", differ, len(ansiKeys))

	iv := systemDoubleClick()
	t.Logf("double-click interval %v", iv)
	if iv < 50*time.Millisecond || iv > 10*time.Second {
		t.Errorf("double-click interval %v is not one", iv)
	}
}
