package local

// A Wayland desktop, through the xdg-desktop-portal: RemoteDesktop for the
// pointer and keyboard, with ScreenCast in the same session for the picture,
// so it works wherever the desktop has a portal (KDE, GNOME, wlroots…) and
// owes nothing to any one compositor.
//
// The portal asks the person at the screen before it shares it. That is the
// point of it, so it is asked once and remembered: Start hands back a restore
// token, kept in bangboo's folder, which the next session presents to be let
// through without asking (persist mode 2: until the person revokes it). While
// the question is on the screen, everything that needs the session answers
// ErrAwaitingConsent at once, rather than hang, so a viewer can say what it
// is waiting for.
//
// Nothing runs while nobody uses the desk: the picture (a GStreamer pipeline
// reading the portal's PipeWire stream, wayland_frames.go) stops a few seconds
// after the last frame asked for, and the portal session a little after the
// last use of any kind, which also takes the desktop's "being shared" sign off
// the screen.
//
// This file has no tag: the D-Bus side (wayland_dbus_linux.go) and the
// pipeline are behind portal and frameSource, so the rest is tested anywhere.

import (
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/justin06lee/hollow/api"
)

// ErrAwaitingConsent is what a Wayland desk answers while the desktop is
// asking the person at its screen whether to share it.
var ErrAwaitingConsent = errors.New("awaiting consent at the screen")

// ErrNoClipboard is a desktop whose clipboard bangboo cannot reach; text
// meant to be pasted is typed instead.
var ErrNoClipboard = errors.New("no clipboard to reach")

// errRefused is the person at the screen saying no.
var errRefused = errors.New("refused at the screen")

// How long things take, as variables so that a test can shorten them.
var (
	// How long a call waits for the portal before saying it's waiting on the
	// person: a restore token is let through in well under this.
	waylandAsk = 2 * time.Second
	// After a refusal, it is not asked again for this long: a viewer retrying
	// would otherwise put the question back up every few seconds.
	waylandRefusedPause = time.Minute
	// The portal session ends this long after the desk was last used.
	waylandSessionIdle = 30 * time.Second
	// The picture stops this long after the last frame asked for.
	waylandFramesIdle = 3 * time.Second
	// How long a pipeline just started may take to show its first frame.
	waylandFirstFrame = 3 * time.Second
)

// The most notches one Scroll turns, as on X11.
const waylandMaxNotches = 500

// portalStream is the screen the session shares: its PipeWire node, and its
// size in the compositor's logical pixels, which input is given in.
type portalStream struct {
	node uint32
	w, h int
}

// portal opens sessions. open asks for the screen and the input devices and
// returns once the desktop has answered, which may take as long as the person
// at the screen does; token is a restore token from an earlier session, or "".
type portal interface {
	open(token string) (portalSession, error)
}

// portalSession is one RemoteDesktop session with its screen cast.
type portalSession interface {
	stream() portalStream
	// restoreToken is the token to present next time, "" when none was given.
	restoreToken() string
	// pipewire is a connection to PipeWire that can see the stream.
	pipewire() (*os.File, error)
	motion(x, y float64) error
	button(code int32, down bool) error
	axis(horizontal bool, steps int32) error
	keysym(sym uint32, down bool) error
	// done is closed when the session has ended, whoever ended it.
	done() <-chan struct{}
	close()
}

// frameSource is a running picture of the stream: the newest frame, its
// number (0 before the first), and why it stopped once it has.
type frameSource interface {
	newest() (img *image.RGBA, seq uint64, err error)
	stop()
}

// startFrames starts a picture of a session's stream at w x h.
type startFrames func(s portalSession, w, h int) (frameSource, error)

type wayland struct {
	p         portal
	frames    startFrames
	tokenFile string
	host      string
	clip      clipboard
	ready     func() error

	mu       sync.Mutex
	sess     portalSession
	asking   chan struct{} // closed when the question on the screen is answered
	refused  time.Time
	askErr   error // why the last attempt failed, said until the next
	lastUse  time.Time
	sessIdle *time.Timer

	pic       frameSource
	picUse    time.Time
	picIdle   *time.Timer
	lastSeq   uint64
	lastImg   *image.RGBA
	px, py    int
	pointerAt bool
}

// waylandTokenName is the file the portal's restore token is kept in, so the
// person at the screen is asked once and not at every start.
const waylandTokenName = "wayland-restore-token"

func newWayland(p portal, frames startFrames, clip clipboard, ready func() error) *wayland {
	host, _ := os.Hostname()
	if i := strings.IndexByte(host, '.'); i > 0 {
		host = host[:i]
	}
	return &wayland{
		p: p, frames: frames, clip: clip, ready: ready, host: host,
		tokenFile: State{}.path(waylandTokenName),
	}
}

// waiting is ErrAwaitingConsent, said the way a person at the other end of a
// viewer needs it.
func (w *wayland) consentErr() error {
	where := "this computer's screen"
	if w.host != "" {
		where = w.host + "'s screen"
	}
	return consentError("Waiting for someone at " + where + " to allow sharing it. It asks once, then remembers")
}

