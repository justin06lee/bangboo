package gateway

import (
	"bytes"
	"fmt"
	"image/jpeg"
	"io"
	"net/http"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/justin06lee/bangboo/internal/local"
)

func decodeFrame(t *testing.T, m message) (int, int) {
	t.Helper()
	img, err := jpeg.Decode(bytes.NewReader(m.data))
	if err != nil {
		t.Fatalf("a frame is not a JPEG: %v", err)
	}
	return img.Bounds().Dx(), img.Bounds().Dy()
}

func localStream(e *env, query string) *viewer {
	tok := e.mint("local/desktop", false, 0).Token
	return e.dial("/v1/desks/local/desktop/stream?t="+tok+"&fps=30"+query, nil)
}

func TestLocalStreamFrames(t *testing.T) {
	e := newEnv(t, envOpts{})
	v := localStream(e, "")

	m, ok := v.next(3*time.Second, isType("hello"))
	if !ok {
		t.Fatal("no hello")
	}
	h := m.json()
	if h["screen_w"] != 64.0 || h["screen_h"] != 40.0 || h["frame_w"] != 64.0 || h["frame_h"] != 40.0 {
		t.Errorf("hello geometry: %v", h)
	}
	if h["os"] != runtime.GOOS || h["desk"] != "local/desktop" || h["input"] != true || h["held"] != false {
		t.Errorf("the gateway's additions to the hello: %v", h)
	}
	f, ok := v.next(3*time.Second, isFrame)
	if !ok {
		t.Fatal("no frame")
	}
	if w, h := decodeFrame(t, f); w != 64 || h != 40 {
		t.Errorf("frame is %dx%d", w, h)
	}

	// Only when pixels changed.
	if !v.quiet(500*time.Millisecond, isFrame) {
		t.Error("frames kept coming for a screen that did not change")
	}
	e.disp.bump()
	if _, ok := v.next(3*time.Second, isFrame); !ok {
		t.Error("no frame after the screen changed")
	}
	// Geometry changing sends a new hello and a frame of the new size.
	e.disp.resize(80, 50)
	m, ok = v.next(3*time.Second, func(m message) bool { return isType("hello")(m) && m.json()["screen_w"] == 80.0 })
	if !ok {
		t.Fatal("no hello after the screen was resized")
	}
	f, ok = v.next(3*time.Second, isFrame)
	if !ok {
		t.Fatal("no frame after the resize")
	}
	if w, h := decodeFrame(t, f); w != 80 || h != 50 {
		t.Errorf("frame after resize is %dx%d", w, h)
	}
}

func TestLocalStreamScaling(t *testing.T) {
	e := newEnv(t, envOpts{})
	v := localStream(e, "&max_w=32")
	m, ok := v.next(3*time.Second, isType("hello"))
	if !ok {
		t.Fatal("no hello")
	}
	h := m.json()
	if h["screen_w"] != 64.0 || h["frame_w"] != 32.0 || h["frame_h"] != 20.0 {
		t.Errorf("hello with max_w=32: %v", h)
	}
	f, _ := v.next(3*time.Second, isFrame)
	if w, h := decodeFrame(t, f); w != 32 || h != 20 {
		t.Errorf("scaled frame is %dx%d", w, h)
	}
}

func TestLocalStreamRefresh(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for the refresh")
	}
	e := newEnv(t, envOpts{})
	v := localStream(e, "")
	if _, ok := v.next(3*time.Second, isFrame); !ok {
		t.Fatal("no first frame")
	}
	// An unchanged screen is sent again after streamRefresh.
	start := time.Now()
	if _, ok := v.next(streamRefresh+2*time.Second, isFrame); !ok {
		t.Fatal("no forced refresh")
	}
	if d := time.Since(start); d < streamRefresh-500*time.Millisecond {
		t.Errorf("refreshed after %v, want about %v", d, streamRefresh)
	}
}

