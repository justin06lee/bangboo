package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/justin06lee/hollow/api"
	"github.com/justin06lee/hollow/client"
)

// A VM desk's stream is hollow's own, passed through: the host already
// captures, detects change and encodes, so the gateway dials it and pipes
// both ways, adding to the hello and keeping the newest frame when the viewer
// is slower than the desk.

// vmPort is a hollow desk taking a viewer's input: through its stream, which
// is how the guest is driven, and Pause for the take-over.
type vmPort struct {
	c  *client.Client
	id string
	up *websocket.Conn
}

func (v *vmPort) take(ctx context.Context) (bool, error) {
	d, err := v.c.Desk(ctx, v.id)
	if err != nil {
		return false, err
	}
	// A desk somebody else already took (a person in hollow's own viewer) is
	// theirs to hand back, not ours.
	foreign := d.Paused
	_, err = v.c.Pause(ctx, v.id, true)
	return foreign, err
}

func (v *vmPort) give() {
	// Not the stream's context: this runs as it ends.
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_, _ = v.c.Pause(ctx, v.id, false)
}

func (v *vmPort) touch() {}

func (v *vmPort) apply(ctx context.Context, in api.StreamInput, _ func(string)) error {
	// Re-encoded rather than passed on as received: the host hears only what
	// a StreamInput says.
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return v.up.Write(ctx, websocket.MessageText, b)
}

func wsBase(base string) string {
	switch {
	case strings.HasPrefix(base, "https://"):
		return "wss://" + strings.TrimPrefix(base, "https://")
	case strings.HasPrefix(base, "http://"):
		return "ws://" + strings.TrimPrefix(base, "http://")
	}
	return "ws://" + base
}

func (s *Server) prepVM(ctx context.Context, host, id string, sp streamParams, upgrade bool) (*streamer, error) {
	c, err := s.reg.Client(host)
	if err != nil {
		return nil, errStatus(http.StatusNotFound, "%v", err)
	}
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	d, err := c.Desk(dctx, id)
	if err != nil {
		return nil, errStatus(statusOf(err), "%s/%s: %v", host, id, err)
	}
	if d.State != api.DeskReady {
		return nil, errStatus(http.StatusConflict, "desk %s/%s is %s", host, d.ID, d.State)
	}
	if !upgrade {
		return &streamer{}, nil
	}
	up, via, err := s.dialUpstream(dctx, c, host, d.ID, sp)
	if err != nil {
		return nil, err
	}
	s.logf("%s/%s: streaming through %s", host, d.ID, via)
	up.SetReadLimit(64 << 20) // a frame is a whole JPEG of the screen
	vp := &vmPort{c: c, id: d.ID, up: up}
	handle := host + "/" + d.ID
	return &streamer{
		handle:  handle,
		port:    vp,
		cleanup: func() { up.CloseNow() },
		produce: func(ctx context.Context, k *sink, ss *streamSession) string {
			return produceVM(ctx, k, ss, up, d)
		},
	}, nil
}

// dialUpstream opens the host's stream for a desk. The way in is the API
// route with the host's token, which is a WebSocket the host proxies; but the
// host refuses it (423) while a person has the desk paused, since to the API
// a paused desk is one agents keep off. A viewer must still be able to watch,
// so then the way in is the one hollow's own viewer uses: a view session,
// which is a cookie the gateway earns with the same token.
func (s *Server) dialUpstream(ctx context.Context, c *client.Client, host, id string, sp streamParams) (*websocket.Conn, string, error) {
	base, err := c.Base(ctx)
	if err != nil {
		return nil, "", errStatus(http.StatusBadGateway, "%s: %v", host, err)
	}
	q := url.Values{"fps": {strconv.Itoa(sp.fps)}, "quality": {strconv.Itoa(sp.quality)}}
	if sp.maxW > 0 {
		q.Set("max_w", strconv.Itoa(sp.maxW))
	}
	if sp.viewOnly {
		q.Set("input", "0")
	}
	u := wsBase(base) + "/v1/desks/" + url.PathEscape(id) + "/stream?" + q.Encode()
	conn, resp, err := websocket.Dial(ctx, u, &websocket.DialOptions{
		HTTPClient: c.HTTP,
		HTTPHeader: http.Header{"Authorization": {"Bearer " + c.Token}, "User-Agent": {client.UserAgent}},
	})
	if err == nil {
		return conn, "the host's stream", nil
	}
	if resp == nil {
		return nil, "", errStatus(http.StatusBadGateway, "%s: %v", host, err)
	}
	switch resp.StatusCode {
	case http.StatusLocked, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented, http.StatusUpgradeRequired, http.StatusBadRequest:
		conn, verr := s.dialViaView(ctx, c, host, id, q.Encode())
		if verr == nil {
			return conn, "a view session on the host", nil
		}
		return nil, "", errStatus(http.StatusBadGateway, "%s: the stream answered %d (%v) and a view session did not open either: %v", host, resp.StatusCode, err, verr)
	}
	return nil, "", errStatus(http.StatusBadGateway, "%s: %v", host, err)
}

