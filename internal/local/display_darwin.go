//go:build darwin && cgo

package local

/*
#cgo CFLAGS: -Wno-deprecated-declarations
#cgo LDFLAGS: -framework ApplicationServices -framework CoreGraphics -framework CoreFoundation -framework Carbon
#include <stdlib.h>
#include "display_darwin.h"
*/
import "C"

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/justin06lee/hollow/api"
)

// The values in C's enums are the ones windows_darwin.go names, or an answer
// would mean something else.
const _ = uint(C.BB_OK-winOK) + uint(winOK-C.BB_OK) +
	uint(C.BB_NO_WINDOW-winNoWindow) + uint(winNoWindow-C.BB_NO_WINDOW) +
	uint(C.BB_NOT_TRUSTED-winNotTrusted) + uint(winNotTrusted-C.BB_NOT_TRUSTED) +
	uint(C.BB_NO_AX_WINDOW-winNoAXWindow) + uint(winNoAXWindow-C.BB_NO_AX_WINDOW) +
	uint(C.BB_NO_CLOSE_BUTTON-winNoCloseButton) + uint(winNoCloseButton-C.BB_NO_CLOSE_BUTTON) +
	uint(C.BB_AX_FAILED-winAXFailed) + uint(winAXFailed-C.BB_AX_FAILED)

// trust is what the system says has been granted. It is a value so that a test
// can be an app that was granted nothing, on a Mac that has granted it all.
type trust struct {
	screen func() bool // Screen Recording
	ax     func() bool // Accessibility
}

var systemTrust = trust{
	screen: func() bool { return C.bb_screen_allowed() != 0 },
	ax:     func() bool { return C.bb_ax_trusted() != 0 },
}

// How the screen is captured, best first. macOS 15 marked the first two
// obsolete in favor of ScreenCaptureKit, and they still work, in-process and
// in well under half the time it takes to start screencapture; if a later macOS
// takes them away the last one is there.
type captureHow string

const (
	howDisplay captureHow = "display"       // CGDisplayCreateImage
	howWindows captureHow = "windows"       // CGWindowListCreateImage
	howCLI     captureHow = "screencapture" // /usr/sbin/screencapture
)

// captureEnv forces one way of capturing, and no other, for finding out what
// works on a machine where nothing does.
const captureEnv = "BANGBOO_CAPTURE"

// macDisplay is the main display of the Mac, its pointer and its keyboard.
// Only the main display: the screen the desk shows is the one that has the
// menu bar and the origin, and windows elsewhere are not listed.
type macDisplay struct {
	trust trust

	// What the system is asked, as values, so that a test can answer for it.
	now      func() time.Time
	dblClick func() time.Duration // the interval within which presses are one click
	layoutOf func() layout        // the keyboard layout; empty means the US one
	arrived  func(x, y float64) error

	// in keeps what is posted in order: a chord, a click or a run of typing is
	// not broken up by another's. It guards the fields that follow it.
	in     sync.Mutex
	clicks clickTracker
	held   []Button       // buttons that are down, in the order they went down
	downN  map[Button]int // the click count each went down with, for its release
	flags  uint64         // the modifiers KeyDown is holding
	lay    layout
	layAt  time.Time

	// live is the screen as a stream, for a view that watches it (Stream).
	live liveStream

	capMu   sync.Mutex // guards what follows
	missing map[captureHow]bool
	good    captureHow
	forced  captureHow
}

func newMac(t trust) *macDisplay {
	d := &macDisplay{
		trust:    t,
		now:      time.Now,
		dblClick: systemDoubleClick,
		layoutOf: systemLayout,
		downN:    map[Button]int{},
		missing:  map[captureHow]bool{},
		forced:   captureHow(os.Getenv(captureEnv)),
		live:     liveStream{c: systemLive},
	}
	d.arrived = d.waitForPointer
	return d
}

