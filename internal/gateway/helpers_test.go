package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/justin06lee/bangboo/internal/hosts"
	"github.com/justin06lee/bangboo/internal/local"
	"github.com/justin06lee/hollow/api"
)

// ---- a display that draws a pattern and remembers what was done to it ------

type fakeDisplay struct {
	mu    sync.Mutex
	w, h  int
	frame int
	calls []string
	clip  string
	fail  error
	// waiting is a question on the person's screen (Wayland's portal);
	// noClip is a desktop whose clipboard can't be reached.
	waiting error
	noClip  bool
}

func (f *fakeDisplay) Waiting() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.waiting
}

func newFakeDisplay(w, h int) *fakeDisplay { return &fakeDisplay{w: w, h: h} }

func (f *fakeDisplay) record(format string, a ...any) {
	f.mu.Lock()
	f.calls = append(f.calls, fmt.Sprintf(format, a...))
	f.mu.Unlock()
}

func (f *fakeDisplay) log() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeDisplay) has(prefix string) bool {
	for _, c := range f.log() {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

// bump changes what is on the screen.
func (f *fakeDisplay) bump() {
	f.mu.Lock()
	f.frame++
	f.mu.Unlock()
}

func (f *fakeDisplay) resize(w, h int) {
	f.mu.Lock()
	f.w, f.h = w, h
	f.mu.Unlock()
}

func (f *fakeDisplay) Size() (int, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.w, f.h, nil
}

func (f *fakeDisplay) Capture(bool) (*image.RGBA, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return nil, f.fail
	}
	img := image.NewRGBA(image.Rect(0, 0, f.w, f.h))
	for y := 0; y < f.h; y++ {
		for x := 0; x < f.w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8((x + f.frame*40) % 256), G: uint8((y * 3) % 256), B: uint8(f.frame * 60 % 256), A: 255})
		}
	}
	return img, nil
}

func (f *fakeDisplay) Pointer() (int, int, error) { return 0, 0, nil }
func (f *fakeDisplay) MoveTo(x, y int) error      { f.record("moveto %d,%d", x, y); return nil }
func (f *fakeDisplay) Button(b local.Button, down bool) error {
	f.record("button %d %v", b, down)
	return nil
}
func (f *fakeDisplay) Scroll(dx, dy int) error    { f.record("scroll %d,%d", dx, dy); return nil }
func (f *fakeDisplay) KeyDown(chord string) error { f.record("keydown %s", chord); return nil }
func (f *fakeDisplay) KeyUp(chord string) error   { f.record("keyup %s", chord); return nil }
func (f *fakeDisplay) Type(text string) error     { f.record("type %s", text); return nil }
func (f *fakeDisplay) Windows() ([]api.Window, error) {
	return nil, nil
}
func (f *fakeDisplay) WindowAction(string, string) error { return nil }
func (f *fakeDisplay) Clipboard() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.clip, nil
}
func (f *fakeDisplay) SetClipboard(text string) error {
	f.mu.Lock()
	if f.noClip {
		f.mu.Unlock()
		return fmt.Errorf("%w: install wl-clipboard", local.ErrNoClipboard)
	}
	f.clip = text
	f.mu.Unlock()
	f.record("clipboard %d", len(text))
	return nil
}

// ---- a hollow host ---------------------------------------------------------

const hostToken = "host-secret"

type fakeHollow struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	paused   bool
	pauses   []bool        // every pause request, in order
	dials    []string      // how each stream was reached: "api" or "view"
	origins  []string      // the Origin header of view-route dials
	auth     []string      // the Authorization header of api-route dials
	inputs   chan string   // what streams received, as JSON
	jpeg     []byte        // the frame it sends
	closeAll chan struct{} // ends every stream
	conns    []*websocket.Conn
}

func testJPEG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = byte(i)
	}
	var b bytes.Buffer
	_ = jpeg.Encode(&b, img, nil)
	return b.Bytes()
}

