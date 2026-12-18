// Package tools is what an agent can do with a desk, as a list of tools.
//
// The same tools are served two ways: over MCP, for harnesses that speak it,
// and on the command line (bangboo call), for anything that can run a
// program. Each tool takes JSON arguments and returns text and images, which
// is the shape both want.
package tools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/justin06lee/bangboo/internal/desk"
	"github.com/justin06lee/bangboo/internal/hosts"
	"github.com/justin06lee/bangboo/internal/local"
	"github.com/justin06lee/hollow/client"
)

// Content is one piece of a tool's answer.
type Content struct {
	Type     string `json:"type"` // text or image
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"` // base64
	MIMEType string `json:"mimeType,omitempty"`
}

// Result is a tool's whole answer.
type Result struct {
	Content []Content `json:"content"`
	IsError bool      `json:"isError,omitempty"`
}

func text(format string, a ...any) Content {
	return Content{Type: "text", Text: fmt.Sprintf(format, a...)}
}

func image(data []byte, mime string) Content {
	if mime == "" {
		mime = "image/png"
	}
	return Content{Type: "image", Data: base64.StdEncoding.EncodeToString(data), MIMEType: mime}
}

func ok(c ...Content) (Result, error) { return Result{Content: c}, nil }

// Tool is one thing an agent can do.
type Tool struct {
	Name        string         `json:"name"`
	Title       string         `json:"title,omitempty"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations map[string]any `json:"annotations,omitempty"`

	run func(ctx context.Context, s *Session, args json.RawMessage) (Result, error)
}

// Session is one agent's view: which desk it is working on, and what it
// knows about each desk's screen. A session per MCP connection, so that two
// agents on one machine never share a "current desk".
type Session struct {
	reg     *hosts.Registry
	persist string // where the current desk is remembered between CLI calls; "" for memory only

	// home is where the user's own desktop's standing is kept — what is
	// shared, who has it: the directory the registry is in.
	home local.State

	// openLocal makes the user's own desktop as an agent has it; nil means
	// the real one. Tests put a fake screen here.
	openLocal func() (desk.Desk, error)

	mu      sync.Mutex
	current string
	screens map[string]screen
}

type screen struct{ w, h int }

// Embedded makes a session for a program with bangboo compiled into it: the
// current desk is kept in memory and starts empty, nothing is read from the
// environment, and the only directory it knows is the registry's.
func Embedded(reg *hosts.Registry) *Session {
	return &Session{reg: reg, home: local.In(reg.Dir()), screens: map[string]screen{}}
}

// NewSession makes the bangboo command's session. persist, when set, is a
// file that holds the current desk, so that one bangboo call can pick up
// where the last left off; BANGBOO_DESK overrides it.
func NewSession(reg *hosts.Registry, persist string) *Session {
	s := Embedded(reg)
	s.persist = persist
	if v := os.Getenv("BANGBOO_DESK"); v != "" {
		s.current = v
	} else if persist != "" {
		if b, err := os.ReadFile(persist); err == nil {
			s.current = strings.TrimSpace(string(b))
		}
	}
	return s
}

func (s *Session) setCurrent(handle string) {
	s.mu.Lock()
	s.current = handle
	s.mu.Unlock()
	if s.persist != "" {
		_ = os.MkdirAll(filepath.Dir(s.persist), 0o700)
		_ = os.WriteFile(s.persist, []byte(handle+"\n"), 0o600)
	}
}

// Current is the handle (host/id) of the current desk, or "" when there is
// none.
func (s *Session) Current() string { return s.getCurrent() }

func (s *Session) getCurrent() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current
}

// Tools is every tool, in the order they are best read. The list is the
// caller's own; the schemas in it are shared and are not to be changed.
func (s *Session) Tools() []Tool { return append([]Tool(nil), all...) }

// Call runs a tool. Errors come back as a result marked as one, with words
// an agent can act on, rather than as a failure of the call itself.
func (s *Session) Call(ctx context.Context, name string, args json.RawMessage) Result {
	for _, t := range all {
		if t.Name == name {
			if len(args) == 0 || string(args) == "null" {
				args = json.RawMessage("{}")
			}
			res, err := t.run(ctx, s, args)
			if err != nil {
				return Result{IsError: true, Content: []Content{text("%s", explain(err))}}
			}
			return res
		}
	}
	return Result{IsError: true, Content: []Content{text("no tool called %q", name)}}
}

// explain turns an error into advice where there is advice to give.
func explain(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "host unreachable"):
		return msg + "\nThe host is down or this machine is off its network (makima, Tailscale). The hosts tool shows every host and whether it answers."
	case strings.Contains(msg, "is booting"):
		return msg + "\nIt is still starting; try again in a few seconds."
	case strings.Contains(msg, "is stopped") || strings.Contains(msg, "no desk"):
		return msg + "\nThe desk is gone (closed, or its host restarted). desk_list shows the desks there are; desk_new makes another."
	}
	return msg
}

func decode(args json.RawMessage, v any) error {
	if err := json.Unmarshal(args, v); err != nil {
		return fmt.Errorf("bad arguments: %w", err)
	}
	return nil
}

// ---- desks ----------------------------------------------------------------

// target is a resolved desk: the desk itself, the host's name, and the
// desk's id there.
type target struct {
	d    desk.Desk
	host string
	id   string
}

func (t target) handle() string { return t.host + "/" + t.id }

// hollowTarget is a desk on a hollow host.
func hollowTarget(c *client.Client, host, id string) target {
	return target{d: &desk.Hollow{C: c, Host: host, ID: id}, host: host, id: id}
}

// localTarget is the user's own desktop, as an agent may have it.
func (s *Session) localTarget() (target, error) {
	open := s.openLocal
	if open == nil {
		open = func() (desk.Desk, error) { return s.home.Open(local.Agent) }
	}
	d, err := open()
	if err != nil {
		return target{}, err
	}
	return target{d: d, host: local.Host, id: local.ID}, nil
}

func isLocal(handle string) bool {
	return handle == local.Host || handle == local.Host+"/"+local.ID
}

// desk resolves a reference: "" for the current desk, "host/id", or an id or
// name to look for on every host.
func (s *Session) desk(ctx context.Context, ref string) (target, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		ref = s.getCurrent()
		if ref == "" {
			return target{}, errors.New("no desk selected: make one with desk_new, or pick one from desk_list with desk_use")
		}
	}
	if isLocal(ref) {
		return s.localTarget()
	}
	if h, id, ok := strings.Cut(ref, "/"); ok {
		c, err := s.reg.Client(h)
		if err != nil {
			return target{}, err
		}
		return hollowTarget(c, h, id), nil
	}
	list := s.reg.List()
	if len(list) == 0 {
		return target{}, errNoHosts
	}
	type hit struct {
		t   target
		err error
	}
	ch := make(chan hit, len(list))
	for _, h := range list {
		go func(name string) {
			c, err := s.reg.Client(name)
			if err != nil {
				ch <- hit{err: err}
				return
			}
			d, err := c.Desk(ctx, ref)
			if err != nil {
				ch <- hit{err: err}
				return
			}
			ch <- hit{t: hollowTarget(c, name, d.ID)}
		}(h.Name)
	}
	var found []target
	for range list {
		if h := <-ch; h.err == nil {
			found = append(found, h.t)
		}
	}
	switch len(found) {
	case 0:
		return target{}, fmt.Errorf("no desk %q on any host", ref)
	case 1:
		return found[0], nil
	}
	var names []string
	for _, f := range found {
		names = append(names, f.handle())
	}
	return target{}, fmt.Errorf("%q is on more than one host (%s); say which, as host/id", ref, strings.Join(names, ", "))
}

var errNoHosts = errors.New("bangboo knows no hollow hosts yet. On the machine with the VMs run `hollow connect`, then here `bangboo host add <code>` — or let phaethon do both: `phaethon host add <machine>`")

// ---- screens --------------------------------------------------------------

// A screenshot is sent at a size a vision model takes in without shrinking
// it on its own: within 1568 pixels on the long edge and about 1.15
// megapixels. Shrunk any further by the model, the coordinates it reads off
// the picture would no longer be the ones on the screen. Desks default to
// 1280x800, which fits as it is; a bigger one is scaled here, and every
// coordinate an agent gives is scaled back.
const (
	maxLongEdge = 1568
	maxPixels   = 1_150_000
)

func fitFor(w, h int) (int, int, bool) {
	scale := 1.0
	if long := math.Max(float64(w), float64(h)); long > maxLongEdge {
		scale = maxLongEdge / long
	}
	if px := float64(w * h); px > maxPixels {
		scale = math.Min(scale, math.Sqrt(maxPixels/px))
	}
	if scale >= 1 {
		return w, h, false
	}
	return int(float64(w) * scale), int(float64(h) * scale), true
}

func (s *Session) screenOf(ctx context.Context, t target) (screen, error) {
	s.mu.Lock()
	sc, ok := s.screens[t.handle()]
	s.mu.Unlock()
	if ok {
		return sc, nil
	}
	d, err := t.d.Info(ctx)
	if err != nil {
		return screen{}, err
	}
	sc = screen{d.Width, d.Height}
	s.mu.Lock()
	s.screens[t.handle()] = sc
	s.mu.Unlock()
	return sc, nil
}

// scale is screen pixels per screenshot pixel.
func (sc screen) scale() float64 {
	fw, _, scaled := fitFor(sc.w, sc.h)
	if !scaled {
		return 1
	}
	return float64(sc.w) / float64(fw)
}

func (sc screen) toScreen(x, y float64) (int, int) {
	k := sc.scale()
	sx, sy := int(math.Round(x*k)), int(math.Round(y*k))
	return clamp(sx, 0, sc.w-1), clamp(sy, 0, sc.h-1)
}

func (sc screen) fromScreen(x, y int) (int, int) {
	k := sc.scale()
	return int(math.Round(float64(x) / k)), int(math.Round(float64(y) / k))
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// shot takes a screenshot of a desk at the size an agent should see.
func (s *Session) shot(ctx context.Context, t target, settleMS int) (Content, error) {
	sc, err := s.screenOf(ctx, t)
	if err != nil {
		return Content{}, err
	}
	o := client.ShotOptions{SettleMS: settleMS}
	if fw, fh, scaled := fitFor(sc.w, sc.h); scaled {
		o.FitW, o.FitH = fw, fh
	}
	sh, err := t.d.Shoot(ctx, o)
	if err != nil {
		return Content{}, err
	}
	if sh.ScreenW > 0 && (sh.ScreenW != sc.w || sh.ScreenH != sc.h) {
		// The desk's screen is not the size it was made with (someone ran
		// xrandr); believe the screen.
		s.mu.Lock()
		s.screens[t.handle()] = screen{sh.ScreenW, sh.ScreenH}
		s.mu.Unlock()
	}
	return image(sh.Data, sh.MIME), nil
}

// ---- helpers ------------------------------------------------------------

func since(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

func truncate(s string, n int) (string, bool) {
	if len(s) <= n {
		return s, false
	}
	return s[:n], true
}

// localDir is where files fetched from desks land on this machine.
func localDir(sub string) string {
	return filepath.Join(os.TempDir(), "bangboo", sub)
}