func systemDoubleClick() time.Duration {
	return time.Duration(float64(C.bb_double_click_interval()) * float64(time.Second))
}

// systemLayout is the layout of the keyboard as the system has it, or an empty
// one when it will not say, and then the US layout stands in.
func systemLayout() layout {
	const codes = 51
	var plain, shifted [codes]C.uint16_t
	if C.bb_layout(&plain[0], &shifted[0], codes) != codes {
		return layout{}
	}
	p, s := make([]uint16, codes), make([]uint16, codes)
	for i := range p {
		p[i], s[i] = uint16(plain[i]), uint16(shifted[i])
	}
	return layoutFrom(p, s)
}

// newDisplay is the Mac's display. It is there when a screen is, and says
// nothing about permissions yet: an agent that has the desk without Screen
// Recording can still list windows, and each thing that needs a permission
// says so, with what to grant, when it is tried.
func newDisplay(State) (Display, error) {
	d := newMac(systemTrust)
	if _, _, err := d.Size(); err != nil {
		return nil, err
	}
	return d, nil
}

func (d *macDisplay) needAX(what string) error {
	if !d.trust.ax() {
		return errAccessibility(what)
	}
	return nil
}

// ---- the screen -----------------------------------------------------------

func (d *macDisplay) Size() (int, int, error) {
	var w, h C.double
	C.bb_main_size(&w, &h)
	if w < 1 || h < 1 {
		return 0, 0, errNoDisplay
	}
	return round(float64(w)), round(float64(h)), nil
}

func (d *macDisplay) pointer() (x, y float64) {
	var cx, cy C.double
	C.bb_pointer(&cx, &cy)
	return float64(cx), float64(cy)
}

func (d *macDisplay) Pointer() (int, int, error) {
	x, y := d.pointer()
	return round(x), round(y), nil
}

