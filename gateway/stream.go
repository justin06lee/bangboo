package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/justin06lee/bangboo/local"
	"github.com/justin06lee/hollow/api"
)

// The live stream is hollow's, so that a page written for one desk works on
// any: the desk sends a JSON hello whenever its geometry changes, then the
// screen as binary JPEG messages, only when it changed (and every few
// seconds regardless, so a viewer that missed one is never wrong for long);
// the viewer sends JSON api.StreamInput for the pointer and keyboard.
//
// The gateway adds to it, in ways a viewer that does not know them can
// ignore: the hello says which OS the desk runs (the viewer needs it to
// decide what the Command key means), whether this view may send input, and
// whether it holds the desk; and a viewer may send {"t":"takeover"} and
// {"t":"handback"}, which the gateway answers with {"type":"takeover",
// "held":bool}.

const (
	defaultFPS     = 12
	maxFPS         = 30
	defaultQuality = 70
	// An unchanged screen is sent again this often anyway.
	streamRefresh = 5 * time.Second
	// Pasted text longer than this is put on the clipboard and left there:
	// typing it would take longer than anyone would wait.
	maxPasteTyped = 2000
	// A person's hold on the local desk lapses a minute after the last claim;
	// while they are using it, it is renewed this often.
	claimEvery = 3 * time.Second
	// The close code for a stream that outlived its embed token.
	closeExpired = 4001
)

type streamParams struct {
	fps, quality, maxW int
	viewOnly           bool
}

// hello is hollow's StreamHello plus what the gateway knows that hollow does
// not.
type hello struct {
	api.StreamHello
	OS    string `json:"os,omitempty"`
	Desk  string `json:"desk"`
	Input bool   `json:"input"`
	Held  bool   `json:"held"`
}

// sink is the client's end of a stream, safe to write from several places.
type sink struct {
	c   *websocket.Conn
	ctx context.Context
	mu  sync.Mutex
}

func (k *sink) write(typ websocket.MessageType, data []byte) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	// A viewer that stops reading is dropped rather than waited on.
	ctx, cancel := context.WithTimeout(k.ctx, 15*time.Second)
	defer cancel()
	return k.c.Write(ctx, typ, data)
}

func (k *sink) json(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return k.write(websocket.MessageText, b)
}

func (k *sink) failed(msg string) { _ = k.json(map[string]any{"type": "error", "error": msg}) }
func (k *sink) notice(msg string) { _ = k.json(map[string]any{"type": "notice", "message": msg}) }

// port is a desk as a stream sees it: the parts that differ between a VM on
// a hollow host and the machine itself.
type port interface {
	// take and give are a person taking the desk from agents, and handing it
	// back. foreign says it was already taken by someone else, whose hold
	// is then not ours to undo.
	take(ctx context.Context) (foreign bool, err error)
	give()
	// touch is called on every input while held.
	touch()
	// apply does what one input asks.
	apply(ctx context.Context, in api.StreamInput, notify func(string)) error
}

// A streamer is a desk ready to be streamed: what to run once the client is
// connected, and what to free if it never is.
type streamer struct {
	handle  string
	port    port
	produce func(ctx context.Context, k *sink, ss *streamSession) (closeReason string)
	cleanup func()
}

// holds counts the streams that hold each desk, so that two views of one
// desk take it over once and hand it back when the last lets go.
type holds struct {
	mu sync.Mutex
	m  map[string]*holdEntry
}

type holdEntry struct {
	n       int
	foreign bool
}

func newHolds() *holds { return &holds{m: map[string]*holdEntry{}} }

func (h *holds) acquire(key string, take func() (bool, error), give func()) (release func(), err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.m[key]
	if e == nil {
		foreign, err := take()
		if err != nil {
			return nil, err
		}
		e = &holdEntry{foreign: foreign}
		h.m[key] = e
	}
	e.n++
	var once sync.Once
	return func() {
		once.Do(func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			e.n--
			if e.n == 0 {
				delete(h.m, key)
				if !e.foreign {
					give()
				}
			}
		})
	}, nil
}

// streamSession is one connected viewer: what it may do, and whether it has
// the desk.
type streamSession struct {
	s      *Server
	k      *sink
	sp     streamParams
	handle string
	p      port
	// forwarded is a stream another gateway opened for its own viewer: it
	// passes on the pointer only while its viewer holds the desk, so every
	// move it sends is meant.
	forwarded bool

	mu      sync.Mutex
	release func()
}

func (ss *streamSession) isHeld() bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.release != nil
}

func (ss *streamSession) takeOver(ctx context.Context) error {
	if ss.sp.viewOnly {
		return errors.New("this view is view-only")
	}
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.release != nil {
		return nil
	}
	tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	rel, err := ss.s.holds.acquire(ss.handle, func() (bool, error) { return ss.p.take(tctx) }, ss.p.give)
	if err != nil {
		return err
	}
	ss.release = rel
	ss.s.logf("%s: taken over from a stream", ss.handle)
	// A forwarded stream's gateway tells its own viewers; said here too, they
	// would hear it twice.
	if !ss.forwarded {
		_ = ss.k.json(map[string]any{"type": "takeover", "held": true})
	}
	return nil
}

