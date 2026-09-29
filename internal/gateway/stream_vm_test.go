package gateway

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

var errNoCapture = errors.New("screen recording is not allowed")

func vmStream(e *env, query string) *viewer {
	tok := e.mint("tenet/d1", false, 0).Token
	return e.dial("/v1/desks/tenet/d1/stream?t="+tok+query, nil)
}

func inputOf(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestVMStreamProxy(t *testing.T) {
	e := newEnv(t, envOpts{hollow: true})
	v := vmStream(e, "&fps=20&quality=60&max_w=800")

	m, ok := v.next(3*time.Second, isType("hello"))
	if !ok {
		t.Fatal("no hello")
	}
	h := m.json()
	// hollow's own fields, and the gateway's additions.
	if h["screen_w"] != 640.0 || h["frame_h"] != 400.0 || h["os"] != "linux" || h["desk"] != "tenet/d1" || h["input"] != true || h["held"] != false {
		t.Errorf("hello: %v", h)
	}
	f, ok := v.next(3*time.Second, isFrame)
	if !ok {
		t.Fatal("no frame")
	}
	if !bytes.Equal(f.data, e.hollow.jpeg) {
		t.Error("the frame was changed on its way")
	}
	if got := e.hollow.auth; len(got) != 1 || got[0] != "Bearer "+hostToken {
		t.Errorf("the host was dialled with %v, want its own token", got)
	}
	if got := e.hollow.dials; len(got) != 1 || got[0] != "api" {
		t.Errorf("reached the host by %v, want the API route", got)
	}

	// Hovering leaves the desk alone: nothing paused, nothing sent.
	v.send(map[string]any{"t": "move", "x": 5, "y": 5})
	if s, got := e.hollow.nextInput(300 * time.Millisecond); got {
		t.Fatalf("a hover reached the host: %s", s)
	}
	if len(e.hollow.pauseLog()) != 0 {
		t.Fatal("a hover paused the desk")
	}

	// The first click pauses the desk (once) and is forwarded.
	v.send(map[string]any{"t": "down", "b": 1, "x": 10, "y": 12})
	if m, ok := v.next(3*time.Second, isType("takeover")); !ok || m.json()["held"] != true {
		t.Fatalf("no takeover confirmation: %v", m.json())
	}
	s, got := e.hollow.nextInput(3 * time.Second)
	if !got {
		t.Fatal("the click never reached the host")
	}
	if in := inputOf(t, s); in["t"] != "down" || in["b"] != 1.0 || in["x"] != 10.0 || in["y"] != 12.0 {
		t.Errorf("host received %s", s)
	}
	v.send(map[string]any{"t": "key", "keys": "Return"})
	v.send(map[string]any{"t": "move", "x": 7, "y": 8})
	v.send(map[string]any{"t": "paste", "text": "clip"})
	for _, want := range []string{`"t":"key"`, `"t":"move"`, `"t":"paste"`} {
		s, got := e.hollow.nextInput(3 * time.Second)
		if !got || !strings.Contains(s, want) {
			t.Fatalf("host received %q, want %s", s, want)
		}
	}
	if got := e.hollow.pauseLog(); len(got) != 1 || !got[0] {
		t.Errorf("host pause log %v, want one pause", got)
	}
	// What the gateway sends on is a StreamInput and nothing else.
	v.send(map[string]any{"t": "type", "text": "x", "extra": "field"})
	if s, _ := e.hollow.nextInput(3 * time.Second); strings.Contains(s, "extra") {
		t.Errorf("an unknown field was passed to the host: %s", s)
	}
	// Unknown input is answered here, not sent on.
	v.send(map[string]any{"t": "explode"})
	if _, ok := v.next(3*time.Second, isType("error")); !ok {
		t.Error("no error for an unknown input")
	}
	if s, got := e.hollow.nextInput(200 * time.Millisecond); got {
		t.Errorf("an unknown input reached the host: %s", s)
	}

	// Hand back.
	v.send(map[string]any{"t": "handback"})
	if m, ok := v.next(3*time.Second, isType("takeover")); !ok || m.json()["held"] != false {
		t.Fatalf("no hand-back confirmation: %v", m.json())
	}
	if got := e.hollow.pauseLog(); len(got) != 2 || got[1] {
		t.Errorf("host pause log %v, want pause then resume", got)
	}

	// Vanishing while holding hands it back too.
	v.send(map[string]any{"t": "takeover"})
	if _, ok := v.next(3*time.Second, isType("takeover")); !ok {
		t.Fatal("no takeover")
	}
	v.c.CloseNow()
	waitFor(t, "the resume on disconnect", func() bool {
		l := e.hollow.pauseLog()
		return len(l) == 4 && !l[3]
	})
}

func TestVMStreamViewOnly(t *testing.T) {
	e := newEnv(t, envOpts{hollow: true})
	tok := e.mint("tenet/d1", true, 0).Token
	v := e.dial("/v1/desks/tenet/d1/stream?t="+tok+"&input=1", nil)
	m, ok := v.next(3*time.Second, isType("hello"))
	if !ok || m.json()["input"] != false {
		t.Fatalf("hello: %v", m.json())
	}
	v.send(map[string]any{"t": "down", "b": 1, "x": 1, "y": 1})
	v.send(map[string]any{"t": "key", "keys": "Return"})
	v.send(map[string]any{"t": "takeover"})
	if _, ok := v.next(3*time.Second, isType("takeover")); !ok {
		t.Error("no answer to takeover")
	}
	if s, got := e.hollow.nextInput(300 * time.Millisecond); got {
		t.Errorf("a view-only stream sent %s to the host", s)
	}
	if len(e.hollow.pauseLog()) != 0 {
		t.Error("a view-only stream paused the desk")
	}
}

// hollow refuses its API stream while a person has the desk paused. A viewer
// must still be able to watch, so the gateway uses a view session then.
func TestVMStreamWhilePaused(t *testing.T) {
	e := newEnv(t, envOpts{hollow: true})
	e.hollow.setPaused(true) // somebody in hollow's own viewer has it
	v := vmStream(e, "")
	if _, ok := v.next(3*time.Second, isType("hello")); !ok {
		t.Fatal("no hello through the view session")
	}
	if _, ok := v.next(3*time.Second, isFrame); !ok {
		t.Fatal("no frame through the view session")
	}
	e.hollow.mu.Lock()
	dials, origins := append([]string(nil), e.hollow.dials...), append([]string(nil), e.hollow.origins...)
	e.hollow.mu.Unlock()
	if len(dials) != 1 || dials[0] != "view" {
		t.Fatalf("dials %v, want the view route after the API said 423", dials)
	}
	if len(origins) != 1 || origins[0] != e.hollow.srv.URL {
		t.Errorf("the view route saw Origin %v, want the host's own %s", origins, e.hollow.srv.URL)
	}

	// The desk was already paused by someone else: taking it over and handing
	// it back must leave their hold as it was.
	v.send(map[string]any{"t": "takeover"})
	if _, ok := v.next(3*time.Second, isType("takeover")); !ok {
		t.Fatal("no takeover")
	}
	v.send(map[string]any{"t": "handback"})
	if _, ok := v.next(3*time.Second, isType("takeover")); !ok {
		t.Fatal("no handback")
	}
	time.Sleep(100 * time.Millisecond)
	if !e.hollow.isPaused() {
		t.Error("handing back undid somebody else's pause")
	}
	// The session is reused for the next viewer.
	v2 := vmStream(e, "")
	if _, ok := v2.next(3*time.Second, isType("hello")); !ok {
		t.Fatal("no hello for the second viewer")
	}
}

func TestVMStreamDeskGone(t *testing.T) {
	e := newEnv(t, envOpts{hollow: true})
	tok := e.mint("tenet/d1", false, 0).Token
	// A desk that is not there: a status a page can read, not a socket that says nothing.
	if st, _ := e.dialErr("/v1/desks/tenet/nope/stream?t="+tok, nil); st != 403 {
		t.Errorf("token for another desk: %d", st)
	}
	master := map[string][]string{"Authorization": {"Bearer " + e.token}}
	if st, _ := e.dialErr("/v1/desks/tenet/nope/stream", master); st != 404 {
		t.Errorf("stream of a desk that does not exist: %d, want 404", st)
	}
	if res := e.do("GET", "/v1/desks/tenet/nope/stream", e.token, nil); res.StatusCode != 404 {
		t.Errorf("diagnostic GET for a missing desk: %d, want 404", res.StatusCode)
	}
}

func TestVMStreamEnds(t *testing.T) {
	e := newEnv(t, envOpts{hollow: true})
	v := vmStream(e, "")
	if _, ok := v.next(3*time.Second, isFrame); !ok {
		t.Fatal("no frame")
	}
	close(e.hollow.closeAll) // the desk's stream ends
	for {
		if _, err := v.read(5 * time.Second); err != nil {
			return // the viewer is told by the socket closing, and reconnects
		}
	}
}