// consentError is ErrAwaitingConsent in words for the person waiting.
type consentError string

func (e consentError) Error() string        { return string(e) }
func (e consentError) Is(target error) bool { return target == ErrAwaitingConsent }

// session is the portal session, opened if there is none. A question already
// on the screen is not asked twice; one just asked is waited on for a moment,
// which is all a remembered answer takes.
func (w *wayland) session() (portalSession, error) {
	w.mu.Lock()
	w.lastUse = time.Now()
	if w.sess != nil {
		select {
		case <-w.sess.done():
			w.endLocked()
		default:
			w.idleSessionLocked()
			s := w.sess
			w.mu.Unlock()
			return s, nil
		}
	}
	asking := w.asking
	if asking == nil {
		if !w.refused.IsZero() && time.Since(w.refused) < waylandRefusedPause {
			err := w.askErr
			w.mu.Unlock()
			return nil, err
		}
		asking = make(chan struct{})
		w.asking = asking
		go w.ask(asking)
	}
	w.mu.Unlock()

	select {
	case <-asking:
	case <-time.After(waylandAsk):
		return nil, w.consentErr()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.sess == nil {
		if w.askErr == nil {
			return nil, errors.New("the desktop's screen-sharing portal gave no session")
		}
		return nil, w.askErr
	}
	w.idleSessionLocked()
	return w.sess, nil
}

// ask opens a session, saving the token it brings for next time.
func (w *wayland) ask(asking chan struct{}) {
	s, err := w.p.open(w.readToken())
	w.mu.Lock()
	defer w.mu.Unlock()
	defer close(asking)
	w.asking = nil
	if err != nil {
		w.askErr = w.explain(err)
		if errors.Is(err, errRefused) {
			w.refused = time.Now()
		}
		return
	}
	w.askErr, w.refused = nil, time.Time{}
	w.sess = s
	if t := s.restoreToken(); t != "" {
		w.writeToken(t)
	}
	w.idleSessionLocked()
}

func (w *wayland) explain(err error) error {
	if errors.Is(err, errRefused) {
		where := "this computer's screen"
		if w.host != "" {
			where = w.host + "'s screen"
		}
		return fmt.Errorf("sharing was turned down at %s; it will be asked again in a minute", where)
	}
	return err
}

func (w *wayland) readToken() string {
	b, err := os.ReadFile(w.tokenFile)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func (w *wayland) writeToken(t string) {
	_ = os.MkdirAll(filepath.Dir(w.tokenFile), 0o700)
	tmp := w.tokenFile + ".tmp"
	if os.WriteFile(tmp, []byte(t+"\n"), 0o600) == nil {
		_ = os.Rename(tmp, w.tokenFile)
	}
}

// idleSessionLocked ends the session once the desk has gone unused.
func (w *wayland) idleSessionLocked() {
	if w.sessIdle != nil {
		w.sessIdle.Stop()
	}
	w.sessIdle = time.AfterFunc(waylandSessionIdle, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		if time.Since(w.lastUse) >= waylandSessionIdle {
			w.endLocked()
		}
	})
}

// endLocked closes the session and the picture of it; w.mu is held.
func (w *wayland) endLocked() {
	w.stopPictureLocked()
	if w.sess != nil {
		w.sess.close()
		w.sess = nil
	}
	if w.sessIdle != nil {
		w.sessIdle.Stop()
		w.sessIdle = nil
	}
}

func (w *wayland) stopPictureLocked() {
	if w.pic != nil {
		w.pic.stop()
		w.pic = nil
	}
	if w.picIdle != nil {
		w.picIdle.Stop()
		w.picIdle = nil
	}
	w.lastSeq, w.lastImg = 0, nil
}

// ---- the screen -----------------------------------------------------------

func (w *wayland) Size() (int, int, error) {
	s, err := w.session()
	if err != nil {
		return 0, 0, err
	}
	st := s.stream()
	return st.w, st.h, nil
}

// frame is the newest picture of the screen: the pipeline is started if it
// isn't running, and its first frame waited for; after that, whatever is
// newest, which on a still screen is the last one again.
func (w *wayland) frame() (*image.RGBA, error) {
	s, err := w.session()
	if err != nil {
		return nil, err
	}
	w.mu.Lock()
	if w.sess != s { // ended under us
		w.mu.Unlock()
		return nil, errors.New("the screen-sharing session ended; try again")
	}
	w.picUse = time.Now()
	if w.pic == nil {
		st := s.stream()
		pic, err := w.frames(s, st.w, st.h)
		if err != nil {
			w.mu.Unlock()
			return nil, err
		}
		w.pic, w.lastSeq, w.lastImg = pic, 0, nil
	}
	pic := w.pic
	w.idlePictureLocked()
	w.mu.Unlock()

	deadline := time.Now().Add(waylandFirstFrame)
	for {
		img, seq, err := pic.newest()
		if img != nil {
			w.mu.Lock()
			w.lastSeq, w.lastImg = seq, img
			w.mu.Unlock()
			return img, nil
		}
		if err != nil || time.Now().After(deadline) {
			w.mu.Lock()
			if w.pic == pic {
				w.stopPictureLocked()
			}
			w.mu.Unlock()
			if err == nil {
				err = errors.New("the screen's stream sent no picture")
			}
			return nil, err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (w *wayland) idlePictureLocked() {
	if w.picIdle != nil {
		w.picIdle.Stop()
	}
	w.picIdle = time.AfterFunc(waylandFramesIdle, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		if time.Since(w.picUse) >= waylandFramesIdle {
			w.stopPictureLocked()
		}
	})
}

// Capture is the screen now. The pointer is in the picture whatever cursor
// says: the stream is asked for it drawn in (cursor mode embedded), and a
// stream has no second picture without it.
func (w *wayland) Capture(bool) (*image.RGBA, error) { return w.frame() }

// Stream is the newest frame, for a live view (the streamer in desk.go).
func (w *wayland) Stream(bool) (*image.RGBA, error) { return w.frame() }

// Pointer is where bangboo last put the pointer: the portal can move it but
// not say where it is. Before then, the middle of the screen.
func (w *wayland) Pointer() (int, int, error) {
	w.mu.Lock()
	if w.pointerAt {
		x, y := w.px, w.py
		w.mu.Unlock()
		return x, y, nil
	}
	w.mu.Unlock()
	sw, sh, err := w.Size()
	if err != nil {
		return 0, 0, err
	}
	return sw / 2, sh / 2, nil
}

// ---- input ----------------------------------------------------------------

func (w *wayland) MoveTo(x, y int) error {
	s, err := w.session()
	if err != nil {
		return err
	}
	st := s.stream()
	x, y = min(max(x, 0), max(st.w-1, 0)), min(max(y, 0), max(st.h-1, 0))
	if err := s.motion(float64(x), float64(y)); err != nil {
		return err
	}
	w.mu.Lock()
	w.px, w.py, w.pointerAt = x, y, true
	w.mu.Unlock()
	return nil
}

func (w *wayland) Button(b Button, down bool) error {
	code, err := evdevButton(b)
	if err != nil {
		return err
	}
	s, err := w.session()
	if err != nil {
		return err
	}
	return s.button(code, down)
}

// Scroll turns the wheel by notches, which the portal takes as discrete
// steps: positive is down, and right.
func (w *wayland) Scroll(dx, dy int) error {
	if max(dx, -dx) > waylandMaxNotches || max(dy, -dy) > waylandMaxNotches {
		return fmt.Errorf("scrolling more than %d notches at a time is too much; scroll less and look again", waylandMaxNotches)
	}
	s, err := w.session()
	if err != nil {
		return err
	}
	if dy != 0 {
		if err := s.axis(false, int32(dy)); err != nil {
			return err
		}
	}
	if dx != 0 {
		return s.axis(true, int32(dx))
	}
	return nil
}

func (w *wayland) KeyDown(chord string) error { return w.chord(chord, true) }
func (w *wayland) KeyUp(chord string) error   { return w.chord(chord, false) }

func (w *wayland) chord(chord string, down bool) error {
	syms, err := chordKeysyms(chord, down)
	if err != nil {
		return err
	}
	s, err := w.session()
	if err != nil {
		return err
	}
	for _, sym := range syms {
		if err := s.keysym(sym, down); err != nil {
			return err
		}
	}
	return nil
}

// Type types text a character at a time, each as the keysym for it; the
// compositor finds it on the layout in use.
func (w *wayland) Type(text string) error {
	s, err := w.session()
	if err != nil {
		return err
	}
	for _, r := range text {
		if r == '\r' {
			continue
		}
		sym := runeKeysym(r)
		if err := s.keysym(sym, true); err != nil {
			return err
		}
		if err := s.keysym(sym, false); err != nil {
			return err
		}
	}
	return nil
}

// ---- windows and the clipboard -------------------------------------------

// errNoWindows is Wayland keeping its windows to itself: there is no
// protocol every compositor has for a list of another program's windows.
var errNoWindows = errors.New("a Wayland desktop doesn't list its windows to other programs; look at a screenshot instead")

func (w *wayland) Windows() ([]api.Window, error)    { return nil, errNoWindows }
func (w *wayland) WindowAction(string, string) error { return errNoWindows }
func (w *wayland) Clipboard() (string, error)        { return w.clip.read() }
func (w *wayland) SetClipboard(text string) error    { return w.clip.write(text) }

// Ready is whether the desk could work, said without asking the person at
// the screen anything: a portal with both interfaces, and a way to read its
// stream. Checking by taking a picture, as on other desktops, would put the
// question up on the screen of somebody who only opened a menu.
func (w *wayland) Ready() error { return w.ready() }

// Waiting is why the screen can't be shown yet, said without asking anything
// new: the question on the person's screen, or their no while it stands. Nil
// when nothing is waiting on them.
func (w *wayland) Waiting() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.asking != nil {
		return w.consentErr()
	}
	if !w.refused.IsZero() && time.Since(w.refused) < waylandRefusedPause {
		return w.askErr
	}
	return nil
}

// waiter is a display that asks the person at the screen first.
type waiter interface {
	Waiting() error
}

// readier is a display that can say whether it works without being used.
type readier interface {
	Ready() error
}
