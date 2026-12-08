package local

// The portal itself, over D-Bus: org.freedesktop.portal.RemoteDesktop with
// ScreenCast sharing its session (xdg-desktop-portal's documentation calls
// this a remote desktop session with a screen cast). Each session has a
// connection of its own, so ending it ends everything the portal gave it.
//
// A portal call that asks for something does not answer in its reply: it
// names a Request object, and the answer comes later as that object's
// Response signal, after the person at the screen has said yes or no. The
// request's path is known before the call (it is made of this connection's
// name and a token of our choosing), so the answer is listened for first and
// cannot be missed.

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/godbus/dbus/v5"
)

const (
	portalName    = "org.freedesktop.portal.Desktop"
	portalPath    = dbus.ObjectPath("/org/freedesktop/portal/desktop")
	ifRemote      = "org.freedesktop.portal.RemoteDesktop"
	ifCast        = "org.freedesktop.portal.ScreenCast"
	ifRequest     = "org.freedesktop.portal.Request"
	ifSession     = "org.freedesktop.portal.Session"
	ifProperties  = "org.freedesktop.DBus.Properties"
	devKeyboard   = uint32(1)
	devPointer    = uint32(2)
	sourceMonitor = uint32(1)
	cursorHidden  = uint32(1)
	cursorEmbed   = uint32(2)
	// persist mode 2: the answer holds until the person revokes it
	persistUntilRevoked = uint32(2)
)

var errNoPortal = errors.New("this desktop has no screen-sharing portal: install xdg-desktop-portal with the backend for the desktop (xdg-desktop-portal-kde, -gnome or -wlr), then log out and back in")

// dbusPortal is the desktop's portal on the session bus.
type dbusPortal struct{}

// dbusReady is whether the portal has both interfaces, asked without opening
// a session; then whether GStreamer can read its stream.
func dbusReady() error {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return fmt.Errorf("could not reach the desktop's session bus: %w", err)
	}
	defer conn.Close()
	obj := conn.Object(portalName, portalPath)
	for _, iface := range []string{ifRemote, ifCast} {
		var v dbus.Variant
		if err := obj.Call(ifProperties+".Get", 0, iface, "version").Store(&v); err != nil {
			return errNoPortal
		}
	}
	return gstReady()
}

func (dbusPortal) open(token string) (portalSession, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, fmt.Errorf("could not reach the desktop's session bus: %w", err)
	}
	if !conn.SupportsUnixFDs() {
		conn.Close()
		return nil, errors.New("the session bus can't pass file descriptors, which the screen's stream needs")
	}
	s := &dbusSession{
		conn:    conn,
		obj:     conn.Object(portalName, portalPath),
		sender:  strings.ReplaceAll(strings.TrimPrefix(conn.Names()[0], ":"), ".", "_"),
		waiting: map[dbus.ObjectPath]chan portalAnswer{},
		ended:   make(chan struct{}),
	}
	if err := s.listen(); err != nil {
		conn.Close()
		return nil, err
	}
	if err := s.start(token); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

type portalAnswer struct {
	code    uint32
	results map[string]dbus.Variant
}

type dbusSession struct {
	conn   *dbus.Conn
	obj    dbus.BusObject
	sender string

	handle dbus.ObjectPath
	st     portalStream
	token  string

	mu      sync.Mutex
	waiting map[dbus.ObjectPath]chan portalAnswer
	ended   chan struct{}
	once    sync.Once
}

// listen hands each Response to whoever waits on its request, and ends the
// session when the portal closes it or the connection goes.
func (s *dbusSession) listen() error {
	for _, m := range [][]dbus.MatchOption{
		{dbus.WithMatchInterface(ifRequest), dbus.WithMatchMember("Response")},
		{dbus.WithMatchInterface(ifSession), dbus.WithMatchMember("Closed")},
	} {
		if err := s.conn.AddMatchSignal(m...); err != nil {
			return fmt.Errorf("could not listen to the screen-sharing portal: %w", err)
		}
	}
	sigs := make(chan *dbus.Signal, 16)
	s.conn.Signal(sigs)
	go func() {
		for {
			select {
			case sig, ok := <-sigs:
				if !ok {
					s.end()
					return
				}
				s.signal(sig)
			case <-s.conn.Context().Done():
				s.end()
				return
			}
		}
	}()
	return nil
}

