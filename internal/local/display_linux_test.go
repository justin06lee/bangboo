package local

// These drive a real X display, and are skipped unless BANGBOO_LIVE=1: they
// move the pointer, type, and open and close windows of their own on whatever
// DISPLAY names, which is not something to do to somebody's desktop by
// running `go test`. Point them at a throwaway server:
//
//	Xvfb :5 -screen 0 1280x800x24 & openbox &
//	BANGBOO_LIVE=1 DISPLAY=:5 go test -run Live -v ./internal/local/
//
// They need xterm, xdotool and xclip, and skip what they cannot do without.
// BANGBOO_LIVE_KEEP=1 leaves the terminals they open on the screen, for
// looking at from outside.

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
	"github.com/justin06lee/hollow/api"
)

func liveDisplay(t *testing.T) *x11 {
	t.Helper()
	if os.Getenv("BANGBOO_LIVE") != "1" {
		t.Skip("set BANGBOO_LIVE=1 to drive a real X display (see the top of display_linux_test.go)")
	}
	disp, err := newDisplay()
	if err != nil {
		t.Fatal(err)
	}
	d := disp.(*x11)
	t.Cleanup(func() {
		d.mu.Lock()
		d.drop()
		d.mu.Unlock()
	})
	return d
}

func needProgram(t *testing.T, names ...string) {
	t.Helper()
	for _, n := range names {
		if _, err := exec.LookPath(n); err != nil {
			t.Skipf("%s is not installed", n)
		}
	}
}

