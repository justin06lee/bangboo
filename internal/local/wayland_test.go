package local

import (
	"errors"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// ---- keys ------------------------------------------------------------------

func TestKeysymName(t *testing.T) {
	tests := []struct {
		name string
		want uint32
	}{
		{"a", 'a'}, {"A", 'A'}, {"1", '1'}, {"é", 0xe9}, {"한", 0x0100d55c},
		{"Return", 0xff0d}, {"enter", 0xff0d}, {"ctrl", 0xffe3}, {"Control_R", 0xffe4},
		{"super", 0xffeb}, {"cmd", 0xffeb}, {"alt", 0xffe9}, {"shift", 0xffe1},
		{"Page_Down", 0xff56}, {"Next", 0xff56}, {"esc", 0xff1b}, {"BackSpace", 0xff08},
		{"F1", 0xffbe}, {"f12", 0xffc9}, {"F35", 0xffe0}, {"plus", '+'}, {"minus", '-'},
		{"space", ' '}, {"0xff0d", 0xff0d},
	}
	for _, tc := range tests {
		got, err := keysymName(tc.name)
		if err != nil || got != tc.want {
			t.Errorf("%q: got %#x, %v; want %#x", tc.name, got, err, tc.want)
		}
	}
	for _, bad := range []string{"F0", "F36", "nosuchkey", "Fx"} {
		if _, err := keysymName(bad); err == nil {
			t.Errorf("%q was taken for a key", bad)
		}
	}
}

func TestRuneKeysym(t *testing.T) {
	for r, want := range map[rune]uint32{'\n': 0xff0d, '\t': 0xff09, 'z': 'z', '~': '~', 'ü': 0xfc, '€': 0x010020ac} {
		if got := runeKeysym(r); got != want {
			t.Errorf("%q: got %#x, want %#x", r, got, want)
		}
	}
}

func TestChordKeysyms(t *testing.T) {
	down, err := chordKeysyms("t+ctrl+shift", true)
	if err != nil {
		t.Fatal(err)
	}
	if want := []uint32{0xffe3, 0xffe1, 't'}; !reflect.DeepEqual(down, want) {
		t.Errorf("down: got %#x, want %#x", down, want)
	}
	up, _ := chordKeysyms("t+ctrl+shift", false)
	if want := []uint32{'t', 0xffe1, 0xffe3}; !reflect.DeepEqual(up, want) {
		t.Errorf("up: got %#x, want %#x", up, want)
	}
	if got, _ := chordKeysyms("ctrl++", true); !reflect.DeepEqual(got, []uint32{0xffe3, '+'}) {
		t.Errorf("ctrl++: got %#x", got)
	}
	if _, err := chordKeysyms("ctrl+bogus", true); err == nil {
		t.Error("an unknown key in a chord was taken")
	}
}

// ---- a stand-in portal ------------------------------------------------------

type fakePortal struct {
	mu     sync.Mutex
	opens  []string   // the token each open was given
	answer chan error // what the person at the screen says, when set
	token  string     // the restore token a session brings
	st     portalStream
	last   *fakeSession
}

func (p *fakePortal) open(token string) (portalSession, error) {
	p.mu.Lock()
	p.opens = append(p.opens, token)
	answer := p.answer
	p.mu.Unlock()
	if answer != nil {
		if err := <-answer; err != nil {
			return nil, err
		}
	}
	s := &fakeSession{st: p.st, token: p.token, ended: make(chan struct{})}
	p.mu.Lock()
	p.last = s
	p.mu.Unlock()
	return s, nil
}

func (p *fakePortal) openCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.opens)
}

type fakeSession struct {
	st     portalStream
	token  string
	mu     sync.Mutex
	calls  []string
	ended  chan struct{}
	closed bool
}

func (s *fakeSession) record(f string, a ...any) error {
	s.mu.Lock()
	s.calls = append(s.calls, fmt.Sprintf(f, a...))
	s.mu.Unlock()
	return nil
}
func (s *fakeSession) log() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}
func (s *fakeSession) stream() portalStream        { return s.st }
func (s *fakeSession) restoreToken() string        { return s.token }
func (s *fakeSession) pipewire() (*os.File, error) { return nil, errors.New("no pipewire here") }
func (s *fakeSession) motion(x, y float64) error   { return s.record("motion %v,%v", x, y) }
func (s *fakeSession) button(c int32, d bool) error {
	return s.record("button %#x %v", c, d)
}
func (s *fakeSession) axis(h bool, n int32) error    { return s.record("axis %v %d", h, n) }
func (s *fakeSession) keysym(k uint32, d bool) error { return s.record("key %#x %v", k, d) }
func (s *fakeSession) done() <-chan struct{}         { return s.ended }
func (s *fakeSession) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.closed = true
		close(s.ended)
	}
}