func (s *dbusSession) signal(sig *dbus.Signal) {
	switch sig.Name {
	case ifRequest + ".Response":
		a, ok := parseResponse(sig.Body)
		if !ok {
			return
		}
		s.mu.Lock()
		ch := s.waiting[sig.Path]
		s.mu.Unlock()
		if ch != nil {
			select {
			case ch <- a:
			default:
			}
		}
	case ifSession + ".Closed":
		s.mu.Lock()
		ours := s.handle != "" && sig.Path == s.handle
		s.mu.Unlock()
		if ours {
			s.end()
		}
	}
}

func parseResponse(body []any) (portalAnswer, bool) {
	if len(body) != 2 {
		return portalAnswer{}, false
	}
	code, ok1 := body[0].(uint32)
	results, ok2 := body[1].(map[string]dbus.Variant)
	return portalAnswer{code: code, results: results}, ok1 && ok2
}

func handleToken() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "bangboo_" + hex.EncodeToString(b)
}

// request makes a portal call that answers through a Request, and waits for
// the answer, however long the person at the screen takes to give it.
func (s *dbusSession) request(method string, opts map[string]dbus.Variant, args ...any) (map[string]dbus.Variant, error) {
	tok := handleToken()
	opts["handle_token"] = dbus.MakeVariant(tok)
	path := dbus.ObjectPath("/org/freedesktop/portal/desktop/request/" + s.sender + "/" + tok)
	ch := make(chan portalAnswer, 1)
	s.mu.Lock()
	s.waiting[path] = ch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.waiting, path)
		s.mu.Unlock()
	}()
	var handle dbus.ObjectPath
	if err := s.obj.Call(method, 0, append(args, opts)...).Store(&handle); err != nil {
		return nil, fmt.Errorf("the screen-sharing portal: %s: %w", method[strings.LastIndexByte(method, '.')+1:], err)
	}
	if handle != path { // a portal older than handle_token names its own
		s.mu.Lock()
		s.waiting[handle] = ch
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			delete(s.waiting, handle)
			s.mu.Unlock()
		}()
	}
	select {
	case a := <-ch:
		switch a.code {
		case 0:
			return a.results, nil
		case 1:
			return nil, errRefused
		default:
			return nil, fmt.Errorf("the screen-sharing portal ended the request (%s)", method[strings.LastIndexByte(method, '.')+1:])
		}
	case <-s.ended:
		return nil, errors.New("the screen-sharing session ended before it began")
	}
}

// start is the whole conversation: a session, the keyboard and pointer, the
// screen, and Start, which is where the person at the screen is asked —
// unless token is one they already said yes to.
func (s *dbusSession) start(token string) error {
	res, err := s.request(ifRemote+".CreateSession", map[string]dbus.Variant{
		"session_handle_token": dbus.MakeVariant(handleToken()),
	})
	if err != nil {
		return err
	}
	handle := sessionHandle(res["session_handle"])
	s.mu.Lock()
	s.handle = handle
	s.mu.Unlock()
	if s.handle == "" {
		return errors.New("the screen-sharing portal made no session")
	}

	devices := map[string]dbus.Variant{
		"types":        dbus.MakeVariant(devKeyboard | devPointer),
		"persist_mode": dbus.MakeVariant(persistUntilRevoked),
	}
	if token != "" {
		devices["restore_token"] = dbus.MakeVariant(token)
	}
	if _, err := s.request(ifRemote+".SelectDevices", devices, s.handle); err != nil {
		return err
	}

	cursor := cursorEmbed
	var modes dbus.Variant
	if err := s.obj.Call(ifProperties+".Get", 0, ifCast, "AvailableCursorModes").Store(&modes); err == nil {
		if m, ok := modes.Value().(uint32); ok && m&cursorEmbed == 0 {
			cursor = cursorHidden
		}
	}
	if _, err := s.request(ifCast+".SelectSources", map[string]dbus.Variant{
		"types":       dbus.MakeVariant(sourceMonitor),
		"multiple":    dbus.MakeVariant(false),
		"cursor_mode": dbus.MakeVariant(cursor),
	}, s.handle); err != nil {
		return err
	}

	res, err = s.request(ifRemote+".Start", map[string]dbus.Variant{}, s.handle, "")
	if err != nil {
		return err
	}
	streams := parseStreams(res["streams"])
	if len(streams) == 0 {
		return errors.New("the screen-sharing portal shared no screen")
	}
	s.st = streams[0]
	if v, ok := res["restore_token"]; ok {
		s.token, _ = v.Value().(string)
	}
	if v, ok := res["devices"]; ok {
		if d, _ := v.Value().(uint32); d&devPointer == 0 {
			return errors.New("the screen was shared without the pointer and keyboard; allow remote control too")
		}
	}
	return nil
}