// viewSessions are the cookies earned from each host's viewer, kept for as
// long as they work (twelve hours, on hollow's side).
type viewSessions struct {
	mu sync.Mutex
	m  map[string]*viewSession
}

type viewSession struct {
	jar  http.CookieJar
	base string
	rt   http.RoundTripper
}

// transportOf is what carries a host's requests: the registry's, so a
// program with a network of its own reaches its hosts through it.
func transportOf(c *client.Client) http.RoundTripper {
	if c.HTTP != nil && c.HTTP.Transport != nil {
		return c.HTTP.Transport
	}
	return http.DefaultTransport
}

func newViewSessions() *viewSessions { return &viewSessions{m: map[string]*viewSession{}} }

func (v *viewSessions) get(ctx context.Context, c *client.Client, host string, fresh bool) (*viewSession, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if vs, ok := v.m[host]; ok && !fresh {
		return vs, nil
	}
	// A link that opens once, for a session that lasts: the link goes in a
	// cookie jar that keeps what opening it sets.
	link, err := c.ViewURL(ctx, "")
	if err != nil {
		return nil, err
	}
	base, err := c.Base(ctx)
	if err != nil {
		return nil, err
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	hc := &http.Client{Jar: jar, Timeout: 15 * time.Second, Transport: transportOf(c)}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the host's viewer answered %d to its own link", resp.StatusCode)
	}
	vs := &viewSession{jar: jar, base: base, rt: transportOf(c)}
	v.m[host] = vs
	return vs, nil
}

func (s *Server) dialViaView(ctx context.Context, c *client.Client, host, id, query string) (*websocket.Conn, error) {
	for attempt := 0; ; attempt++ {
		vs, err := s.views.get(ctx, c, host, attempt > 0)
		if err != nil {
			return nil, err
		}
		conn, resp, err := websocket.Dial(ctx, wsBase(vs.base)+"/view/api/desks/"+url.PathEscape(id)+"/stream?"+query, &websocket.DialOptions{
			HTTPClient: &http.Client{Jar: vs.jar, Transport: vs.rt},
			// The viewer serves its own pages only: the stream wants the
			// host's origin, as a browser on its page would send.
			HTTPHeader: http.Header{"Origin": {vs.base}},
		})
		if err == nil {
			return conn, nil
		}
		if resp != nil && resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			continue // the session ended; earn another
		}
		return nil, err
	}
}

// frameSlot holds the newest frame not yet sent. A frame that arrives while
// another still waits replaces it: a viewer on a slow link falls behind by
// nothing.
type frameSlot struct {
	mu   sync.Mutex
	b    []byte
	wake chan struct{}
}

func newFrameSlot() *frameSlot { return &frameSlot{wake: make(chan struct{}, 1)} }

func (f *frameSlot) put(b []byte) {
	f.mu.Lock()
	f.b = b
	f.mu.Unlock()
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

func (f *frameSlot) take() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	b := f.b
	f.b = nil
	return b
}

func produceVM(ctx context.Context, k *sink, ss *streamSession, up *websocket.Conn, d api.Desk) string {
	slot := newFrameSlot()
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		for {
			select {
			case <-ctx.Done():
				return
			case <-slot.wake:
			}
			if b := slot.take(); b != nil {
				if k.write(websocket.MessageBinary, b) != nil {
					return
				}
			}
		}
	}()
	defer func() { <-sent }()

	for {
		typ, data, err := up.Read(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return ""
			}
			return "the desk's stream ended"
		}
		if typ == websocket.MessageBinary {
			slot.put(data)
			continue
		}
		var probe struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(data, &probe) == nil && probe.Type == "hello" {
			var h api.StreamHello
			if json.Unmarshal(data, &h) == nil {
				slot.take() // a picture at the old size is no use now
				out := hello{StreamHello: h, OS: d.OS, Desk: ss.handle, Input: !ss.sp.viewOnly, Held: ss.isHeld()}
				if k.json(out) != nil {
					return ""
				}
				continue
			}
		}
		if k.write(websocket.MessageText, data) != nil {
			return ""
		}
	}
}
