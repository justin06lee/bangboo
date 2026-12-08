package gateway

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/justin06lee/bangboo/internal/local"
	"github.com/justin06lee/hollow/api"
	xdraw "golang.org/x/image/draw"
)

// The machine's own desk, streamed. A person is at the other end of it, so
// it is opened as one (local.Person): the token that got this far is the
// user's own, either the master token or an embed token the master token made
// for this desk. An agent reaches the same desk only through the tools, where
// a share the user made is what lets it in.

// localPort is the local desk taking a viewer's input.
type localPort struct {
	d *local.Desk

	mu        sync.Mutex
	w, h      int // the screen, as the last frame saw it
	lastClaim time.Time
}

func (l *localPort) geometry(w, h int) {
	l.mu.Lock()
	l.w, l.h = w, h
	l.mu.Unlock()
}

func (l *localPort) take(context.Context) (bool, error) {
	l.mu.Lock()
	l.lastClaim = time.Now()
	l.mu.Unlock()
	return false, local.Claim()
}

func (l *localPort) give() { _ = local.Release() }

// touch renews the claim while the person keeps using the desk: a claim
// lapses a minute after the last one, which is what hands the desk back if
// they walk away.
func (l *localPort) touch() {
	l.mu.Lock()
	renew := time.Since(l.lastClaim) >= claimEvery
	if renew {
		l.lastClaim = time.Now()
	}
	l.mu.Unlock()
	if renew {
		_ = local.Claim()
	}
}

func (l *localPort) clamp(x, y int) (int, int) {
	l.mu.Lock()
	w, h := l.w, l.h
	l.mu.Unlock()
	if w > 0 {
		x = min(max(x, 0), w-1)
	}
	if h > 0 {
		y = min(max(y, 0), h-1)
	}
	return x, y
}

// pasteChord is the desk's own paste: Command+V on a Mac, Ctrl+V elsewhere.
func pasteChord() string {
	if runtime.GOOS == "darwin" {
		return "super+v"
	}
	return "ctrl+v"
}

func buttonName(b int) string {
	switch b {
	case 2:
		return "middle"
	case 3:
		return "right"
	}
	return "left"
}

func (l *localPort) apply(ctx context.Context, in api.StreamInput, notify func(string)) error {
	x, y := l.clamp(in.X, in.Y)
	switch in.T {
	case "move":
		return l.d.Input(ctx, api.Input{Action: api.InputMove, X: &x, Y: &y})
	case "down", "up":
		act := api.InputDown
		if in.T == "up" {
			act = api.InputUp
		}
		return l.d.Input(ctx, api.Input{Action: act, Button: buttonName(in.B), X: &x, Y: &y})
	case "wheel":
		dx, dy := min(max(in.DX, -20), 20), min(max(in.DY, -20), 20)
		if dx == 0 && dy == 0 {
			return nil
		}
		return l.d.Input(ctx, api.Input{Action: api.InputScroll, X: &x, Y: &y, DX: dx, DY: dy})
	case "key":
		if strings.TrimSpace(in.Keys) == "" {
			return nil
		}
		return l.d.Input(ctx, api.Input{Action: api.InputKey, Keys: in.Keys})
	case "type":
		return l.typeText(ctx, in.Text)
	case "paste":
		if in.Text == "" {
			return nil
		}
		if err := l.d.SetClipboard(ctx, in.Text); err != nil {
			if errors.Is(err, local.ErrNoClipboard) {
				// a desktop whose clipboard can't be reached (Wayland with
				// no wl-clipboard) has the text typed instead, when typing
				// it would take no longer than anyone would wait
				if len(in.Text) > maxPasteTyped {
					return fmt.Errorf("that is too long to type, and %v", err)
				}
				return l.typeText(ctx, in.Text)
			}
			return err
		}
		if len(in.Text) > maxPasteTyped {
			notify(fmt.Sprintf("That is long, so it is on the desktop's clipboard: press %s to paste it.", strings.Replace(pasteChord(), "super", "cmd", 1)))
			return nil
		}
		return l.d.Input(ctx, api.Input{Action: api.InputKey, Keys: pasteChord()})
	}
	return fmt.Errorf("unknown input %q", in.T)
}

