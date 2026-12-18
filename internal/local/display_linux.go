package local

import (
	"errors"
	"fmt"
	"image"
	"image/draw"
	"io"
	"log"
	"math"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xfixes"
	"github.com/jezek/xgb/xproto"
	"github.com/jezek/xgb/xtest"
	"github.com/justin06lee/hollow/api"
)

func init() {
	// xgb narrates its search for an .Xauthority file on every connection, and
	// every read error it takes to be unrecoverable. Both come back to the
	// caller as errors worth more than a line on stderr in the middle of a TUI.
	xgb.Logger = log.New(io.Discard, "", 0)
}

// newDisplay is the display bangboo is running under: a Wayland desktop's
// portal (wayland.go), or X11's. Either is checked now, not at the first
// call, so that a machine with nothing to drive fails when the desk is
// opened, with the reason, and not on the first click — though on Wayland
// only so far as can be done without asking the person at the screen.
func newDisplay(st State) (Display, error) {
	if waylandSession(os.Getenv) {
		return sharedWayland(st)
	}
	name, err := x11DisplayName(os.Getenv, func(p string) bool { _, err := os.Lstat(p); return err == nil })
	if err != nil {
		return nil, err
	}
	d := &x11{name: name, tools: xtools{display: name}}
	if err := d.with(func(*xsession) error { return nil }); err != nil {
		return nil, err
	}
	return d, nil
}

// The Wayland display is one per process, however many desks are opened on
// it: the portal session, the question on the person's screen and the picture
// belong to the process, and a desk per stream or tool call must not each ask
// again. It is made once the portal has been found; until then each open
// looks again. Its restore token is kept in the State of whichever desk made
// it.
var (
	waylandMu     sync.Mutex
	waylandShared *wayland
)

func sharedWayland(st State) (Display, error) {
	waylandMu.Lock()
	defer waylandMu.Unlock()
	if waylandShared == nil {
		if err := dbusReady(); err != nil {
			return nil, err
		}
		waylandShared = newWayland(dbusPortal{}, startGst, wlClipboard(), dbusReady)
		waylandShared.tokenFile = st.path(waylandTokenName)
	}
	return waylandShared, nil
}

// x11 is the X11 Display. The screen and the pointer are driven over one
// connection to the X server, made lazily and remade when it breaks: an X
// session that is restarted underneath a long-running bangboo should cost the
// call in flight, not the process. Everything the keyboard and the clipboard
// need is xdotool's and xclip's, in x11_tools.go.
type x11 struct {
	name  string
	tools xtools

	mu   sync.Mutex
	sess *xsession
}

// xsession is one connection and what was learned from the server when it was
// made. Nothing in it outlives the connection, so a reconnect starts clean.
type xsession struct {
	c      *xgb.Conn
	setup  *xproto.SetupInfo
	screen *xproto.ScreenInfo
	root   xproto.Window
	visual xproto.VisualInfo // of the root window
	xfixes bool              // the cursor's image can be asked for
	xtest  bool              // input can be faked
	atoms  map[string]xproto.Atom

	// dead is set when the connection has ended, whoever ended it.
	dead atomic.Bool
}

// with runs f on a live connection, making one first if there is none. A
// connection that has ended is dropped and made again before f runs, so the
// first call after an X server restarts works, and one that fails with the
// connection in it is dropped so that the next one does.
func (d *x11) with(f func(*xsession) error) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.sess != nil && d.sess.dead.Load() {
		d.drop()
	}
	if d.sess == nil {
		s, err := d.dial()
		if err != nil {
			return err
		}
		d.sess = s
	}
	err := f(d.sess)
	if err != nil && (d.sess.dead.Load() || errors.Is(err, io.EOF)) {
		d.drop()
		return fmt.Errorf("lost the connection to the X display %s: %w", d.name, err)
	}
	return err
}

func (d *x11) drop() {
	if d.sess != nil {
		d.sess.c.Close()
		d.sess = nil
	}
}