func newFakeHollow(t *testing.T) *fakeHollow {
	f := &fakeHollow{t: t, inputs: make(chan string, 64), jpeg: testJPEG(64, 40), closeAll: make(chan struct{})}
	mux := http.NewServeMux()
	desk := func() api.Desk {
		f.mu.Lock()
		defer f.mu.Unlock()
		return api.Desk{ID: "d1", Name: "one", OS: "linux", State: api.DeskReady, Width: 640, Height: 400, Paused: f.paused}
	}
	match := func(w http.ResponseWriter, r *http.Request) bool {
		if id := r.PathValue("id"); id != "d1" && id != "one" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(api.Error{Error: fmt.Sprintf("no desk %q", id)})
			return false
		}
		return true
	}
	writeJSON := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("GET /v1/desks", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, []api.Desk{desk()}) })
	mux.HandleFunc("GET /v1/desks/{id}", func(w http.ResponseWriter, r *http.Request) {
		if match(w, r) {
			writeJSON(w, desk())
		}
	})
	mux.HandleFunc("POST /v1/desks/{id}/pause", func(w http.ResponseWriter, r *http.Request) {
		if !match(w, r) {
			return
		}
		var p api.Pause
		_ = json.NewDecoder(r.Body).Decode(&p)
		f.mu.Lock()
		f.paused = p.Paused
		f.pauses = append(f.pauses, p.Paused)
		f.mu.Unlock()
		writeJSON(w, desk())
	})
	mux.HandleFunc("GET /v1/desks/{id}/stream", func(w http.ResponseWriter, r *http.Request) {
		if !match(w, r) {
			return
		}
		f.mu.Lock()
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		paused := f.paused
		f.mu.Unlock()
		if paused {
			// hollow: to the API a paused desk is one agents keep off.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusLocked)
			_ = json.NewEncoder(w).Encode(api.Error{Error: "a person has taken this desk over"})
			return
		}
		f.mu.Lock()
		f.dials = append(f.dials, "api")
		f.mu.Unlock()
		f.serveStream(w, r)
	})
	mux.HandleFunc("POST /v1/view", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, api.ViewLink{Path: "/view/?t=onetime", Expires: time.Now().Add(time.Minute)})
	})
	mux.HandleFunc("GET /view/{$}", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("t") == "onetime" {
			http.SetCookie(w, &http.Cookie{Name: "hollow_view", Value: "sess", Path: "/view/"})
			http.Redirect(w, r, "/view/", http.StatusSeeOther)
			return
		}
		_, _ = io.WriteString(w, "viewer")
	})
	mux.HandleFunc("GET /view/api/desks/{id}/stream", func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("hollow_view"); err != nil || c.Value != "sess" {
			http.Error(w, "needs a fresh link", http.StatusUnauthorized)
			return
		}
		if o := r.Header.Get("Origin"); o != "http://"+r.Host {
			http.Error(w, "the stream is only for this host's own pages", http.StatusForbidden)
			return
		}
		f.mu.Lock()
		f.dials = append(f.dials, "view")
		f.origins = append(f.origins, r.Header.Get("Origin"))
		f.mu.Unlock()
		f.serveStream(w, r)
	})
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/") && r.Header.Get("Authorization") != "Bearer "+hostToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeHollow) serveStream(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx := r.Context()
	_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"hello","screen_w":640,"screen_h":400,"frame_w":640,"frame_h":400}`))
	_ = c.Write(ctx, websocket.MessageBinary, f.jpeg)
	go func() {
		select {
		case <-f.closeAll:
			c.Close(websocket.StatusNormalClosure, "")
		case <-ctx.Done():
		}
	}()
	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		select {
		case f.inputs <- string(data):
		default:
		}
	}
}

func (f *fakeHollow) pauseLog() []bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]bool(nil), f.pauses...)
}

func (f *fakeHollow) isPaused() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.paused
}

func (f *fakeHollow) setPaused(p bool) {
	f.mu.Lock()
	f.paused = p
	f.mu.Unlock()
}

func (f *fakeHollow) nextInput(timeout time.Duration) (string, bool) {
	select {
	case s := <-f.inputs:
		return s, true
	case <-time.After(timeout):
		return "", false
	}
}

// ---- a gateway to test -----------------------------------------------------

type env struct {
	t      *testing.T
	srv    *Server
	base   string // http://127.0.0.1:port
	token  string
	disp   *fakeDisplay
	hollow *fakeHollow
	stop   context.CancelFunc
	done   chan struct{}
	err    error
}

type envOpts struct {
	hollow     bool
	origins    []string
	newSession func() Caller
	noLocal    bool
}

func newEnv(t *testing.T, o envOpts) *env {
	t.Helper()
	home := t.TempDir()
	t.Setenv("BANGBOO_HOME", home)
	e := &env{t: t, disp: newFakeDisplay(64, 40)}
	if o.hollow {
		e.hollow = newFakeHollow(t)
		hj, _ := json.Marshal(map[string]any{"hosts": []hosts.Host{{Name: "tenet", URLs: []string{e.hollow.srv.URL}, Token: hostToken}}})
		if err := os.WriteFile(filepath.Join(home, "hosts.json"), hj, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	reg, err := hosts.Load()
	if err != nil {
		t.Fatal(err)
	}
	e.token, err = LoadToken()
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Registry: reg, Token: e.token, AllowOrigins: o.origins, NewSession: o.newSession}
	if o.noLocal {
		cfg.OpenLocal = func() (*local.Desk, error) { return nil, fmt.Errorf("no display here") }
	} else {
		cfg.OpenLocal = func() (*local.Desk, error) { return local.With(e.disp, local.Person), nil }
	}
	e.srv, err = New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	e.base = "http://" + ln.Addr().String()
	var ctx context.Context
	ctx, e.stop = context.WithCancel(context.Background())
	e.done = make(chan struct{})
	go func() { e.err = e.srv.Serve(ctx, ln); close(e.done) }()
	t.Cleanup(func() {
		e.stop()
		select {
		case <-e.done:
		case <-time.After(10 * time.Second):
			t.Error("the gateway did not stop")
		}
	})
	return e
}

func (e *env) host() string { return strings.TrimPrefix(e.base, "http://") }
func (e *env) ws(path string) string {
	return "ws://" + e.host() + path
}

// do makes a request; auth is a Bearer token, or "" for none.
func (e *env) do(method, path, auth string, body any, hdr ...string) *http.Response {
	e.t.Helper()
	var rdr io.Reader
	if body != nil {
		switch b := body.(type) {
		case string:
			rdr = strings.NewReader(b)
		default:
			j, _ := json.Marshal(b)
			rdr = bytes.NewReader(j)
		}
	}
	req, err := http.NewRequest(method, e.base+path, rdr)
	if err != nil {
		e.t.Fatal(err)
	}
	if auth != "" {
		req.Header.Set("Authorization", "Bearer "+auth)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		if hdr[i] == "Host" {
			req.Host = hdr[i+1]
			continue
		}
		req.Header.Set(hdr[i], hdr[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { res.Body.Close() })
	return res
}

func readJSON(t *testing.T, res *http.Response, v any) {
	t.Helper()
	if err := json.NewDecoder(res.Body).Decode(v); err != nil {
		t.Fatal(err)
	}
}

type minted struct {
	URL     string `json:"url"`
	Token   string `json:"token"`
	Expires string `json:"expires"`
	Desk    string `json:"desk"`
	TTL     int    `json:"ttl_s"`
}

func (e *env) mint(desk string, viewOnly bool, ttl int) minted {
	e.t.Helper()
	body := map[string]any{"desk": desk, "view_only": viewOnly}
	if ttl > 0 {
		body["ttl_s"] = ttl
	}
	res := e.do("POST", "/v1/embed", e.token, body)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		e.t.Fatalf("mint %s: %d %s", desk, res.StatusCode, b)
	}
	var m minted
	readJSON(e.t, res, &m)
	return m
}

// ---- a websocket viewer ----------------------------------------------------

type message struct {
	typ  websocket.MessageType
	data []byte
}

func (m message) json() map[string]any {
	var v map[string]any
	_ = json.Unmarshal(m.data, &v)
	return v
}

// A viewer reads in one goroutine and hands messages on, because a Read
// whose context times out closes the connection: a test that waits to see
// whether something arrives must not do that to the socket.
type viewer struct {
	t    *testing.T
	c    *websocket.Conn
	in   chan message
	err  error
	done chan struct{}
}

func newViewer(t *testing.T, c *websocket.Conn) *viewer {
	v := &viewer{t: t, c: c, in: make(chan message, 4096), done: make(chan struct{})}
	go func() {
		defer close(v.done)
		for {
			typ, data, err := c.Read(context.Background())
			if err != nil {
				v.err = err
				return
			}
			v.in <- message{typ, data}
		}
	}()
	return v
}

func (e *env) dial(path string, hdr http.Header) *viewer {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, res, err := websocket.Dial(ctx, e.ws(path), &websocket.DialOptions{HTTPHeader: hdr})
	if err != nil {
		st := 0
		if res != nil {
			st = res.StatusCode
		}
		e.t.Fatalf("dial %s: %v (status %d)", path, err, st)
	}
	c.SetReadLimit(32 << 20)
	e.t.Cleanup(func() { c.CloseNow() })
	return newViewer(e.t, c)
}

func (e *env) dialErr(path string, hdr http.Header) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, res, err := websocket.Dial(ctx, e.ws(path), &websocket.DialOptions{HTTPHeader: hdr})
	if err == nil {
		c.CloseNow()
		return 101, nil
	}
	if res != nil {
		return res.StatusCode, err
	}
	return 0, err
}

// read is the next message, or an error: the socket's own once it has closed,
// or a timeout.
func (v *viewer) read(timeout time.Duration) (message, error) {
	select {
	case m := <-v.in:
		return m, nil
	default:
	}
	select {
	case m := <-v.in:
		return m, nil
	case <-v.done:
		select {
		case m := <-v.in:
			return m, nil
		default:
		}
		return message{}, v.err
	case <-time.After(timeout):
		return message{}, errTimeout
	}
}

var errTimeout = errors.New("timed out")

// next reads until a message satisfies want; other messages are dropped.
func (v *viewer) next(timeout time.Duration, want func(message) bool) (message, bool) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		m, err := v.read(time.Until(deadline))
		if err != nil {
			return message{}, false
		}
		if want(m) {
			return m, true
		}
	}
	return message{}, false
}

func isType(typ string) func(message) bool {
	return func(m message) bool { return m.typ == websocket.MessageText && m.json()["type"] == typ }
}

func isFrame(m message) bool { return m.typ == websocket.MessageBinary }

func (v *viewer) send(m map[string]any) {
	v.t.Helper()
	b, _ := json.Marshal(m)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := v.c.Write(ctx, websocket.MessageText, b); err != nil {
		v.t.Fatal(err)
	}
}

// quiet is true if nothing that satisfies want arrives for d.
func (v *viewer) quiet(d time.Duration, want func(message) bool) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		m, err := v.read(time.Until(deadline))
		if err != nil {
			return true
		}
		if want(m) {
			return false
		}
	}
	return true
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