// typeText types what a person typed. The desk refuses "{{": in an agent's
// hands that is a secret placeholder, which the desktop has no vault to fill.
// A person typing or pasting braces means braces, so text is cut between any
// two that touch and typed in pieces, none of which holds the pair.
func (l *localPort) typeText(ctx context.Context, text string) error {
	for text != "" {
		i := strings.Index(text, "{{")
		if i < 0 {
			return l.d.Input(ctx, api.Input{Action: api.InputType, Text: text})
		}
		if err := l.d.Input(ctx, api.Input{Action: api.InputType, Text: text[:i+1]}); err != nil {
			return err
		}
		text = text[i+1:]
	}
	return nil
}

func (s *Server) prepLocal(sp streamParams, upgrade bool) (*streamer, error) {
	d, err := s.cfg.OpenLocal()
	if err != nil {
		return nil, errStatus(503, "the local desk is not available: %v", err)
	}
	if !upgrade {
		// a page asking why its stream was refused: the question on the
		// screen, when that's why
		if err := d.Waiting(); err != nil {
			return nil, errStatus(503, "%v", err)
		}
		return &streamer{}, nil
	}
	// One capture before the upgrade: a desktop that cannot be captured (no
	// permission, no display) is an answer the page can read, where a stream
	// that never sends anything is not.
	first, err := d.Stream(true)
	if errors.Is(err, local.ErrAwaitingConsent) {
		// said as it is: the page shows it, and asks again until the person
		// at the screen has answered
		return nil, errStatus(503, "%v", err)
	}
	if err != nil {
		return nil, errStatus(503, "the local desk cannot be captured: %v", err)
	}
	lp := &localPort{d: d}
	return &streamer{
		handle:  local.Host + "/" + local.ID,
		port:    lp,
		cleanup: func() {},
		produce: func(ctx context.Context, k *sink, ss *streamSession) string {
			return produceLocal(ctx, k, ss, lp, first, sp)
		},
	}, nil
}

// produceLocal is the capture loop: the screen, JPEG by JPEG, when it
// changes. The next capture waits for the last frame to be written, so a slow
// viewer gets fewer frames and never a queue of old ones.
func produceLocal(ctx context.Context, k *sink, ss *streamSession, lp *localPort, first *image.RGBA, sp streamParams) string {
	tick := time.NewTicker(time.Second / time.Duration(sp.fps))
	defer tick.Stop()
	var (
		hel      hello
		last     []byte
		lastSent time.Time
		buf      bytes.Buffer
		scaled   *image.RGBA
		lastErr  time.Time
	)
	img := first
	for {
		if img == nil {
			select {
			case <-ctx.Done():
				return ""
			case <-tick.C:
			}
			var err error
			if img, err = lp.d.Stream(true); err != nil {
				// The screen is locked or the display is restarting; go on
				// trying, and say so now and then.
				if time.Since(lastErr) > 10*time.Second {
					lastErr = time.Now()
					k.failed("capture: " + err.Error())
				}
				img = nil
				continue
			}
		}
		cur := img
		img = nil

		b := cur.Bounds()
		fw, fh := b.Dx(), b.Dy()
		if sp.maxW > 0 && fw > sp.maxW {
			fw, fh = sp.maxW, max(1, fh*sp.maxW/fw)
		}
		lp.geometry(b.Dx(), b.Dy())
		if hel.ScreenW != b.Dx() || hel.ScreenH != b.Dy() || hel.FrameW != fw || hel.FrameH != fh {
			hel = hello{
				StreamHello: api.StreamHello{Type: "hello", ScreenW: b.Dx(), ScreenH: b.Dy(), FrameW: fw, FrameH: fh},
				OS:          runtime.GOOS, Desk: ss.handle, Input: !sp.viewOnly, Held: ss.isHeld(),
			}
			if k.json(hel) != nil {
				return ""
			}
			last, scaled = nil, nil
		}
		if last != nil && bytes.Equal(last, cur.Pix) && time.Since(lastSent) < streamRefresh {
			continue
		}
		last = append(last[:0], cur.Pix...)
		var frame image.Image = cur
		if fw != b.Dx() {
			if scaled == nil {
				scaled = image.NewRGBA(image.Rect(0, 0, fw, fh))
			}
			xdraw.ApproxBiLinear.Scale(scaled, scaled.Bounds(), cur, b, xdraw.Src, nil)
			frame = scaled
		}
		buf.Reset()
		if err := jpeg.Encode(&buf, frame, &jpeg.Options{Quality: sp.quality}); err != nil {
			continue
		}
		if k.write(websocket.MessageBinary, buf.Bytes()) != nil {
			return ""
		}
		lastSent = time.Now()
	}
}