// sessionHandle is CreateSession's session_handle: an object path, which
// some portals send as a string.
func sessionHandle(v dbus.Variant) dbus.ObjectPath {
	switch h := v.Value().(type) {
	case dbus.ObjectPath:
		return h
	case string:
		return dbus.ObjectPath(h)
	}
	return ""
}

// parseStreams reads Start's streams, a(ua{sv}): each stream's PipeWire node
// and its properties, of which size (ii) is the one needed.
func parseStreams(v dbus.Variant) []portalStream {
	var out []portalStream
	list, ok := v.Value().([][]any)
	if !ok {
		return nil
	}
	for _, item := range list {
		if len(item) != 2 {
			continue
		}
		node, ok := item[0].(uint32)
		if !ok {
			continue
		}
		st := portalStream{node: node}
		if props, ok := item[1].(map[string]dbus.Variant); ok {
			if size, ok := props["size"]; ok {
				if wh, ok := size.Value().([]any); ok && len(wh) == 2 {
					w, _ := wh[0].(int32)
					h, _ := wh[1].(int32)
					st.w, st.h = int(w), int(h)
				}
			}
		}
		out = append(out, st)
	}
	return out
}

func (s *dbusSession) stream() portalStream { return s.st }
func (s *dbusSession) restoreToken() string { return s.token }

func (s *dbusSession) pipewire() (*os.File, error) {
	var fd dbus.UnixFD
	if err := s.obj.Call(ifCast+".OpenPipeWireRemote", 0, s.handle, map[string]dbus.Variant{}).Store(&fd); err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), "pipewire-remote"), nil
}

func (s *dbusSession) notify(method string, args ...any) error {
	all := append([]any{s.handle, map[string]dbus.Variant{}}, args...)
	if err := s.obj.Call(ifRemote+"."+method, 0, all...).Err; err != nil {
		return fmt.Errorf("the screen-sharing portal: %s: %w", method, err)
	}
	return nil
}

func (s *dbusSession) motion(x, y float64) error {
	return s.notify("NotifyPointerMotionAbsolute", s.st.node, x, y)
}

func (s *dbusSession) button(code int32, down bool) error {
	return s.notify("NotifyPointerButton", code, pressed(down))
}

func (s *dbusSession) axis(horizontal bool, steps int32) error {
	axis := uint32(0)
	if horizontal {
		axis = 1
	}
	return s.notify("NotifyPointerAxisDiscrete", axis, steps)
}

func (s *dbusSession) keysym(sym uint32, down bool) error {
	return s.notify("NotifyKeyboardKeysym", int32(sym), pressed(down))
}

func pressed(down bool) uint32 {
	if down {
		return 1
	}
	return 0
}

func (s *dbusSession) done() <-chan struct{} { return s.ended }

func (s *dbusSession) end() { s.once.Do(func() { close(s.ended) }) }

func (s *dbusSession) close() {
	if s.handle != "" {
		_ = s.conn.Object(portalName, s.handle).Call(ifSession+".Close", 0).Err
	}
	s.end()
	_ = s.conn.Close()
}