func eventually(t *testing.T, within time.Duration, what string, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		if f() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("gave up waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func findWindow(d *x11, title string) (api.Window, int, bool) {
	ws, err := d.Windows()
	if err != nil {
		return api.Window{}, 0, false
	}
	for i, w := range ws {
		if w.Title == title {
			return w, i, true
		}
	}
	return api.Window{}, 0, false
}

// xterm opens a terminal, 80 by 24, running a shell script, and waits for its
// window to be listed. It is closed when the test ends.
func xterm(t *testing.T, d *x11, title string, x, y int, script string, env ...string) api.Window {
	t.Helper()
	needProgram(t, "xterm")
	cmd := exec.Command("xterm", "-T", title, "-geometry", fmt.Sprintf("80x24+%d+%d", x, y), "-b", "2", "-e", "sh", "-c", script)
	cmd.Env = append(os.Environ(), env...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if os.Getenv("BANGBOO_LIVE_KEEP") == "1" {
			return
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	var win api.Window
	eventually(t, 10*time.Second, "the "+title+" terminal to show up in Windows()", func() bool {
		var ok bool
		win, _, ok = findWindow(d, title)
		return ok
	})
	// The shell has drawn its first line by the time nothing is changing.
	time.Sleep(400 * time.Millisecond)
	return win
}

// centre is the middle of a window on the screen.
func centre(w api.Window) (int, int) { return w.X + w.Width/2, w.Y + w.Height/2 }

// click is a click where the window is, which is how a terminal is given the
// keyboard: the window manager decides who has it, and a click always says.
func click(t *testing.T, d *x11, x, y int) {
	t.Helper()
	for _, step := range []func() error{
		func() error { return d.MoveTo(x, y) },
		func() error { return d.Button(Left, true) },
		func() error { return d.Button(Left, false) },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
}

// changed is the fraction of the pixels in r that differ between two shots.
func changed(a, b *image.RGBA, r image.Rectangle) float64 {
	r = r.Intersect(a.Bounds()).Intersect(b.Bounds())
	n, diff := 0, 0
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			n++
			if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				diff++
			}
		}
	}
	if n == 0 {
		return 0
	}
	return float64(diff) / float64(n)
}

func winRect(w api.Window) image.Rectangle {
	return image.Rect(w.X, w.Y, w.X+w.Width, w.Y+w.Height)
}

func capture(t *testing.T, d *x11, cursor bool) *image.RGBA {
	t.Helper()
	img, err := d.Capture(cursor)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

// ---- the screen and the pointer -------------------------------------------

func TestLiveSizeCaptureAndPointer(t *testing.T) {
	d := liveDisplay(t)

	w, h, err := d.Size()
	if err != nil || w <= 0 || h <= 0 {
		t.Fatalf("Size = %d, %d, %v", w, h, err)
	}
	t.Logf("screen is %dx%d", w, h)

	// The pointer goes where it is told, and stays on the screen when it is
	// told to go off it.
	for _, p := range [][4]int{
		{10, 20, 10, 20},
		{w - 1, h - 1, w - 1, h - 1},
		{w / 2, h / 2, w / 2, h / 2},
		{-50, -50, 0, 0},
		{99999, 99999, w - 1, h - 1},
		{5, 1 << 40, 5, h - 1},
	} {
		if err := d.MoveTo(p[0], p[1]); err != nil {
			t.Fatalf("MoveTo(%d, %d): %v", p[0], p[1], err)
		}
		x, y, err := d.Pointer()
		if err != nil || x != p[2] || y != p[3] {
			t.Errorf("after MoveTo(%d, %d) the pointer is at %d, %d (%v); want %d, %d", p[0], p[1], x, y, err, p[2], p[3])
		}
	}

	// A terminal on the screen, so there is something to capture.
	win := xterm(t, d, "bangboo-capture", 80, 80, `echo capture; sleep 600`)
	if err := d.MoveTo(w-40, h-40); err != nil {
		t.Fatal(err)
	}
	plain := capture(t, d, false)
	if b := plain.Bounds(); b != image.Rect(0, 0, w, h) {
		t.Fatalf("Capture is %v, want exactly the %dx%d screen", b, w, h)
	}
	colours := map[[4]uint8]bool{}
	for y := 0; y < h; y += 7 {
		for x := 0; x < w; x += 7 {
			c := plain.RGBAAt(x, y)
			if c.A != 0xff {
				t.Fatalf("pixel %d,%d has alpha %d", x, y, c.A)
			}
			colours[[4]uint8{c.R, c.G, c.B, c.A}] = true
		}
	}
	if len(colours) < 2 {
		t.Errorf("the capture is one flat colour with a terminal open: %v", colours)
	}
	if got := changed(plain, capture(t, d, false), winRect(win)); got > 0.01 {
		t.Errorf("two captures of a still screen differ by %.1f%%", got*100)
	}

	// Colours are the right way round: a window painted orange is orange.
	p := newProbe(t, d)
	if err := xproto.ClearAreaChecked(p.c, false, p.win, 0, 0, 0, 0).Check(); err != nil {
		t.Fatal(err)
	}
	eventually(t, 2*time.Second, "the probe window to be painted", func() bool {
		return capture(t, d, false).RGBAAt(p.x+150, p.y+150) == color.RGBA{0xff, 0x80, 0x40, 0xff}
	})

	// The cursor is in the picture when asked for, near where the pointer is
	// and nowhere else.
	if !d.sess.xfixes {
		t.Log("no XFIXES on this server: the cursor cannot be drawn")
		return
	}
	plain = capture(t, d, false) // the probe is on the screen now
	with := capture(t, d, true)
	box := image.Rect(w-40-64, h-40-64, w, h)
	if in := changed(plain, with, box); in == 0 {
		t.Error("Capture(true) has no cursor in it")
	}
	if out := changed(plain, with, image.Rect(0, 0, w, h-40-64)); out != 0 {
		t.Errorf("the cursor left marks %.2f%% of the far screen", out*100)
	}
}

// ---- buttons, the wheel and the keyboard, as a client sees them -----------

// probe is a window of our own, on top of everything and unmanaged, that hears
// the input the display sends it, so that a button is checked by what arrived
// and not by what a program made of it.
// probeColour is the probe's paint: 0xRRGGBB with all three different, so that
// a capture that mixes up the channels cannot pass for it.
const probeColour = 0xff8040

type probe struct {
	c      *xgb.Conn
	win    xproto.Window
	x, y   int
	events chan xgb.Event
}

func newProbe(t *testing.T, d *x11) *probe {
	t.Helper()
	c, err := xgb.NewConnDisplay(d.name)
	if err != nil {
		t.Fatal(err)
	}
	screen := xproto.Setup(c).DefaultScreen(c)
	win, _ := xproto.NewWindowId(c)
	p := &probe{c: c, win: win, x: 400, y: 300, events: make(chan xgb.Event, 4096)}
	mask := uint32(xproto.EventMaskButtonPress | xproto.EventMaskButtonRelease | xproto.EventMaskKeyPress | xproto.EventMaskKeyRelease)
	err = xproto.CreateWindowChecked(c, screen.RootDepth, win, screen.Root, int16(p.x), int16(p.y), 300, 300, 0,
		xproto.WindowClassInputOutput, screen.RootVisual,
		xproto.CwBackPixel|xproto.CwOverrideRedirect|xproto.CwEventMask, []uint32{probeColour, 1, mask}).Check()
	if err != nil {
		t.Fatal(err)
	}
	if err := xproto.MapWindowChecked(c, win).Check(); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			ev, xerr := c.WaitForEvent()
			if ev == nil && xerr == nil {
				return
			}
			// The server also announces changes to the keyboard to everyone, and
			// the first key it is sent by xdotool is one. That is not input.
			switch ev.(type) {
			case xproto.ButtonPressEvent, xproto.ButtonReleaseEvent, xproto.KeyPressEvent, xproto.KeyReleaseEvent:
				p.events <- ev
			}
		}
	}()
	t.Cleanup(func() {
		_ = xproto.DestroyWindowChecked(c, win).Check()
		c.Close()
	})
	return p
}

// next is the next n events, or fewer if they do not come.
func (p *probe) next(n int) []xgb.Event {
	var out []xgb.Event
	timeout := time.After(2 * time.Second)
	for len(out) < n {
		select {
		case ev := <-p.events:
			out = append(out, ev)
		case <-timeout:
			return out
		}
	}
	// Anything past what was asked for is a bug worth seeing.
	select {
	case ev := <-p.events:
		out = append(out, ev)
	case <-time.After(150 * time.Millisecond):
	}
	return out
}