func TestLocalStreamInput(t *testing.T) {
	e := newEnv(t, envOpts{})
	v := localStream(e, "")
	if _, ok := v.next(3*time.Second, isType("hello")); !ok {
		t.Fatal("no hello")
	}

	// Hovering is not taking over: the machine's pointer does not follow it.
	v.send(map[string]any{"t": "move", "x": 5, "y": 5})
	time.Sleep(200 * time.Millisecond)
	if len(e.disp.log()) != 0 || local.PersonHasIt() {
		t.Fatalf("a hover reached the desk: %v", e.disp.log())
	}

	// The first click takes it, and is applied.
	v.send(map[string]any{"t": "down", "b": 1, "x": 10, "y": 12})
	if m, ok := v.next(3*time.Second, isType("takeover")); !ok || m.json()["held"] != true {
		t.Fatalf("no takeover confirmation: %v %v", m.json(), ok)
	}
	if !local.PersonHasIt() {
		t.Error("a person's hold was not recorded")
	}
	waitFor(t, "the press", func() bool { return e.disp.has("button 1 true") })
	if got := e.disp.log(); got[0] != "moveto 10,12" {
		t.Errorf("the press did not move the pointer first: %v", got)
	}

	// Now moves count, and out-of-range coordinates are pulled onto the screen.
	v.send(map[string]any{"t": "move", "x": 1000, "y": -5})
	waitFor(t, "the move", func() bool { return e.disp.has("moveto 63,0") })
	v.send(map[string]any{"t": "up", "b": 3, "x": 20, "y": 21})
	waitFor(t, "the release", func() bool { return e.disp.has("button 3 false") })
	v.send(map[string]any{"t": "wheel", "dx": 0, "dy": 3, "x": 30, "y": 30})
	waitFor(t, "the wheel", func() bool { return e.disp.has("scroll 0,3") })
	v.send(map[string]any{"t": "wheel", "dx": 0, "dy": 500, "x": 30, "y": 30})
	waitFor(t, "a clamped wheel", func() bool { return e.disp.has("scroll 0,20") })
	v.send(map[string]any{"t": "key", "keys": "ctrl+l"})
	waitFor(t, "the chord", func() bool { return e.disp.has("keyup ctrl+l") })
	if !e.disp.has("keydown ctrl+l") {
		t.Error("the chord was not pressed")
	}

	// Typed text is typed whole, braces included: {{ is a secret placeholder
	// to an agent, and only that.
	v.send(map[string]any{"t": "type", "text": "hello {{ .Name }}!"})
	typedSoFar := func() (typed string, braces bool) {
		for _, c := range e.disp.log() {
			if s, ok := strings.CutPrefix(c, "type "); ok {
				braces = braces || strings.Contains(s, "{{")
				typed += s
			}
		}
		return
	}
	waitFor(t, "the text", func() bool { typed, _ := typedSoFar(); return typed == "hello {{ .Name }}!" })
	if _, braces := typedSoFar(); braces {
		t.Error("a piece with braces that touch reached the desk")
	}

	// A short paste: on the clipboard, then the desk's own paste chord.
	chord := "ctrl+v"
	if runtime.GOOS == "darwin" {
		chord = "super+v"
	}
	v.send(map[string]any{"t": "paste", "text": "some text"})
	waitFor(t, "the paste chord", func() bool { return e.disp.has("keyup " + chord) })
	if c, _ := e.disp.Clipboard(); c != "some text" {
		t.Errorf("clipboard %q", c)
	}
	// A long one is left on the clipboard, and the viewer is told.
	long := strings.Repeat("x", maxPasteTyped+1)
	before := len(e.disp.log())
	v.send(map[string]any{"t": "paste", "text": long})
	if m, ok := v.next(3*time.Second, isType("notice")); !ok || !strings.Contains(m.json()["message"].(string), "clipboard") {
		t.Errorf("no notice for a long paste: %v", m.json())
	}
	if c, _ := e.disp.Clipboard(); c != long {
		t.Error("the long paste is not on the clipboard")
	}
	for _, c := range e.disp.log()[before:] {
		if strings.HasPrefix(c, "keydown") {
			t.Errorf("a long paste was pasted: %s", c)
		}
	}

	// Unknown input is an error to the viewer, not a crash.
	v.send(map[string]any{"t": "explode"})
	if _, ok := v.next(3*time.Second, isType("error")); !ok {
		t.Error("no error for an unknown input")
	}

	// Handing back.
	v.send(map[string]any{"t": "handback"})
	if m, ok := v.next(3*time.Second, isType("takeover")); !ok || m.json()["held"] != false {
		t.Fatalf("no hand-back confirmation: %v", m.json())
	}
	if local.PersonHasIt() {
		t.Error("the person's hold outlived the hand-back")
	}
	n := len(e.disp.log())
	v.send(map[string]any{"t": "move", "x": 1, "y": 1})
	time.Sleep(200 * time.Millisecond)
	if len(e.disp.log()) != n {
		t.Error("a hover after the hand-back reached the desk")
	}

	// Taking over explicitly, then vanishing: the desk goes back.
	v.send(map[string]any{"t": "takeover"})
	if m, ok := v.next(3*time.Second, isType("takeover")); !ok || m.json()["held"] != true {
		t.Fatalf("no takeover confirmation: %v", m.json())
	}
	if !local.PersonHasIt() {
		t.Fatal("no hold")
	}
	v.c.CloseNow()
	waitFor(t, "the release on disconnect", func() bool { return !local.PersonHasIt() })
}

