package local

// The Wayland screen's picture, and its clipboard: what other programs do for
// the Wayland backend, as x11_tools.go is for X11.
//
// The portal hands over a PipeWire stream. Reading one takes a PipeWire
// client — buffers negotiated, shared memory mapped, the graph's clock kept —
// which GStreamer's pipewiresrc is, and has been for every desktop's screen
// recorder; so it is run as a program, as xdotool is, and its frames come
// back down a pipe as plain RGBA at the size input is given in.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// errNoGStreamer and errNoPipewiresrc say what to install, the way the X11
// backend's do.
var (
	errNoGStreamer    = errors.New("showing a Wayland screen needs GStreamer and its PipeWire plugin, and GStreamer is not installed: install gstreamer and gst-plugin-pipewire (Arch), gstreamer1.0-tools and gstreamer1.0-pipewire (Debian, Ubuntu), or gstreamer1 and pipewire-gstreamer (Fedora)")
	errNoPipewiresrc  = errors.New("showing a Wayland screen needs GStreamer's PipeWire plugin, and it is not installed: install gst-plugin-pipewire (Arch), gstreamer1.0-pipewire (Debian, Ubuntu) or pipewire-gstreamer (Fedora)")
	errNoVideoconvert = errors.New("showing a Wayland screen needs GStreamer's base plugins, and they are not installed: install gst-plugins-base (Arch), gstreamer1.0-plugins-base (Debian, Ubuntu) or gstreamer1-plugins-base (Fedora)")
)

// waylandFPS is the most frames a second the pipeline passes on.
const waylandFPS = 30

// gstArgs is the pipeline: the stream from the PipeWire connection on fd 3,
// turned to RGBA at exactly w x h (the screen's logical size: a HiDPI screen
// is scaled down, as a Mac's is to points), no more than waylandFPS a second,
// written to fd 4. -q keeps gst-launch's own chatter off.
func gstArgs(node uint32, w, h int) []string {
	return []string{
		"-q",
		"pipewiresrc", "fd=3", "path=" + strconv.FormatUint(uint64(node), 10), "do-timestamp=true",
		"!", "videoconvert",
		"!", "videoscale",
		"!", "videorate", "drop-only=true", "max-rate=" + strconv.Itoa(waylandFPS),
		"!", fmt.Sprintf("video/x-raw,format=RGBA,width=%d,height=%d,pixel-aspect-ratio=1/1", w, h),
		"!", "fdsink", "fd=4", "sync=false",
	}
}

// gstReady is whether GStreamer can read a portal's stream here.
func gstReady() error {
	if _, err := exec.LookPath("gst-launch-1.0"); err != nil {
		return errNoGStreamer
	}
	inspect, err := exec.LookPath("gst-inspect-1.0")
	if err != nil {
		return errNoGStreamer
	}
	for _, el := range []struct {
		name    string
		missing error
	}{{"pipewiresrc", errNoPipewiresrc}, {"videoconvert", errNoVideoconvert}} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := exec.CommandContext(ctx, inspect, "--exists", el.name).Run()
		cancel()
		if err != nil {
			return el.missing
		}
	}
	return nil
}

// gstFrames is a running pipeline and the newest frame it has written.
type gstFrames struct {
	cmd    *exec.Cmd
	out    *os.File
	said   *tail
	exited chan struct{}

	mu      sync.Mutex
	img     *image.RGBA
	seq     uint64
	err     error
	stopped bool
}

// startGst starts reading a session's stream.
func startGst(s portalSession, w, h int) (frameSource, error) {
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("the shared screen is %dx%d, which has nothing to show", w, h)
	}
	bin, err := exec.LookPath("gst-launch-1.0")
	if err != nil {
		return nil, errNoGStreamer
	}
	pw, err := s.pipewire()
	if err != nil {
		return nil, fmt.Errorf("could not connect to the screen's stream: %w", err)
	}
	defer pw.Close()
	return runFrames(exec.Command(bin, gstArgs(s.stream().node, w, h)...), pw, w, h)
}

// runFrames runs a pipeline that writes w x h RGBA frames to its fd 4, with
// extra as its fd 3, and keeps the newest of them.
func runFrames(cmd *exec.Cmd, extra *os.File, w, h int) (*gstFrames, error) {
	r, wr, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	g := &gstFrames{cmd: cmd, out: r, said: &tail{}, exited: make(chan struct{})}
	cmd.ExtraFiles = []*os.File{extra, wr}
	cmd.Stderr = g.said
	if err := cmd.Start(); err != nil {
		r.Close()
		wr.Close()
		return nil, err
	}
	wr.Close() // the child's now; the reader sees EOF when it exits
	go func() {
		_ = cmd.Wait()
		close(g.exited)
	}()
	go g.read(w, h)
	return g, nil
}