func (d *x11) dial() (*xsession, error) {
	c, err := xgb.NewConnDisplay(d.name)
	if err != nil {
		return nil, fmt.Errorf("cannot connect to the X display %s: %w (is an X server running there, and are DISPLAY and XAUTHORITY right?)", d.name, err)
	}
	s := &xsession{c: c, atoms: map[string]xproto.Atom{}}
	s.setup = xproto.Setup(c)
	s.screen = s.setup.DefaultScreen(c)
	s.root = s.screen.Root
	for _, depth := range s.screen.AllowedDepths {
		for _, v := range depth.Visuals {
			if v.VisualId == s.screen.RootVisual {
				s.visual = v
			}
		}
	}
	if err := xfixes.Init(c); err == nil {
		_, err := xfixes.QueryVersion(c, 5, 0).Reply()
		s.xfixes = err == nil
	}
	s.xtest = xtest.Init(c) == nil

	// Events are nobody's business here, but xgb queues every one the server
	// sends, and stops reading replies when that queue is full. The server
	// sends a MappingNotify to everyone each time xdotool borrows a keycode
	// for a character, so a long session of typing would end in a hang. The
	// loop also learns that the connection is gone, which is how the next call
	// knows to make a new one.
	go func() {
		for {
			ev, xerr := c.WaitForEvent()
			if ev == nil && xerr == nil {
				s.dead.Store(true)
				return
			}
		}
	}()
	return s, nil
}

// ---- the screen -----------------------------------------------------------

// geometry is the root window's size. It is the whole screen: on several
// monitors that is all of them together, which is what capture, the pointer
// and window coordinates all agree on.
func (s *xsession) geometry() (w, h int, err error) {
	g, err := xproto.GetGeometry(s.c, xproto.Drawable(s.root)).Reply()
	if err != nil {
		return 0, 0, err
	}
	return int(g.Width), int(g.Height), nil
}

func (d *x11) Size() (w, h int, err error) {
	err = d.with(func(s *xsession) (err error) {
		w, h, err = s.geometry()
		return err
	})
	return w, h, err
}