func TestLocalStreamViewOnly(t *testing.T) {
	e := newEnv(t, envOpts{})
	tok := e.mint("local/desktop", true, 0).Token
	v := e.dial("/v1/desks/local/desktop/stream?t="+tok+"&fps=30&input=1", nil) // the query cannot widen the token
	m, ok := v.next(3*time.Second, isType("hello"))
	if !ok || m.json()["input"] != false {
		t.Fatalf("hello for a view-only token: %v", m.json())
	}
	if _, ok := v.next(3*time.Second, isFrame); !ok {
		t.Fatal("a view-only stream shows nothing")
	}
	for _, in := range []map[string]any{
		{"t": "down", "b": 1, "x": 1, "y": 1}, {"t": "key", "keys": "Return"}, {"t": "type", "text": "x"},
		{"t": "paste", "text": "x"}, {"t": "wheel", "dy": 1, "x": 1, "y": 1},
	} {
		v.send(in)
	}
	v.send(map[string]any{"t": "takeover"})
	m, ok = v.next(3*time.Second, isType("takeover"))
	if !ok || m.json()["held"] != false || m.json()["error"] == nil {
		t.Errorf("takeover on a view-only stream: %v", m.json())
	}
	time.Sleep(200 * time.Millisecond)
	if got := e.disp.log(); len(got) != 0 {
		t.Errorf("a view-only stream drove the desk: %v", got)
	}
	if local.PersonHasIt() {
		t.Error("a view-only stream took the desk")
	}

	// input=0 on a full token does the same.
	full := e.mint("local/desktop", false, 0).Token
	v2 := e.dial("/v1/desks/local/desktop/stream?t="+full+"&fps=30&input=0", nil)
	v2.send(map[string]any{"t": "down", "b": 1, "x": 1, "y": 1})
	time.Sleep(200 * time.Millisecond)
	if len(e.disp.log()) != 0 {
		t.Error("input=0 did not make the stream view-only")
	}
}

func TestLocalStreamMasterHeader(t *testing.T) {
	e := newEnv(t, envOpts{})
	v := e.dial("/v1/desks/local/desktop/stream?fps=30", http.Header{"Authorization": {"Bearer " + e.token}})
	if _, ok := v.next(3*time.Second, isFrame); !ok {
		t.Error("the master token in a header did not open a stream")
	}
}

func TestLocalStreamTwoViewersOneHold(t *testing.T) {
	e := newEnv(t, envOpts{})
	a, b := localStream(e, ""), localStream(e, "")
	a.send(map[string]any{"t": "takeover"})
	b.send(map[string]any{"t": "takeover"})
	if _, ok := a.next(3*time.Second, isType("takeover")); !ok {
		t.Fatal("a")
	}
	if _, ok := b.next(3*time.Second, isType("takeover")); !ok {
		t.Fatal("b")
	}
	a.send(map[string]any{"t": "handback"})
	if _, ok := a.next(3*time.Second, isType("takeover")); !ok {
		t.Fatal("a handback")
	}
	if !local.PersonHasIt() {
		t.Error("one viewer handing back released the other's hold")
	}
	b.c.CloseNow()
	waitFor(t, "the last release", func() bool { return !local.PersonHasIt() })
}

func TestLocalStreamExpiry(t *testing.T) {
	e := newEnv(t, envOpts{})
	tok := e.mint("local/desktop", false, 1).Token
	v := e.dial("/v1/desks/local/desktop/stream?t="+tok+"&fps=30", nil)
	if _, ok := v.next(3*time.Second, isFrame); !ok {
		t.Fatal("no frame")
	}
	v.send(map[string]any{"t": "takeover"})
	if _, ok := v.next(3*time.Second, isType("takeover")); !ok {
		t.Fatal("no takeover")
	}
	for {
		_, err := v.read(5 * time.Second)
		if err != nil {
			if websocket.CloseStatus(err) != 4001 {
				t.Fatalf("closed with %v, want 4001", err)
			}
			break
		}
	}
	waitFor(t, "the release at expiry", func() bool { return !local.PersonHasIt() })
}