type fakeFrames struct {
	mu      sync.Mutex
	img     *image.RGBA
	seq     uint64
	err     error
	stopped bool
}

func (f *fakeFrames) newest() (*image.RGBA, uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.img, f.seq, f.err
}
func (f *fakeFrames) stop() { f.mu.Lock(); f.stopped = true; f.mu.Unlock() }
func (f *fakeFrames) isStopped() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stopped
}

// quick shortens the waits for a test, and puts the token in its own folder.
func quick(t *testing.T) {
	t.Helper()
	t.Setenv("BANGBOO_HOME", t.TempDir())
	ask, pause, idle, frames, first := waylandAsk, waylandRefusedPause, waylandSessionIdle, waylandFramesIdle, waylandFirstFrame
	waylandAsk, waylandRefusedPause, waylandSessionIdle, waylandFramesIdle, waylandFirstFrame =
		50*time.Millisecond, time.Hour, time.Hour, time.Hour, 200*time.Millisecond
	t.Cleanup(func() {
		waylandAsk, waylandRefusedPause, waylandSessionIdle, waylandFramesIdle, waylandFirstFrame = ask, pause, idle, frames, first
	})
}

func newTestWayland(p *fakePortal, frames *fakeFrames) *wayland {
	start := func(portalSession, int, int) (frameSource, error) { return frames, nil }
	w := newWayland(p, start, clipboard{}, func() error { return nil })
	w.host = "tenet"
	return w
}

// ---- consent ---------------------------------------------------------------