func (g *gstFrames) read(w, h int) {
	size := w * h * 4
	for {
		buf := make([]byte, size)
		if _, err := io.ReadFull(g.out, buf); err != nil {
			// the pipeline has ended; what it said is why
			select {
			case <-g.exited:
			case <-time.After(time.Second):
			}
			g.mu.Lock()
			if g.stopped {
				g.err = errFramesStopped
			} else {
				g.err = g.why(err)
			}
			g.mu.Unlock()
			return
		}
		// opaque: a desktop with nothing behind its windows sends them
		// transparent, which a JPEG would draw black
		for i := 3; i < size; i += 4 {
			buf[i] = 0xff
		}
		img := &image.RGBA{Pix: buf, Stride: w * 4, Rect: image.Rect(0, 0, w, h)}
		g.mu.Lock()
		g.img = img
		g.seq++
		g.mu.Unlock()
	}
}

// why is a pipeline's end in words: GStreamer's own when it gave some.
func (g *gstFrames) why(readErr error) error {
	said := g.said.String()
	switch {
	case strings.Contains(said, `no element "pipewiresrc"`):
		return errNoPipewiresrc
	case strings.Contains(said, `no element "videoconvert"`), strings.Contains(said, `no element "videoscale"`):
		return errNoVideoconvert
	case said != "":
		return fmt.Errorf("the screen's stream stopped: %s", lastLine(said))
	}
	return fmt.Errorf("the screen's stream stopped: %v", readErr)
}

func (g *gstFrames) newest() (*image.RGBA, uint64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.err != nil {
		return nil, g.seq, g.err
	}
	return g.img, g.seq, nil
}

// errFramesStopped is a pipeline stopped on purpose, by idling or by
// another caller giving up on its first frame.
var errFramesStopped = errors.New("the screen's stream was stopped; try again")

func (g *gstFrames) stop() {
	g.mu.Lock()
	g.stopped = true
	g.mu.Unlock()
	if g.cmd.Process != nil {
		_ = g.cmd.Process.Kill()
	}
	g.out.Close()
}

// tail keeps the last few KB a program said.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > 4096 {
		t.buf = t.buf[len(t.buf)-4096:]
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.buf))
}

// lastLine is the last line worth reading of what a program said.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return l
		}
	}
	return ""
}

// ---- the clipboard ---------------------------------------------------------

// clipboard is a desktop's clipboard, read and written.
type clipboard struct {
	read  func() (string, error)
	write func(string) error
}

// wlClipboard is wl-clipboard's wl-paste and wl-copy, which reach any
// compositor's clipboard. Without them there is none to reach
// (ErrNoClipboard), and the gateway types what would have been pasted.
func wlClipboard() clipboard {
	return clipboard{
		read: func() (string, error) {
			bin, err := exec.LookPath("wl-paste")
			if err != nil {
				return "", fmt.Errorf("%w: the clipboard on Wayland needs wl-clipboard (pacman -S wl-clipboard, apt install wl-clipboard, dnf install wl-clipboard)", ErrNoClipboard)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			out, err := exec.CommandContext(ctx, bin, "--no-newline").Output()
			if err != nil {
				// an empty clipboard is "Nothing is copied", exit 1
				if ee := (*exec.ExitError)(nil); errors.As(err, &ee) && bytes.Contains(ee.Stderr, []byte("Nothing is copied")) {
					return "", nil
				}
				return "", fmt.Errorf("wl-paste: %w", err)
			}
			return string(out), nil
		},
		write: func(text string) error {
			bin, err := exec.LookPath("wl-copy")
			if err != nil {
				return fmt.Errorf("%w: the clipboard on Wayland needs wl-clipboard (pacman -S wl-clipboard, apt install wl-clipboard, dnf install wl-clipboard)", ErrNoClipboard)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			// No pipe for its output: wl-copy leaves a process behind to serve
			// the clipboard, which would hold one open, and Run with it.
			cmd := exec.CommandContext(ctx, bin)
			cmd.Stdin = strings.NewReader(text)
			if err := cmd.Run(); err != nil {
				return fmt.Errorf("wl-copy: %w", err)
			}
			return nil
		},
	}
}