func TestLocalStreamCaptureError(t *testing.T) {
	e := newEnv(t, envOpts{})
	e.disp.fail = errNoCapture
	tok := e.mint("local/desktop", false, 0).Token
	if st, _ := e.dialErr("/v1/desks/local/desktop/stream?t="+tok, nil); st != 503 {
		t.Errorf("a desk that cannot be captured: %d, want 503", st)
	}
	// A plain GET only opens the desk, which is why it can be answered without a capture.
	if res := e.do("GET", "/v1/desks/local/desktop/stream?t="+tok, "", nil); res.StatusCode != 426 {
		t.Errorf("diagnostic GET: %d, want 426", res.StatusCode)
	}
}

// A screen waiting on the person at it to allow sharing says so as it is,
// both to the stream and to the plain GET a page makes to learn why its
// stream was refused.
func TestLocalStreamAwaitingConsent(t *testing.T) {
	e := newEnv(t, envOpts{})
	waiting := fmt.Errorf("Waiting for someone at tenet's screen to allow sharing it%w", errConsentForTest)
	e.disp.mu.Lock()
	e.disp.fail, e.disp.waiting = waiting, waiting
	e.disp.mu.Unlock()
	tok := e.mint("local/desktop", false, 0).Token
	if st, _ := e.dialErr("/v1/desks/local/desktop/stream?t="+tok, nil); st != 503 {
		t.Errorf("stream while waiting: %d, want 503", st)
	}
	res := e.do("GET", "/v1/desks/local/desktop/stream?t="+tok, "", nil)
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != 503 || !strings.Contains(string(body), "Waiting for someone at tenet's screen") || strings.Contains(string(body), "cannot be captured") {
		t.Errorf("diagnostic GET while waiting: %d %s", res.StatusCode, body)
	}
	e.disp.mu.Lock()
	e.disp.fail, e.disp.waiting = nil, nil
	e.disp.mu.Unlock()
	if res := e.do("GET", "/v1/desks/local/desktop/stream?t="+tok, "", nil); res.StatusCode != 426 {
		t.Errorf("diagnostic GET once allowed: %d, want 426", res.StatusCode)
	}
}

// errConsentForTest stands for local.ErrAwaitingConsent, wrapped as the
// Wayland display wraps it.
var errConsentForTest = consentWrap{}

type consentWrap struct{}

func (consentWrap) Error() string        { return "" }
func (consentWrap) Is(target error) bool { return target == local.ErrAwaitingConsent }

// A paste on a desktop with no clipboard to reach is typed, unless it is too
// long to type.
func TestLocalPasteWithoutClipboard(t *testing.T) {
	e := newEnv(t, envOpts{})
	e.disp.mu.Lock()
	e.disp.noClip = true
	e.disp.mu.Unlock()
	v := localStream(e, "")
	v.send(map[string]any{"t": "takeover"})
	if _, ok := v.next(3*time.Second, isType("takeover")); !ok {
		t.Fatal("no takeover")
	}
	v.send(map[string]any{"t": "paste", "text": "typed instead"})
	waitFor(t, "the text typed", func() bool { return e.disp.has("type typed instead") })
	v.send(map[string]any{"t": "paste", "text": strings.Repeat("x", maxPasteTyped+1)})
	if m, ok := v.next(3*time.Second, isType("error")); !ok || !strings.Contains(m.json()["error"].(string), "too long to type") {
		t.Errorf("a long paste with no clipboard: %v", m.json())
	}
}

func TestShutdownHandsBack(t *testing.T) {
	e := newEnv(t, envOpts{hollow: true})
	v := localStream(e, "")
	v.send(map[string]any{"t": "takeover"})
	if _, ok := v.next(3*time.Second, isType("takeover")); !ok {
		t.Fatal("no takeover")
	}
	tok := e.mint("tenet/d1", false, 0).Token
	w := e.dial("/v1/desks/tenet/d1/stream?t="+tok, nil)
	w.send(map[string]any{"t": "takeover"})
	if _, ok := w.next(3*time.Second, isType("takeover")); !ok {
		t.Fatal("no vm takeover")
	}
	if !local.PersonHasIt() || !e.hollow.isPaused() {
		t.Fatal("not held")
	}
	e.stop()
	select {
	case <-e.done:
		if e.err != nil {
			t.Errorf("Serve: %v", e.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the gateway did not stop with streams open")
	}
	if local.PersonHasIt() {
		t.Error("the local desk was left taken over")
	}
	if e.hollow.isPaused() {
		t.Error("the VM desk was left paused")
	}
}