func describe(ev xgb.Event) string {
	switch e := ev.(type) {
	case xproto.ButtonPressEvent:
		return fmt.Sprintf("press %d at %d,%d", e.Detail, e.EventX, e.EventY)
	case xproto.ButtonReleaseEvent:
		return fmt.Sprintf("release %d at %d,%d", e.Detail, e.EventX, e.EventY)
	case xproto.KeyPressEvent:
		return fmt.Sprintf("keypress %d", e.Detail)
	case xproto.KeyReleaseEvent:
		return fmt.Sprintf("keyrelease %d", e.Detail)
	}
	return ev.String()
}

func (p *probe) expect(t *testing.T, what string, want ...string) {
	t.Helper()
	var got []string
	for _, ev := range p.next(len(want)) {
		got = append(got, describe(ev))
	}
	if strings.Join(got, "; ") != strings.Join(want, "; ") {
		t.Errorf("%s: the window heard\n  %s\nwant\n  %s", what, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestLiveButtonsAndWheel(t *testing.T) {
	d := liveDisplay(t)
	p := newProbe(t, d)
	if err := d.MoveTo(p.x+50, p.y+60); err != nil {
		t.Fatal(err)
	}

	for _, b := range []Button{Left, Middle, Right} {
		if err := d.Button(b, true); err != nil {
			t.Fatal(err)
		}
		if err := d.Button(b, false); err != nil {
			t.Fatal(err)
		}
		p.expect(t, fmt.Sprintf("button %d", b),
			fmt.Sprintf("press %d at 50,60", b), fmt.Sprintf("release %d at 50,60", b))
	}
	// Held is held: a press with the release a moment later, as a drag is.
	if err := d.Button(Left, true); err != nil {
		t.Fatal(err)
	}
	p.expect(t, "a button held", "press 1 at 50,60")
	if err := d.Button(Left, false); err != nil {
		t.Fatal(err)
	}
	p.expect(t, "a button let go", "release 1 at 50,60")

	// Positive is down and right; a notch is a press and a release of a wheel
	// button, and asking for two is two.
	for _, w := range []struct {
		dx, dy int
		want   []string
	}{
		{0, 2, []string{"press 5 at 50,60", "release 5 at 50,60", "press 5 at 50,60", "release 5 at 50,60"}},
		{0, -1, []string{"press 4 at 50,60", "release 4 at 50,60"}},
		{1, 0, []string{"press 7 at 50,60", "release 7 at 50,60"}},
		{-1, 0, []string{"press 6 at 50,60", "release 6 at 50,60"}},
		{0, 0, nil},
	} {
		if err := d.Scroll(w.dx, w.dy); err != nil {
			t.Fatal(err)
		}
		p.expect(t, fmt.Sprintf("Scroll(%d, %d)", w.dx, w.dy), w.want...)
	}

	if err := d.Button(0, true); err == nil {
		t.Error("button 0 is not a button")
	}
	if err := d.Button(4, true); err == nil {
		t.Error("the wheel is Scroll's, not a Button")
	}
	if err := d.Scroll(0, maxNotches+1); err == nil {
		t.Error("a scroll that would take minutes should be refused")
	}
	p.expect(t, "refused scrolling")
}

func TestLiveKeyChords(t *testing.T) {
	needProgram(t, "xdotool")
	d := liveDisplay(t)
	p := newProbe(t, d)
	// Whatever happens below, no key is left held on somebody's server.
	t.Cleanup(func() { _ = d.KeyUp("ctrl+shift+alt+a") })

	// The window has the keyboard, so that what xdotool sends reaches it.
	if err := xproto.SetInputFocusChecked(p.c, xproto.InputFocusPointerRoot, p.win, xproto.TimeCurrentTime).Check(); err != nil {
		t.Fatal(err)
	}

	// Keycodes to keysyms, to say what was pressed rather than a number.
	setup := xproto.Setup(p.c)
	first := setup.MinKeycode
	km, err := xproto.GetKeyboardMapping(p.c, first, byte(setup.MaxKeycode-first+1)).Reply()
	if err != nil {
		t.Fatal(err)
	}
	keysym := func(code byte) uint32 { return uint32(km.Keysyms[int(code-byte(first))*int(km.KeysymsPerKeycode)]) }
	heard := func(want int) []string {
		var out []string
		for _, ev := range p.next(want) {
			switch e := ev.(type) {
			case xproto.KeyPressEvent:
				out = append(out, fmt.Sprintf("down %#x", keysym(byte(e.Detail))))
			case xproto.KeyReleaseEvent:
				out = append(out, fmt.Sprintf("up %#x", keysym(byte(e.Detail))))
			default:
				out = append(out, describe(ev))
			}
		}
		return out
	}
	const ctrl, shift, alt, a = 0xffe3, 0xffe1, 0xffe9, 0x61

	mods := func() uint16 {
		r, err := xproto.QueryPointer(p.c, setup.DefaultScreen(p.c).Root).Reply()
		if err != nil {
			t.Fatal(err)
		}
		return r.Mask & (xproto.ModMaskControl | xproto.ModMaskShift | xproto.ModMask1)
	}

	if err := d.KeyDown("ctrl+shift"); err != nil {
		t.Fatal(err)
	}
	if got := mods(); got != xproto.ModMaskControl|xproto.ModMaskShift {
		t.Errorf("after KeyDown(ctrl+shift) the modifiers held are %#x", got)
	}
	if err := d.KeyDown("alt"); err != nil {
		t.Fatal(err)
	}
	if got := mods(); got != xproto.ModMaskControl|xproto.ModMaskShift|xproto.ModMask1 {
		t.Errorf("after KeyDown(alt) as well the modifiers held are %#x", got)
	}
	if err := d.KeyUp("ctrl+shift"); err != nil {
		t.Fatal(err)
	}
	if got := mods(); got != xproto.ModMask1 {
		t.Errorf("after KeyUp(ctrl+shift) only alt should be held, got %#x", got)
	}
	if err := d.KeyUp("alt"); err != nil {
		t.Fatal(err)
	}
	if got := mods(); got != 0 {
		t.Errorf("after everything is up the modifiers held are %#x", got)
	}
	want := []string{
		fmt.Sprintf("down %#x", ctrl), fmt.Sprintf("down %#x", shift), fmt.Sprintf("down %#x", alt),
		fmt.Sprintf("up %#x", shift), fmt.Sprintf("up %#x", ctrl), fmt.Sprintf("up %#x", alt),
	}
	if got := heard(len(want)); strings.Join(got, ", ") != strings.Join(want, ", ") {
		t.Errorf("the window heard %v, want %v", got, want)
	}

	// A chord written with the letter first is pressed with the modifiers
	// first, and let go of with them last.
	if err := d.KeyDown("a+ctrl"); err != nil {
		t.Fatal(err)
	}
	if err := d.KeyUp("a+ctrl"); err != nil {
		t.Fatal(err)
	}
	want = []string{fmt.Sprintf("down %#x", ctrl), fmt.Sprintf("down %#x", a), fmt.Sprintf("up %#x", a), fmt.Sprintf("up %#x", ctrl)}
	if got := heard(len(want)); strings.Join(got, ", ") != strings.Join(want, ", ") {
		t.Errorf("a+ctrl: the window heard %v, want %v", got, want)
	}

	// A key that does not exist is an error, not a press of nothing.
	if err := d.KeyDown("NoSuchKeyAnywhere"); err == nil {
		t.Error("an unknown key name should be an error")
	}
	if err := d.KeyDown(""); err == nil {
		t.Error("an empty chord should be an error")
	}
}

// ---- text into a real program ---------------------------------------------

// busy keeps every CPU occupied until the test ends, twice over, which is what
// a desktop in use looks like to a program that has to answer quickly.
func busy(t *testing.T) {
	t.Helper()
	stop := make(chan struct{})
	for i := 0; i < 2*runtime.NumCPU(); i++ {
		go func() {
			for n := 0; ; n++ {
				select {
				case <-stop:
					return
				default:
				}
			}
		}()
	}
	t.Cleanup(func() { close(stop) })
}

func TestLiveTypeAndReturn(t *testing.T) {
	needProgram(t, "xdotool")
	d := liveDisplay(t)
	marker := fmt.Sprintf("/tmp/bangboo-live-%d", os.Getpid())
	t.Cleanup(func() { _ = os.Remove(marker) })

	win := xterm(t, d, "bangboo-type", 60, 60, `cd /tmp; exec sh`)
	cx, cy := centre(win)
	click(t, d, cx, cy)
	time.Sleep(200 * time.Millisecond)

	// Text that has been typed and not yet entered is on the screen.
	before := capture(t, d, false)
	if err := d.Type("echo hi > " + marker); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	after := capture(t, d, false)
	if got := changed(before, after, winRect(win)); got == 0 {
		t.Error("typing changed nothing in the terminal's window")
	} else {
		t.Logf("typing changed %.2f%% of the terminal", got*100)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the command ran before Return was pressed")
	}

	if err := d.KeyDown("Return"); err != nil {
		t.Fatal(err)
	}
	if err := d.KeyUp("Return"); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, "the typed command to have run", func() bool {
		b, err := os.ReadFile(marker)
		return err == nil && string(b) == "hi\n"
	})

	// A newline in the text is Return.
	if err := d.Type("echo again >> " + marker + "\n"); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, "a command ending in a typed newline to have run", func() bool {
		b, err := os.ReadFile(marker)
		return err == nil && string(b) == "hi\nagain\n"
	})
}

func TestLiveTypeUnicode(t *testing.T) {
	needProgram(t, "xdotool")
	d := liveDisplay(t)
	out := fmt.Sprintf("/tmp/bangboo-live-utf8-%d", os.Getpid())
	t.Cleanup(func() { _ = os.Remove(out) })

	// cat writes to a file what the terminal sends it, so what is checked is
	// the bytes a program received, whatever the fonts can draw.
	win := xterm(t, d, "bangboo-utf8", 80, 80, `exec cat > `+out, "LANG=C.UTF-8", "LC_ALL=C.UTF-8")
	cx, cy := centre(win)
	click(t, d, cx, cy)
	time.Sleep(200 * time.Millisecond)
	// A character with no key of its own is typed on a keycode borrowed for it,
	// and a program that is slow to notice loses it. Only a busy machine shows.
	busy(t)

	// Lines that are typed, whatever the keyboard layout is: Latin-1,
	// characters no layout has, one that is not in the Basic Multilingual
	// Plane, and the characters that are trouble on a command line.
	lines := []string{
		"plain ascii 123",
		"héllo wörld ñ ß",
		"→ ∑ ≠ 日本語 한국어 Ελληνικά",
		"emoji 😀🎉",
		`quotes ' " $HOME $(x) ` + "`x` \\ | ; &",
	}
	for _, l := range lines {
		if err := d.Type(l); err != nil {
			t.Fatal(err)
		}
		if err := d.Type("\n"); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.KeyDown("ctrl+d"); err != nil {
		t.Fatal(err)
	}
	if err := d.KeyUp("ctrl+d"); err != nil {
		t.Fatal(err)
	}
	want := strings.Join(lines, "\n") + "\n"
	defer func() {
		if b, _ := os.ReadFile(out); string(b) != want {
			t.Logf("the program received %q\n  want %q", b, want)
		}
	}()
	eventually(t, 10*time.Second, "cat to have got the text", func() bool {
		b, _ := os.ReadFile(out)
		return string(b) == want
	})
	if b, _ := os.ReadFile(out); string(b) != want {
		t.Errorf("the program received %q, want %q", b, want)
	}
}

// ---- mouse gestures, through the desk that makes them out of buttons ------

func TestLiveDeskClicksAndDrag(t *testing.T) {
	needProgram(t, "xclip")
	d := liveDisplay(t)
	desk := With(d, Person)

	win := xterm(t, d, "bangboo-mouse", 60, 60, `printf 'alpha bravo charlie\n'; sleep 600`)
	// One character's cell, from the window: 80 by 24 with a two pixel border.
	cw, ch := (win.Width-4)/80, (win.Height-4)/24
	t.Logf("terminal window %+v: cell %dx%d", win, cw, ch)
	at := func(col int) (*int, *int) {
		x, y := win.X+2+col*cw+cw/2, win.Y+2+ch/2
		return &x, &y
	}
	primary := func() string {
		out, _ := exec.Command("xclip", "-selection", "primary", "-o").Output()
		return string(out)
	}
	ctx := context.Background()

	x, y := at(8)
	if err := desk.Input(ctx, api.Input{Action: api.InputDblClick, X: x, Y: y}); err != nil {
		t.Fatal(err)
	}
	eventually(t, 2*time.Second, "a double click to select the word", func() bool { return primary() == "bravo" })

	if err := desk.Input(ctx, api.Input{Action: api.InputTripleClick, X: x, Y: y}); err != nil {
		t.Fatal(err)
	}
	eventually(t, 2*time.Second, "a triple click to select the line", func() bool {
		return strings.TrimRight(primary(), " \n") == "alpha bravo charlie"
	})

	// A single click clears it. It is left alone for longer than a terminal
	// waits for the next click of a double one, before and after, or what
	// follows would be taken for a word-wise selection.
	time.Sleep(600 * time.Millisecond)
	if err := desk.Input(ctx, api.Input{Action: api.InputClick, X: x, Y: y}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(600 * time.Millisecond)

	from, fy := at(0)
	to, ty := at(4)
	if err := desk.Input(ctx, api.Input{Action: api.InputDrag, X: from, Y: fy, ToX: to, ToY: ty}); err != nil {
		t.Fatal(err)
	}
	var got string
	defer func() { t.Logf("dragging across the first five cells selected %q", got) }()
	eventually(t, 2*time.Second, "a drag to select what it crossed", func() bool {
		got = primary()
		return len(got) >= 4 && len(got) <= 6 && strings.HasPrefix("alpha bravo charlie", got)
	})
}

func TestLiveScroll(t *testing.T) {
	d := liveDisplay(t)
	win := xterm(t, d, "bangboo-scroll", 60, 60, `seq 1 300; sleep 600`)
	cx, cy := centre(win)
	if err := d.MoveTo(cx, cy); err != nil {
		t.Fatal(err)
	}
	at := func(what string) *image.RGBA {
		time.Sleep(400 * time.Millisecond)
		return capture(t, d, false)
	}
	bottom := at("the bottom")

	// Up reveals what is above: the terminal is at the bottom of its output.
	if err := d.Scroll(0, -3); err != nil {
		t.Fatal(err)
	}
	up := at("scrolled up")
	if got := changed(bottom, up, winRect(win)); got < 0.005 {
		t.Errorf("scrolling up changed only %.2f%% of the terminal", got*100)
	}
	// And the same again down is back where it began, which is what makes
	// positive dy "further down the page".
	if err := d.Scroll(0, 3); err != nil {
		t.Fatal(err)
	}
	down := at("scrolled back down")
	if got := changed(bottom, down, winRect(win)); got > 0.002 {
		t.Errorf("scrolling down by what was scrolled up left %.2f%% of the terminal different", got*100)
	}
	// More down than there is down changes nothing.
	if err := d.Scroll(0, 5); err != nil {
		t.Fatal(err)
	}
	if got := changed(bottom, at("scrolled past the end"), winRect(win)); got > 0.002 {
		t.Errorf("scrolling down at the bottom moved the terminal (%.2f%%)", got*100)
	}
	// The other axis is sent as well, and a terminal has nowhere to go on it.
	if err := d.Scroll(2, 0); err != nil {
		t.Fatal(err)
	}
	if err := d.Scroll(-2, 1); err != nil {
		t.Fatal(err)
	}
}

// ---- windows --------------------------------------------------------------

func TestLiveWindows(t *testing.T) {
	d := liveDisplay(t)
	sw, sh, _ := d.Size()

	// Both are listed with their true titles, and in the order they are
	// stacked in: b was opened last, so it is in front.
	a := xterm(t, d, "bangboo-win-a", 100, 100, `sleep 600`)
	b := xterm(t, d, "bangboo-win-b", 300, 200, `sleep 600`)

	for _, w := range []api.Window{a, b} {
		if w.Class != "XTerm" {
			t.Errorf("%s: class %q, want XTerm", w.Title, w.Class)
		}
		if w.Width < 200 || w.Height < 100 || w.Width > sw || w.Height > sh {
			t.Errorf("%s: %dx%d is not a plausible 80x24 terminal on a %dx%d screen", w.Title, w.Width, w.Height, sw, sh)
		}
		if w.X < 0 || w.Y < 0 || w.X+w.Width > sw || w.Y+w.Height > sh {
			t.Errorf("%s: %+v is not on the %dx%d screen", w.Title, w, sw, sh)
		}
	}
	// Asked for at 100,100 and 300,200; the window manager's frame moves the
	// client area a border and a title bar off that, and no further.
	near := func(got, want, slack int) bool { return got >= want && got <= want+slack }
	if !near(a.X, 100, 40) || !near(a.Y, 100, 60) || !near(b.X, 300, 40) || !near(b.Y, 200, 60) {
		t.Errorf("windows asked for at 100,100 and 300,200 are at %d,%d and %d,%d", a.X, a.Y, b.X, b.Y)
	}

	stack := func() (ia, ib int, ws []api.Window) {
		ws, err := d.Windows()
		if err != nil {
			t.Fatal(err)
		}
		ia, ib = -1, -1
		for i, w := range ws {
			switch w.Title {
			case a.Title:
				ia = i
			case b.Title:
				ib = i
			}
		}
		return ia, ib, ws
	}
	ia, ib, ws := stack()
	if ia < 0 || ib < 0 || ia >= ib {
		t.Fatalf("a should be behind b: a is %d, b is %d in %+v", ia, ib, ws)
	}

	// Activating one raises it above the other and gives it the focus.
	if err := d.WindowAction(a.ID, "activate"); err != nil {
		t.Fatal(err)
	}
	eventually(t, 3*time.Second, "a to be raised and active", func() bool {
		ia, ib, ws := stack()
		return ia > ib && ws[ia].Active && !ws[ib].Active
	})
	if err := d.WindowAction(b.ID, "activate"); err != nil {
		t.Fatal(err)
	}
	eventually(t, 3*time.Second, "b to be raised and active", func() bool {
		ia, ib, ws := stack()
		return ib > ia && ws[ib].Active && !ws[ia].Active
	})

	// An id can be given as hex, as other tools print it.
	if err := d.WindowAction(fmt.Sprintf("%#x", mustParse(t, a.ID)), "activate"); err != nil {
		t.Errorf("hex id: %v", err)
	}

	for _, bad := range []struct{ id, action string }{
		{"999999", "close"},
		{"not-a-window", "activate"},
		{a.ID, "explode"},
		{"", "close"},
	} {
		if err := d.WindowAction(bad.id, bad.action); err == nil {
			t.Errorf("WindowAction(%q, %q) should fail", bad.id, bad.action)
		}
	}

	// Closing goes through the window manager, which asks the terminal, which
	// goes. b stays.
	if err := d.WindowAction(a.ID, "close"); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, "a to be gone", func() bool {
		_, _, ok := findWindow(d, a.Title)
		return !ok
	})
	if _, _, ok := findWindow(d, b.Title); !ok {
		t.Error("closing a closed b too")
	}
	if err := d.WindowAction(a.ID, "close"); err == nil {
		t.Error("closing a window twice should say there is no such window")
	}
	if err := d.WindowAction(b.ID, "close"); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, "b to be gone", func() bool {
		_, _, ok := findWindow(d, b.Title)
		return !ok
	})
}

func mustParse(t *testing.T, id string) uint32 {
	t.Helper()
	n, err := parseWindowID(id)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// ---- the clipboard --------------------------------------------------------

func TestLiveClipboard(t *testing.T) {
	needProgram(t, "xclip")
	d := liveDisplay(t)

	for _, text := range []string{
		"hello",
		"héllo wörld → 日本語 😀",
		"lines\nand\n\ttabs\n",
		"no newline at the end",
		`quotes ' " $HOME $(not run) ` + "`nor this` \\",
		strings.Repeat("a long clipboard, ", 20000),
		"last",
	} {
		if err := d.SetClipboard(text); err != nil {
			t.Fatalf("SetClipboard(%.30q): %v", text, err)
		}
		got, err := d.Clipboard()
		if err != nil || got != text {
			t.Fatalf("SetClipboard(%.30q) then Clipboard() = %.30q, %v", text, got, err)
		}
	}

	// What is set is what another program reads, in UTF-8.
	if err := d.SetClipboard("héllo → 日本"); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("xclip", "-selection", "clipboard", "-o", "-t", "UTF8_STRING").Output()
	if err != nil || string(out) != "héllo → 日本" {
		t.Errorf("another program reads %q, %v", out, err)
	}
	// And what another program sets is what is read.
	set := exec.Command("xclip", "-selection", "clipboard", "-i", "-t", "UTF8_STRING")
	set.Stdin = strings.NewReader("set from outside → ü")
	if err := set.Run(); err != nil {
		t.Fatal(err)
	}
	if got, err := d.Clipboard(); err != nil || got != "set from outside → ü" {
		t.Errorf("Clipboard() = %q, %v", got, err)
	}

	if err := d.SetClipboard(""); err != nil {
		t.Fatal(err)
	}
	if got, err := d.Clipboard(); err != nil || got != "" {
		t.Errorf("after setting nothing the clipboard is %q, %v", got, err)
	}
}

// ---- the connection -------------------------------------------------------

func TestLiveReconnects(t *testing.T) {
	d := liveDisplay(t)
	w, h, err := d.Size()
	if err != nil {
		t.Fatal(err)
	}

	// The connection ends, as it does when the X server is restarted: the
	// next call is answered, on a new one.
	d.mu.Lock()
	old := d.sess
	old.c.Close()
	d.mu.Unlock()
	eventually(t, 2*time.Second, "the loss of the connection to be noticed", func() bool { return old.dead.Load() })
	if w2, h2, err := d.Size(); err != nil || w2 != w || h2 != h {
		t.Fatalf("Size after the connection ended = %d, %d, %v", w2, h2, err)
	}
	if d.sess == old {
		t.Error("the old connection is still in use")
	}
	if _, err := d.Capture(true); err != nil {
		t.Errorf("Capture on the new connection: %v", err)
	}

	// Ended and not yet noticed: at worst that one call fails, and the one
	// after it works.
	d.mu.Lock()
	d.sess.c.Close()
	d.mu.Unlock()
	failures := 0
	for i := 0; i < 3; i++ {
		if _, _, err := d.Size(); err != nil {
			failures++
			t.Logf("call %d after an unnoticed loss: %v", i, err)
		}
	}
	if failures > 1 {
		t.Errorf("%d calls failed in a row after the connection ended", failures)
	}
	if _, _, err := d.Size(); err != nil {
		t.Errorf("still failing: %v", err)
	}
}

// A machine with neither xdotool nor xclip can still be watched and clicked:
// the screen and the pointer are the display's own, and what needs a program
// says which one when it is used, not before.
func TestLiveWorksWithoutXdotoolOrXclip(t *testing.T) {
	if os.Getenv("BANGBOO_LIVE") != "1" {
		t.Skip("set BANGBOO_LIVE=1 to drive a real X display")
	}
	t.Setenv("PATH", t.TempDir())
	d := liveDisplay(t)

	if w, h, err := d.Size(); err != nil || w <= 0 || h <= 0 {
		t.Fatalf("Size = %d, %d, %v", w, h, err)
	}
	if _, err := d.Capture(true); err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if err := d.MoveTo(123, 234); err != nil {
		t.Fatal(err)
	}
	if x, y, err := d.Pointer(); err != nil || x != 123 || y != 234 {
		t.Errorf("Pointer = %d, %d, %v", x, y, err)
	}
	if err := d.Button(Left, true); err != nil {
		t.Fatal(err)
	}
	if err := d.Button(Left, false); err != nil {
		t.Fatal(err)
	}
	if err := d.Scroll(0, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Windows(); err != nil {
		t.Errorf("Windows: %v", err)
	}

	for name, err := range map[string]error{
		"KeyDown": d.KeyDown("ctrl"), "KeyUp": d.KeyUp("ctrl"), "Type": d.Type("hi"),
	} {
		if err == nil || !strings.Contains(err.Error(), "install xdotool") {
			t.Errorf("%s: %v; it should say to install xdotool", name, err)
		}
	}
	if _, err := d.Clipboard(); err == nil || !strings.Contains(err.Error(), "xclip") {
		t.Errorf("Clipboard: %v; it should say to install xclip or xsel", err)
	}
	if err := d.SetClipboard("x"); err == nil || !strings.Contains(err.Error(), "xclip") {
		t.Errorf("SetClipboard: %v; it should say to install xclip or xsel", err)
	}
}

func TestLiveNewDisplayReadsTheEnvironment(t *testing.T) {
	if os.Getenv("BANGBOO_LIVE") != "1" {
		t.Skip("set BANGBOO_LIVE=1 to drive a real X display")
	}
	disp := os.Getenv("DISPLAY")

	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	if _, err := newDisplay(); err == nil || !strings.Contains(err.Error(), "Wayland session: X11 only for now") {
		t.Errorf("a Wayland session with no DISPLAY gave %v", err)
	}

	// XWayland: Wayland, and a DISPLAY that answers, is driven as X.
	t.Setenv("DISPLAY", disp)
	if _, err := newDisplay(); err != nil {
		t.Errorf("DISPLAY=%s next to a Wayland session: %v", disp, err)
	}

	// A display nobody is on says so, and which one.
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("DISPLAY", ":97")
	if _, err := newDisplay(); err == nil || !strings.Contains(err.Error(), ":97") || !strings.Contains(err.Error(), "X server") {
		t.Errorf("an unreachable display gave %v", err)
	}

	// Nothing set, and a server listening on :0: it is used.
	t.Setenv("DISPLAY", "")
	if _, err := os.Lstat(x11Socket0); err != nil {
		t.Skip("no X server on :0 to fall back to")
	}
	d, err := newDisplay()
	if err != nil {
		t.Fatalf("no DISPLAY with a server on :0: %v", err)
	}
	if d.(*x11).name != ":0" {
		t.Errorf("fell back to %q, want :0", d.(*x11).name)
	}
}

// xvfb is an X server of the test's own. What would disturb a real session,
// a flood of keyboard changes or a server that goes away, is done to this
// one: the flood alone kept a window manager busy for minutes.
type xvfb struct {
	name string
	cmd  *exec.Cmd
}

func startXvfb(t *testing.T, name string) *xvfb {
	t.Helper()
	needProgram(t, "Xvfb")
	// -noreset: without it the server starts over when the readiness probe
	// below disconnects, and refuses the connection that follows.
	s := &xvfb{name: name, cmd: exec.Command("Xvfb", name, "-screen", "0", "320x200x24", "-ac", "-noreset", "-nolisten", "tcp")}
	if err := s.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.stop)
	eventually(t, 10*time.Second, "Xvfb "+name+" to start", func() bool {
		c, err := xgb.NewConnDisplay(name)
		if err != nil {
			return false
		}
		c.Close()
		return true
	})
	return s
}

// stop ends the server the way a session ending does, and is safe to repeat.
func (s *xvfb) stop() {
	if s.cmd == nil {
		return
	}
	_ = s.cmd.Process.Signal(syscall.SIGTERM)
	_ = s.cmd.Wait()
	s.cmd = nil
}

func privateName() string { return fmt.Sprintf(":%d", 200+os.Getpid()%500) }

// The X server tells every client, each time a program borrows a keycode to
// type a character, that the keyboard changed, and xgb queues what it is not
// asked for until nothing more can be read. A display that never asked for its
// events would stop answering after a few thousand of them.
func TestLiveStaysAnsweringUnderEventFlood(t *testing.T) {
	if os.Getenv("BANGBOO_LIVE") != "1" {
		t.Skip("set BANGBOO_LIVE=1 (this starts an Xvfb of its own)")
	}
	name := privateName()
	startXvfb(t, name)
	d := &x11{name: name, tools: xtools{display: name}}
	if _, _, err := d.Size(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.mu.Lock(); d.drop(); d.mu.Unlock() })

	c, err := xgb.NewConnDisplay(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	var seen atomic.Int64
	go func() {
		for {
			ev, xerr := c.WaitForEvent()
			if ev == nil && xerr == nil {
				return
			}
			if _, ok := ev.(xproto.MappingNotifyEvent); ok {
				seen.Add(1)
			}
		}
	}()
	setup := xproto.Setup(c)
	// Set a keycode to what it already is: a change the server announces and
	// nobody can see.
	km, err := xproto.GetKeyboardMapping(c, setup.MinKeycode, 1).Reply()
	if err != nil {
		t.Fatal(err)
	}
	const flood = 6000 // xgb's queue is 5000
	for i := 0; i < flood; i++ {
		xproto.ChangeKeyboardMapping(c, 1, setup.MinKeycode, km.KeysymsPerKeycode, km.Keysyms)
	}
	eventually(t, 30*time.Second, "the server to have announced them all", func() bool { return seen.Load() >= flood })

	done := make(chan error, 1)
	go func() { _, _, err := d.Size(); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Size() hangs after a flood of events nobody read")
	}
}

// A session that ends and starts again under a running bangboo costs the call
// that was in flight, and then it works again.
func TestLiveServerRestarts(t *testing.T) {
	if os.Getenv("BANGBOO_LIVE") != "1" {
		t.Skip("set BANGBOO_LIVE=1 (this starts an Xvfb of its own)")
	}
	name := privateName()
	srv := startXvfb(t, name)
	d := &x11{name: name, tools: xtools{display: name}}
	t.Cleanup(func() { d.mu.Lock(); d.drop(); d.mu.Unlock() })
	if w, h, err := d.Size(); err != nil || w != 320 || h != 200 {
		t.Fatalf("Size = %d, %d, %v", w, h, err)
	}

	srv.stop()
	_, _, err := d.Size()
	if err == nil {
		t.Fatal("Size answered with no server running")
	}
	if !strings.Contains(err.Error(), name) {
		t.Errorf("the error does not say which display is gone: %v", err)
	}
	t.Logf("with the server gone: %v", err)
	if _, err := d.Capture(true); err == nil {
		t.Error("Capture answered with no server running")
	}

	startXvfb(t, name)
	eventually(t, 10*time.Second, "the display to work again on the new server", func() bool {
		w, h, err := d.Size()
		return err == nil && w == 320 && h == 200
	})
	if img, err := d.Capture(true); err != nil || img.Bounds().Dx() != 320 {
		t.Errorf("Capture on the new server: %v", err)
	}
}