func TestWaylandWaitsForConsentOnce(t *testing.T) {
	quick(t)
	p := &fakePortal{answer: make(chan error), token: "tok-1", st: portalStream{node: 42, w: 2560, h: 1440}}
	w := newTestWayland(p, &fakeFrames{})

	// The question is on the screen: every use says so, at once, and it is
	// asked only the one time.
	for i := 0; i < 3; i++ {
		err := w.MoveTo(10, 10)
		if !errors.Is(err, ErrAwaitingConsent) {
			t.Fatalf("while asking: %v", err)
		}
		if !strings.Contains(err.Error(), "tenet's screen") {
			t.Errorf("doesn't say where: %v", err)
		}
	}
	if !errors.Is(w.Waiting(), ErrAwaitingConsent) {
		t.Errorf("Waiting while asking: %v", w.Waiting())
	}
	if n := p.openCount(); n != 1 {
		t.Fatalf("asked %d times", n)
	}

	p.answer <- nil // allowed
	deadline := time.Now().Add(2 * time.Second)
	for w.MoveTo(10, 10) != nil {
		if time.Now().After(deadline) {
			t.Fatal("never let through after it was allowed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if w.Waiting() != nil {
		t.Errorf("still waiting after the answer: %v", w.Waiting())
	}
	if got, _ := os.ReadFile(filepath.Join(os.Getenv("BANGBOO_HOME"), "wayland-restore-token")); strings.TrimSpace(string(got)) != "tok-1" {
		t.Errorf("token not kept: %q", got)
	}

	// A process started later presents the token, and isn't held up.
	p2 := &fakePortal{token: "tok-2", st: p.st}
	w2 := newTestWayland(p2, &fakeFrames{})
	if err := w2.MoveTo(1, 1); err != nil {
		t.Fatal(err)
	}
	if p2.opens[0] != "tok-1" {
		t.Errorf("presented %q, want the kept token", p2.opens[0])
	}
	if got, _ := os.ReadFile(w2.tokenFile); strings.TrimSpace(string(got)) != "tok-2" {
		t.Errorf("the new token replaces the old: %q", got)
	}
}

func TestWaylandRefusalIsNotAskedAgainAtOnce(t *testing.T) {
	quick(t)
	p := &fakePortal{answer: make(chan error, 1), st: portalStream{node: 1, w: 100, h: 100}}
	p.answer <- errRefused
	w := newTestWayland(p, &fakeFrames{})
	err := w.MoveTo(1, 1)
	for errors.Is(err, ErrAwaitingConsent) {
		time.Sleep(10 * time.Millisecond)
		err = w.MoveTo(1, 1)
	}
	if err == nil || !strings.Contains(err.Error(), "turned down at tenet's screen") {
		t.Fatalf("after a no: %v", err)
	}
	if w.Waiting() == nil {
		t.Error("Waiting says nothing of the no")
	}
	if n := p.openCount(); n != 1 {
		t.Errorf("asked again straight after a no: %d", n)
	}
	waylandRefusedPause = 0
	p.answer <- nil
	if err := w.MoveTo(1, 1); err != nil {
		t.Errorf("after the pause: %v", err)
	}
}

func TestWaylandSessionEndedIsOpenedAgain(t *testing.T) {
	quick(t)
	p := &fakePortal{st: portalStream{node: 1, w: 100, h: 100}}
	w := newTestWayland(p, &fakeFrames{})
	if err := w.MoveTo(1, 1); err != nil {
		t.Fatal(err)
	}
	p.last.close() // the desktop ended it
	if err := w.MoveTo(2, 2); err != nil {
		t.Fatal(err)
	}
	if n := p.openCount(); n != 2 {
		t.Errorf("opened %d times, want 2", n)
	}
}

func TestWaylandSessionEndsWhenIdle(t *testing.T) {
	quick(t)
	waylandSessionIdle = 30 * time.Millisecond
	p := &fakePortal{st: portalStream{node: 1, w: 100, h: 100}}
	w := newTestWayland(p, &fakeFrames{})
	if err := w.MoveTo(1, 1); err != nil {
		t.Fatal(err)
	}
	s := p.last
	select {
	case <-s.done():
	case <-time.After(2 * time.Second):
		t.Fatal("the session outlived its use")
	}
}

// ---- input -----------------------------------------------------------------

func TestWaylandInput(t *testing.T) {
	quick(t)
	p := &fakePortal{st: portalStream{node: 7, w: 1920, h: 1080}}
	w := newTestWayland(p, &fakeFrames{})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(w.MoveTo(5000, -3)) // held to the screen
	must(w.Button(Left, true))
	must(w.Button(Left, false))
	must(w.Button(Right, true))
	must(w.Scroll(0, 3))
	must(w.Scroll(-2, 0))
	must(w.KeyDown("ctrl+l"))
	must(w.KeyUp("ctrl+l"))
	must(w.Type("Hi\n"))
	want := []string{
		"motion 1919,0",
		"button 0x110 true", "button 0x110 false", "button 0x111 true",
		"axis false 3", "axis true -2",
		"key 0xffe3 true", "key 0x6c true", "key 0x6c false", "key 0xffe3 false",
		"key 0x48 true", "key 0x48 false", "key 0x69 true", "key 0x69 false", "key 0xff0d true", "key 0xff0d false",
	}
	if got := p.last.log(); !reflect.DeepEqual(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if x, y, _ := w.Pointer(); x != 1919 || y != 0 {
		t.Errorf("pointer at %d,%d", x, y)
	}
	if err := w.Scroll(0, 501); err == nil {
		t.Error("501 notches were turned")
	}
	if err := w.Button(Button(9), true); err == nil {
		t.Error("button 9 was pressed")
	}
	if sw, sh, _ := w.Size(); sw != 1920 || sh != 1080 {
		t.Errorf("size %dx%d", sw, sh)
	}
	if _, err := w.Windows(); err == nil {
		t.Error("Wayland listed windows")
	}
}

// ---- the picture -----------------------------------------------------------

func TestWaylandFrames(t *testing.T) {
	quick(t)
	waylandFramesIdle = 40 * time.Millisecond
	p := &fakePortal{st: portalStream{node: 7, w: 4, h: 2}}
	f := &fakeFrames{}
	var started []string
	start := func(s portalSession, w, h int) (frameSource, error) {
		started = append(started, fmt.Sprintf("%d %dx%d", s.stream().node, w, h))
		return f, nil
	}
	w := newWayland(p, start, clipboard{}, func() error { return nil })

	// No frame yet: waited for, then given up on.
	if _, err := w.Capture(true); err == nil {
		t.Fatal("a picture from a stream that sent none")
	}
	if !f.isStopped() {
		t.Error("a stream with no picture was left running")
	}
	img := image.NewRGBA(image.Rect(0, 0, 4, 2))
	f.mu.Lock()
	f.img, f.seq, f.stopped = img, 1, false
	f.mu.Unlock()
	got, err := w.Stream(true)
	if err != nil || got != img {
		t.Fatalf("got %v, %v", got, err)
	}
	if want := []string{"7 4x2", "7 4x2"}; !reflect.DeepEqual(started, want) {
		t.Errorf("started %v, want %v", started, want)
	}
	// Unwatched, it stops.
	deadline := time.Now().Add(2 * time.Second)
	for !f.isStopped() {
		if time.Now().After(deadline) {
			t.Fatal("the picture ran on with nobody watching")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestGstArgs(t *testing.T) {
	got := strings.Join(gstArgs(42, 2560, 1440), " ")
	for _, want := range []string{"pipewiresrc fd=3 path=42", "format=RGBA,width=2560,height=1440", "fdsink fd=4", "max-rate=30"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
}

// runFrames reads frames of the size asked for, keeps the newest, and says
// why the pipeline ended in GStreamer's own words.
func TestRunFrames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell")
	}
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devnull.Close()

	// two 2x2 frames (16 bytes each), the second all 7s
	g, err := runFrames(exec.Command("sh", "-c", `printf '%016d' 0 >&4; printf '7777777777777777' >&4; sleep 5`), devnull, 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer g.stop()
	deadline := time.Now().Add(3 * time.Second)
	for {
		img, seq, err := g.newest()
		if err != nil {
			t.Fatal(err)
		}
		if seq == 2 {
			if img.Pix[0] != '7' || img.Bounds().Dx() != 2 {
				t.Errorf("newest frame is %v", img.Pix)
			}
			if img.Pix[3] != 0xff || img.Pix[15] != 0xff {
				t.Errorf("a frame isn't opaque: %v", img.Pix)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("got to frame %d", seq)
		}
		time.Sleep(10 * time.Millisecond)
	}

	g.stop()
	deadline = time.Now().Add(3 * time.Second)
	for {
		if _, _, err := g.newest(); err != nil {
			if !errors.Is(err, errFramesStopped) {
				t.Errorf("a stopped pipeline said %v", err)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a stopped pipeline never said so")
		}
		time.Sleep(10 * time.Millisecond)
	}

	g2, err := runFrames(exec.Command("sh", "-c", `echo 'WARNING: erroneous pipeline: no element "pipewiresrc"' >&2; exit 1`), devnull, 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		_, _, err := g2.newest()
		if err != nil {
			if !errors.Is(err, errNoPipewiresrc) {
				t.Errorf("missing plugin said as %v", err)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a pipeline that ended never said so")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// ---- the portal's answers ----------------------------------------------------

func TestParseStreams(t *testing.T) {
	v := dbus.MakeVariant([][]any{
		{uint32(97), map[string]dbus.Variant{
			"size":     dbus.MakeVariant([]any{int32(2560), int32(1440)}),
			"position": dbus.MakeVariant([]any{int32(0), int32(0)}),
		}},
	})
	got := parseStreams(v)
	if want := []portalStream{{node: 97, w: 2560, h: 1440}}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if parseStreams(dbus.MakeVariant("nonsense")) != nil {
		t.Error("streams read out of nonsense")
	}
}

func TestParseResponse(t *testing.T) {
	a, ok := parseResponse([]any{uint32(1), map[string]dbus.Variant{}})
	if !ok || a.code != 1 {
		t.Errorf("got %+v, %v", a, ok)
	}
	if _, ok := parseResponse([]any{"x"}); ok {
		t.Error("a malformed response was read")
	}
	if sessionHandle(dbus.MakeVariant("/org/freedesktop/portal/desktop/session/1_2/t")) == "" ||
		sessionHandle(dbus.MakeVariant(dbus.ObjectPath("/a/b"))) != "/a/b" {
		t.Error("session handle not read")
	}
}

func TestDeskReadyAsksNothingOfAWaylandScreen(t *testing.T) {
	quick(t)
	p := &fakePortal{st: portalStream{node: 1, w: 10, h: 10}}
	w := newTestWayland(p, &fakeFrames{})
	d := With(w, Person)
	if _, _, err := d.Ready(); err != nil {
		t.Fatal(err)
	}
	if p.openCount() != 0 {
		t.Error("checking the desk asked the person at the screen")
	}
	w.ready = func() error { return errNoPipewiresrc }
	if _, _, err := d.Ready(); !errors.Is(err, errNoPipewiresrc) {
		t.Errorf("got %v", err)
	}
}