// handBack lets go of the desk; quiet when the stream is ending anyway.
func (ss *streamSession) handBack(tell bool) {
	ss.mu.Lock()
	rel := ss.release
	ss.release = nil
	ss.mu.Unlock()
	if rel == nil {
		return
	}
	rel()
	ss.s.logf("%s: handed back", ss.handle)
	if tell && !ss.forwarded {
		_ = ss.k.json(map[string]any{"type": "takeover", "held": false})
	}
}

// onMessage is one thing the viewer sent.
func (ss *streamSession) onMessage(ctx context.Context, data []byte) {
	var in api.StreamInput
	if json.Unmarshal(data, &in) != nil {
		return
	}
	switch in.T {
	case "takeover":
		if err := ss.takeOver(ctx); err != nil {
			_ = ss.k.json(map[string]any{"type": "takeover", "held": false, "error": err.Error()})
		}
		return
	case "handback":
		ss.handBack(true)
		return
	case "move", "down", "up", "wheel", "key", "type", "paste":
	default:
		ss.k.failed("unknown input " + strings.ToValidUTF8(in.T, ""))
		return
	}
	if ss.sp.viewOnly {
		return
	}
	// Hovering is not using: the pointer of a desk somebody may be using, or
	// the machine's own, does not follow a mouse that has not taken it.
	if in.T == "move" && !ss.isHeld() && !ss.forwarded {
		return
	}
	if err := ss.takeOver(ctx); err != nil {
		_ = ss.k.json(map[string]any{"type": "takeover", "held": false, "error": err.Error()})
		return
	}
	ss.p.touch()
	if err := ss.p.apply(ctx, in, ss.k.notice); err != nil {
		ss.k.failed(err.Error())
	}
}

func isUpgrade(r *http.Request) bool {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return false
	}
	for _, v := range r.Header.Values("Connection") {
		for _, f := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(f), "upgrade") {
				return true
			}
		}
	}
	return false
}

// handleStream is GET /v1/desks/{handle}/stream. Everything that can be
// refused is refused before the upgrade, as a status a page can read; and a
// plain GET, which is how a page finds out why its socket would not open,
// runs those same checks and answers 426 when all is well.
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request, p principal, host, id string) {
	q := r.URL.Query()
	sp := streamParams{
		fps:      queryInt(r, "fps", defaultFPS, 1, maxFPS),
		quality:  queryInt(r, "quality", defaultQuality, 10, 95),
		maxW:     queryInt(r, "max_w", 0, 0, 7680),
		viewOnly: q.Get("input") == "0" || (!p.master && p.emb.viewOnly),
	}
	upgrade := isUpgrade(r)

	var (
		st  *streamer
		err error
	)
	if host == local.Host {
		st, err = s.prepLocal(sp, upgrade)
	} else {
		st, err = s.prepVM(r.Context(), host, id, sp, upgrade)
	}
	if err != nil {
		writeErr(w, statusOf(err), err.Error())
		return
	}
	if !upgrade {
		writeErr(w, http.StatusUpgradeRequired, "this is a WebSocket: connect with ws:// or wss://")
		return
	}
	var deadline time.Time
	if !p.master {
		deadline = p.emb.expires
	}
	s.pump(w, r, st, sp, deadline, false)
}

// pump runs a prepared stream to its end: it upgrades, sends the screen,
// applies what the viewer sends, and hands back what the viewer took. A
// stream with a deadline closes when it passes, saying why.
func (s *Server) pump(w http.ResponseWriter, r *http.Request, st *streamer, sp streamParams, deadline time.Time, forwarded bool) {
	defer st.cleanup()

	// The origin was checked with everything else, before any route.
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(1 << 20)

	s.streams.Add(1)
	defer s.streams.Done()
	// ctx is the stream's life, and what its writes wait on: it ends when
	// either side goes. run is what produces frames: it ends with ctx, or
	// with the token, and the close that follows still finds the socket open
	// to say why.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	run := ctx
	if !deadline.IsZero() {
		var stop context.CancelFunc
		run, stop = context.WithDeadline(ctx, deadline)
		defer stop()
	}

	k := &sink{c: c, ctx: ctx}
	ss := &streamSession{s: s, k: k, sp: sp, handle: st.handle, p: st.port, forwarded: forwarded}
	// Whatever the reason the stream ends, a desk a person held is handed back.
	defer ss.handBack(false)

	s.logf("%s: stream opened (fps %d, view-only %v)", st.handle, sp.fps, sp.viewOnly)
	go func() {
		defer cancel()
		for {
			typ, data, err := c.Read(ctx)
			if err != nil {
				return
			}
			// Nothing a viewer does counts once its token has run out.
			if typ == websocket.MessageText && run.Err() == nil {
				ss.onMessage(ctx, data)
			}
		}
	}()

	reason := st.produce(run, k, ss)
	switch {
	case errors.Is(run.Err(), context.DeadlineExceeded):
		c.Close(closeExpired, "the embed token expired")
	case reason != "":
		c.Close(websocket.StatusGoingAway, reason)
	default:
		c.Close(websocket.StatusNormalClosure, "")
	}
	s.logf("%s: stream closed", st.handle)
}