// Capture grabs the whole screen, with the pointer drawn where it is when
// cursor is set.
//
// GetImage leaves the cursor out, and a screenshot without one is strictly
// worse for the reader this is for: something deciding where it just clicked.
// XFixes knows the cursor's image and where it is, so it is drawn on after.
func (d *x11) Capture(cursor bool) (img *image.RGBA, err error) {
	err = d.with(func(s *xsession) error {
		w, h, err := s.geometry()
		if err != nil {
			return err
		}
		reply, err := xproto.GetImage(s.c, xproto.ImageFormatZPixmap, xproto.Drawable(s.root), 0, 0, uint16(w), uint16(h), 0xffffffff).Reply()
		if err != nil {
			return err
		}
		f, err := s.pixelFormat(reply.Depth)
		if err != nil {
			return err
		}
		if img, err = f.decode(reply.Data, w, h); err != nil {
			return err
		}
		if cursor && s.xfixes {
			s.drawCursor(img)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return img, nil
}

// pixelFormat is how a drawable of this depth is laid out on the wire.
func (s *xsession) pixelFormat(depth byte) (pixelFormat, error) {
	for _, f := range s.setup.PixmapFormats {
		if f.Depth == depth {
			return pixelFormat{
				bpp: int(f.BitsPerPixel), pad: int(f.ScanlinePad),
				msbFirst: s.setup.ImageByteOrder == xproto.ImageOrderMSBFirst,
				red:      s.visual.RedMask, green: s.visual.GreenMask, blue: s.visual.BlueMask,
			}, nil
		}
	}
	return pixelFormat{}, fmt.Errorf("the screen is %d bits deep, which the server has no pixel format for", depth)
}

// drawCursor lays the cursor on img. Failing to is no reason to fail the
// screenshot: the picture is right, only a pointer short.
func (s *xsession) drawCursor(img *image.RGBA) {
	cur, err := xfixes.GetCursorImage(s.c).Reply()
	if err != nil || cur.Width == 0 || cur.Height == 0 {
		return
	}
	cw, ch := int(cur.Width), int(cur.Height)
	if len(cur.CursorImage) < cw*ch {
		return
	}
	src := image.NewRGBA(image.Rect(0, 0, cw, ch))
	// The cursor arrives as premultiplied ARGB, which is what image.RGBA
	// stores, so the channels only need reordering.
	for i := 0; i < cw*ch; i++ {
		p := cur.CursorImage[i]
		src.Pix[i*4+0] = uint8(p >> 16)
		src.Pix[i*4+1] = uint8(p >> 8)
		src.Pix[i*4+2] = uint8(p)
		src.Pix[i*4+3] = uint8(p >> 24)
	}
	ox, oy := int(cur.X)-int(cur.Xhot), int(cur.Y)-int(cur.Yhot)
	draw.Draw(img, image.Rect(ox, oy, ox+cw, oy+ch), src, image.Point{}, draw.Over)
}

func (d *x11) Pointer() (x, y int, err error) {
	err = d.with(func(s *xsession) error {
		r, err := xproto.QueryPointer(s.c, s.root).Reply()
		if err != nil {
			return err
		}
		x, y = int(r.RootX), int(r.RootY)
		return nil
	})
	return x, y, err
}

// ---- the pointer ----------------------------------------------------------

// fake sends one input event through XTEST, as if a device had made it.
// x and y matter only to a motion, which is absolute, on the root window.
func (d *x11) fake(kind, detail byte, x, y int) error {
	return d.with(func(s *xsession) error {
		if !s.xtest {
			return errors.New("the X server has no XTEST extension, so it cannot be driven")
		}
		return xtest.FakeInputChecked(s.c, kind, detail, 0, s.root, int16(x), int16(y), 0).Check()
	})
}

// MoveTo puts the pointer at x, y. The server holds it inside the screen, so
// a point off it is the nearest edge; it is only kept inside what a request
// can say so that a wild number is not a different point altogether.
func (d *x11) MoveTo(x, y int) error {
	return d.fake(xproto.MotionNotify, 0, clamp(x, 0, math.MaxInt16), clamp(y, 0, math.MaxInt16))
}

func clamp(n, lo, hi int) int { return min(max(n, lo), hi) }

// Button presses or releases 1, 2 or 3. A double click is two presses the
// application sees close together, which is the caller's to time.
func (d *x11) Button(b Button, down bool) error {
	if b < Left || b > Right {
		return fmt.Errorf("no such mouse button %d", b)
	}
	return d.press(byte(b), down)
}

func (d *x11) press(button byte, down bool) error {
	kind := byte(xproto.ButtonRelease)
	if down {
		kind = xproto.ButtonPress
	}
	return d.fake(kind, button, 0, 0)
}

// The wheel is four more buttons: 4 up, 5 down, 6 left, 7 right. Something
// that asks for a hundred thousand notches is a mistake, and Scroll cannot be
// interrupted, so it has a ceiling.
const maxNotches = 500

// Scroll turns the wheel by notches. Each is a press and a release of a wheel
// button, a moment apart so that a browser takes them as separate notches and
// not one.
func (d *x11) Scroll(dx, dy int) error {
	if abs(dx) > maxNotches || abs(dy) > maxNotches {
		return fmt.Errorf("scrolling more than %d notches at a time is too much; scroll less and look again", maxNotches)
	}
	notches := func(n int, forward, back byte) error {
		b := forward
		if n < 0 {
			b = back
		}
		for i := 0; i < abs(n); i++ {
			if i > 0 {
				time.Sleep(10 * time.Millisecond)
			}
			if err := d.press(b, true); err != nil {
				return err
			}
			if err := d.press(b, false); err != nil {
				return err
			}
		}
		return nil
	}
	if err := notches(dy, 5, 4); err != nil {
		return err
	}
	return notches(dx, 7, 6)
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// ---- the keyboard and the clipboard ---------------------------------------

func (d *x11) KeyDown(chord string) error  { return d.tools.key(chord, true) }
func (d *x11) KeyUp(chord string) error    { return d.tools.key(chord, false) }
func (d *x11) Type(text string) error      { return d.tools.typeText(text) }
func (d *x11) Clipboard() (string, error)  { return d.tools.clipboard() }
func (d *x11) SetClipboard(t string) error { return d.tools.setClipboard(t) }

// ---- windows --------------------------------------------------------------

func (s *xsession) atom(name string) (xproto.Atom, error) {
	if a, ok := s.atoms[name]; ok {
		return a, nil
	}
	r, err := xproto.InternAtom(s.c, false, uint16(len(name)), name).Reply()
	if err != nil {
		return 0, err
	}
	s.atoms[name] = r.Atom
	return r.Atom, nil
}

func (s *xsession) prop(win xproto.Window, name string) ([]byte, error) {
	a, err := s.atom(name)
	if err != nil {
		return nil, err
	}
	r, err := xproto.GetProperty(s.c, false, win, a, xproto.GetPropertyTypeAny, 0, 1<<16).Reply()
	if err != nil {
		return nil, err
	}
	return r.Value, nil
}

// windowIDs is a property that is a list of windows: the client lists on the
// root window, and the active window.
func (s *xsession) windowIDs(name string) []xproto.Window {
	v, err := s.prop(s.root, name)
	if err != nil {
		return nil
	}
	var out []xproto.Window
	for i := 0; i+4 <= len(v); i += 4 {
		out = append(out, xproto.Window(xgb.Get32(v[i:])))
	}
	return out
}

func (s *xsession) title(win xproto.Window) string {
	for _, name := range []string{"_NET_WM_NAME", "WM_NAME"} {
		if v, err := s.prop(win, name); err == nil && len(v) > 0 {
			return windowText(v)
		}
	}
	return ""
}

func (s *xsession) class(win xproto.Window) string {
	v, err := s.prop(win, "WM_CLASS")
	if err != nil {
		return ""
	}
	return wmClass(v)
}

// Windows lists the windows the window manager manages, back to front.
//
// It asks the window manager, not the X tree: the tree is full of frames,
// tooltips and invisible helpers, and the client list is exactly what a
// person would call windows. That is also why a session with no EWMH window
// manager has none to list. Windows that are not on screen (minimised, or on
// another workspace) are left out: their geometry means nothing, and a click
// where they were lands on something else.
func (d *x11) Windows() (out []api.Window, err error) {
	err = d.with(func(s *xsession) error {
		ids := s.windowIDs("_NET_CLIENT_LIST_STACKING")
		if len(ids) == 0 {
			ids = s.windowIDs("_NET_CLIENT_LIST")
		}
		var active xproto.Window
		if a := s.windowIDs("_NET_ACTIVE_WINDOW"); len(a) > 0 {
			active = a[0]
		}
		out = make([]api.Window, 0, len(ids))
		for _, win := range ids {
			attr, err := xproto.GetWindowAttributes(s.c, win).Reply()
			if err != nil || attr.MapState != xproto.MapStateViewable {
				continue
			}
			geo, err := xproto.GetGeometry(s.c, xproto.Drawable(win)).Reply()
			if err != nil {
				continue
			}
			// The geometry is relative to the parent, which is the window
			// manager's frame; the client area's place on the screen is a
			// question for the server.
			pos, err := xproto.TranslateCoordinates(s.c, win, s.root, 0, 0).Reply()
			if err != nil {
				continue
			}
			out = append(out, api.Window{
				ID:     strconv.FormatUint(uint64(win), 10),
				Title:  s.title(win),
				Class:  s.class(win),
				X:      int(pos.DstX),
				Y:      int(pos.DstY),
				Width:  int(geo.Width),
				Height: int(geo.Height),
				Active: win == active,
			})
		}
		return nil
	})
	return out, err
}

// WindowAction activates or closes a window the way a taskbar would, by
// asking the window manager, so that a program gets to save its work or ask
// whether to.
func (d *x11) WindowAction(id, action string) error {
	var msg string
	switch action {
	case "activate":
		msg = "_NET_ACTIVE_WINDOW"
	case "close":
		msg = "_NET_CLOSE_WINDOW"
	default:
		return fmt.Errorf("unknown window action %q: activate or close", action)
	}
	n, err := parseWindowID(id)
	if err != nil {
		return err
	}
	win := xproto.Window(n)
	return d.with(func(s *xsession) error {
		found := false
		for _, w := range s.windowIDs("_NET_CLIENT_LIST") {
			found = found || w == win
		}
		if !found {
			return errors.New("no such window; list the windows again")
		}
		a, err := s.atom(msg)
		if err != nil {
			return err
		}
		// Source indication 2 says a pager or taskbar is asking, which window
		// managers honour without the focus-stealing checks they put an
		// application's own request through.
		data := []uint32{0, 2, 0, 0, 0} // close: timestamp, source
		if msg == "_NET_ACTIVE_WINDOW" {
			data = []uint32{2, 0, 0, 0, 0} // activate: source, timestamp, the active window
		}
		ev := xproto.ClientMessageEvent{
			Format: 32,
			Window: win,
			Type:   a,
			Data:   xproto.ClientMessageDataUnionData32New(data),
		}
		mask := uint32(xproto.EventMaskSubstructureRedirect | xproto.EventMaskSubstructureNotify)
		return xproto.SendEventChecked(s.c, false, s.root, mask, string(ev.Bytes())).Check()
	})
}