func (d *macDisplay) Capture(cursor bool) (*image.RGBA, error) {
	// Without Screen Recording macOS does not refuse: it hands back the
	// wallpaper, and nothing else, as if that were the screen.
	if !d.trust.screen() {
		return nil, errScreenRecording
	}
	w, h, err := d.Size()
	if err != nil {
		return nil, err
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	how, err := d.grabAny(img)
	if err != nil {
		return nil, err
	}
	if isFlat(img) {
		return nil, errFlat(string(how))
	}
	if cursor {
		if x, y, err := d.Pointer(); err == nil {
			drawPointer(img, x, y)
		}
	}
	return img, nil
}

// Stream is Capture for a view that watches the screen: the newest frame of
// a live stream when there can be one, the pointer drawn in by the system,
// else Capture. A frame it hands out is not changed after.
func (d *macDisplay) Stream(cursor bool) (*image.RGBA, error) {
	if !d.trust.screen() {
		return nil, errScreenRecording
	}
	if d.forced == "" {
		w, h, err := d.Size()
		if err != nil {
			return nil, err
		}
		if img := d.live.frame(w, h, cursor); img != nil {
			return img, nil
		}
	}
	return d.Capture(cursor)
}

// order is the ways to capture to try: the one that worked last first, and
// none that this macOS has been found not to have.
func (d *macDisplay) order() []captureHow {
	d.capMu.Lock()
	defer d.capMu.Unlock()
	if d.forced != "" {
		return []captureHow{d.forced}
	}
	all := []captureHow{howDisplay, howWindows, howCLI}
	if d.good != "" {
		all = append([]captureHow{d.good}, all...)
	}
	var out []captureHow
	seen := map[captureHow]bool{}
	for _, h := range all {
		if !seen[h] && !d.missing[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	return out
}

func (d *macDisplay) grabAny(img *image.RGBA) (captureHow, error) {
	var why []string
	for _, how := range d.order() {
		err := d.grab(how, img)
		if err == nil {
			d.capMu.Lock()
			d.good = how
			d.capMu.Unlock()
			return how, nil
		}
		why = append(why, string(how)+": "+err.Error())
	}
	if len(why) == 0 {
		why = append(why, "nothing to capture with")
	}
	return "", fmt.Errorf("could not capture the screen (%s)", strings.Join(why, "; "))
}

func (d *macDisplay) grab(how captureHow, img *image.RGBA) error {
	b := img.Bounds()
	pix := (*C.uint8_t)(unsafe.Pointer(&img.Pix[0]))
	var rc C.int
	switch how {
	case howDisplay:
		rc = C.bb_capture(C.BB_CAP_DISPLAY, pix, C.int(b.Dx()), C.int(b.Dy()))
	case howWindows:
		rc = C.bb_capture(C.BB_CAP_WINDOWS, pix, C.int(b.Dx()), C.int(b.Dy()))
	case howCLI:
		return grabCLI(img)
	default:
		return fmt.Errorf("no such way to capture: %s is display, windows or screencapture", how)
	}
	switch rc {
	case C.BB_CAP_OK:
		return nil
	case C.BB_CAP_MISSING:
		d.capMu.Lock()
		d.missing[how] = true
		d.capMu.Unlock()
		return errors.New("this macOS no longer has it")
	case C.BB_CAP_NULL:
		return errors.New("it gave no image")
	}
	return errors.New("its image could not be drawn")
}

// grabCLI is screencapture, which is slow (it is a process) but is Apple's own
// way and is there when the in-process ones are not. Its picture is in pixels,
// and comes down to points the same way.
func grabCLI(img *image.RGBA) error {
	f, err := os.CreateTemp("", "bangboo-screen-*.png")
	if err != nil {
		return err
	}
	path := f.Name()
	f.Close()
	defer os.Remove(path)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// -x is without the shutter sound, and -D 1 is the main display.
	if out, err := exec.CommandContext(ctx, "/usr/sbin/screencapture", "-x", "-t", "png", "-D", "1", path).CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	if st, err := os.Stat(path); err != nil || st.Size() == 0 {
		return errors.New("it wrote no picture")
	}
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	b := img.Bounds()
	if C.bb_capture_file(cpath, (*C.uint8_t)(unsafe.Pointer(&img.Pix[0])), C.int(b.Dx()), C.int(b.Dy())) != C.BB_CAP_OK {
		return errors.New("its picture could not be read")
	}
	return nil
}

// ---- the pointer ----------------------------------------------------------

var errMouseEvent = errors.New("macOS would not make the mouse event")

func (d *macDisplay) post(kind C.int, x, y float64, btn int, clickState int, dx, dy float64) error {
	if C.bb_mouse(kind, C.double(x), C.double(y), C.int(btn), C.int64_t(clickState), C.uint64_t(d.flags), C.double(dx), C.double(dy)) != 0 {
		return errMouseEvent
	}
	return nil
}

func (d *macDisplay) MoveTo(x, y int) error {
	if err := d.needAX("move the pointer"); err != nil {
		return err
	}
	w, h, err := d.Size()
	if err != nil {
		return err
	}
	if err := checkPoint(x, y, w, h); err != nil {
		return err
	}
	d.in.Lock()
	defer d.in.Unlock()
	cx, cy := d.pointer()
	// With a button down, the pointer does not move: it drags, and what is
	// under it hears of a drag, not of a hover.
	kind, btn, n := C.int(C.BB_MOVE), 0, 0
	if len(d.held) > 0 {
		b := d.held[len(d.held)-1]
		btn, _ = cgButton(b)
		kind, n = C.BB_DRAG, d.downN[b]
	}
	if err := d.post(kind, float64(x), float64(y), btn, n, float64(x)-cx, float64(y)-cy); err != nil {
		return err
	}
	return d.arrived(float64(x), float64(y))
}

// waitForPointer is what makes a move done. A posted move lands a moment
// later, about 5 ms on a Mac that is doing nothing else, and until it does the
// pointer is still where it was: a click that follows at once, and reads
// where the pointer is, would go to the old place. So MoveTo does not return
// until the pointer is there, and says so if it never is, which is better to
// know than a click somewhere else.
func (d *macDisplay) waitForPointer(x, y float64) error {
	deadline := time.Now().Add(300 * time.Millisecond)
	for {
		px, py := d.pointer()
		if math.Abs(px-x) <= 1 && math.Abs(py-y) <= 1 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the pointer did not go to %d,%d: it is at %d,%d, so something else has hold of the mouse, or macOS is dropping what bangboo posts", int(x), int(y), round(px), round(py))
		}
		time.Sleep(time.Millisecond)
	}
}

func (d *macDisplay) Button(b Button, down bool) error {
	btn, err := cgButton(b)
	if err != nil {
		return err
	}
	if err := d.needAX("press the mouse button"); err != nil {
		return err
	}
	d.in.Lock()
	defer d.in.Unlock()
	x, y := d.pointer()
	if !down {
		n := max(d.downN[b], 1)
		d.release(b)
		return d.post(C.BB_UP, x, y, btn, n, 0, 0)
	}
	n := d.clicks.press(b, x, y, d.now(), d.dblClick())
	d.downN[b] = n
	d.release(b) // pressed again without a release: it is on the top of the list, once
	d.held = append(d.held, b)
	return d.post(C.BB_DOWN, x, y, btn, n, 0, 0)
}

func (d *macDisplay) release(b Button) {
	for i, h := range d.held {
		if h == b {
			d.held = append(d.held[:i], d.held[i+1:]...)
			break
		}
	}
}

func (d *macDisplay) Scroll(dx, dy int) error {
	if err := d.needAX("scroll"); err != nil {
		return err
	}
	v, h := scrollLines(dx, dy)
	if v == 0 && h == 0 {
		return nil
	}
	d.in.Lock()
	defer d.in.Unlock()
	if C.bb_scroll(C.int32_t(v), C.int32_t(h), C.uint64_t(d.flags)) != 0 {
		return errors.New("macOS would not make the scroll event")
	}
	return nil
}

// ---- the keyboard ---------------------------------------------------------

var errKeyEvent = errors.New("macOS would not make the key event")

// currentLayout is the keyboard layout, looked up again when it is more than a
// moment old: the user can switch layouts under us, and a lookup is cheap.
// The caller has in.
func (d *macDisplay) currentLayout() layout {
	if d.lay == nil || d.now().Sub(d.layAt) >= 2*time.Second {
		d.lay, d.layAt = d.layoutOf(), d.now()
	}
	return d.lay
}

func (d *macDisplay) postKeys(evs []keyEvent) error {
	for _, e := range evs {
		down, mod := C.int(0), C.int(0)
		if e.down {
			down = 1
		}
		if e.mod {
			mod = 1
		}
		if C.bb_key(C.uint16_t(e.code), down, C.uint64_t(e.flags), mod) != 0 {
			return errKeyEvent
		}
	}
	return nil
}

func (d *macDisplay) KeyDown(chord string) error {
	if err := d.needAX("press keys"); err != nil {
		return err
	}
	d.in.Lock()
	defer d.in.Unlock()
	c, err := parseChord(chord, d.currentLayout())
	if err != nil {
		return err
	}
	evs, flags := c.press(d.flags)
	d.flags = flags
	return d.postKeys(evs)
}

func (d *macDisplay) KeyUp(chord string) error {
	if err := d.needAX("release keys"); err != nil {
		return err
	}
	d.in.Lock()
	defer d.in.Unlock()
	c, err := parseChord(chord, d.currentLayout())
	if err != nil {
		return err
	}
	evs, flags := c.release(d.flags)
	d.flags = flags
	return d.postKeys(evs)
}

func (d *macDisplay) Type(text string) error {
	if err := d.needAX("type"); err != nil {
		return err
	}
	d.in.Lock()
	defer d.in.Unlock()
	for _, s := range typePlan(text, d.currentLayout()) {
		flags := d.flags | s.flags
		if !s.key || len(s.text) > 0 {
			var u *C.uint16_t
			if len(s.text) > 0 {
				u = (*C.uint16_t)(unsafe.Pointer(&s.text[0]))
			}
			if C.bb_text(C.uint16_t(s.code), C.uint64_t(flags), u, C.int(len(s.text))) != 0 {
				return errKeyEvent
			}
		} else if err := d.postKeys([]keyEvent{{code: s.code, down: true, flags: flags}, {code: s.code, flags: flags}}); err != nil {
			return err
		}
		// Events are posted faster than some applications take them, and a
		// character that is dropped is worse than a millisecond.
		time.Sleep(time.Millisecond)
	}
	return nil
}

// ---- windows --------------------------------------------------------------

func (d *macDisplay) Windows() ([]api.Window, error) {
	var arr *C.bb_window
	var front C.int32_t
	n := int(C.bb_windows(&arr, &front))
	if n < 0 {
		return nil, errors.New("macOS would not list the windows")
	}
	defer C.bb_windows_free(arr, C.int(n))
	raw := make([]rawWindow, 0, n)
	if n > 0 {
		for _, w := range unsafe.Slice(arr, n) {
			raw = append(raw, rawWindow{
				id: uint32(w.id), pid: int(w.pid), layer: int(w.layer), alpha: float64(w.alpha),
				x: float64(w.x), y: float64(w.y), w: float64(w.w), h: float64(w.h),
				owner: C.GoString(w.owner), title: C.GoString(w.title),
			})
		}
	}
	sw, sh, err := d.Size()
	if err != nil {
		return nil, err
	}
	return listWindows(raw, int(front), sw, sh), nil
}

func (d *macDisplay) WindowAction(id, action string) error {
	var act C.int
	switch action {
	case "activate":
		act = C.BB_ACT_ACTIVATE
	case "close":
		act = C.BB_ACT_CLOSE
	default:
		return fmt.Errorf("unknown window action %q: activate or close", action)
	}
	n, err := strconv.ParseUint(id, 10, 32)
	if err != nil {
		return fmt.Errorf("%q is not a window id: use one from the window list", id)
	}
	if err := d.needAX("raise or close windows"); err != nil {
		return err
	}
	var detail C.int
	rc := C.bb_window_action(C.uint32_t(n), act, &detail)
	return windowError(int(rc), int(detail), id, action)
}

// probeWindow finds a window the way WindowAction would and does nothing to
// it: how is 1 when it was found by its number and 2 when by where it is.
func (d *macDisplay) probeWindow(id string) (how int, err error) {
	n, err := strconv.ParseUint(id, 10, 32)
	if err != nil {
		return 0, err
	}
	var detail C.int
	rc := C.bb_window_action(C.uint32_t(n), C.BB_ACT_PROBE, &detail)
	if err := windowError(int(rc), int(detail), id, "find"); err != nil {
		return 0, err
	}
	return int(detail), nil
}

// ---- the clipboard --------------------------------------------------------

// The clipboard is pbpaste and pbcopy: they are there on every Mac, they work
// from any process, and they take the text as bytes in whatever the locale is,
// so the locale is said to be UTF-8 or anything but ASCII comes back mangled.
func pasteboard(ctx context.Context, name string, stdin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "LANG=en_US.UTF-8", "LC_ALL=en_US.UTF-8")
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(stderr.String()))
	}
	return out.String(), nil
}

func (d *macDisplay) Clipboard() (string, error) {
	return pasteboard(context.Background(), "/usr/bin/pbpaste", "", "-Prefer", "txt")
}

func (d *macDisplay) SetClipboard(text string) error {
	_, err := pasteboard(context.Background(), "/usr/bin/pbcopy", text)
	return err
}

var _ Display = (*macDisplay)(nil)
