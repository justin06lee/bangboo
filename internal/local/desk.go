package local

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/justin06lee/bangboo/internal/desk"
	"github.com/justin06lee/hollow/api"
	"github.com/justin06lee/hollow/client"
	xdraw "golang.org/x/image/draw"
)

// Role is who is at the desk. A person has all of it. An agent has what the
// user shared, and never a desk a person is using.
type Role int

const (
	Person Role = iota
	Agent
)

// Desk is the local machine as a desk.Desk.
type Desk struct {
	disp    Display
	role    Role
	state   State
	created time.Time
}

// Open is the local desk for a role. It fails where bangboo has no way to
// drive the desktop, and says why.
func Open(role Role) (*Desk, error) { return State{}.Open(role) }

// With is a local desk over a display of your own, which is how tests drive
// it without a screen.
func With(disp Display, role Role) *Desk { return State{}.With(disp, role) }

// Open is Open for a desk whose standing is kept in this State.
func (st State) Open(role Role) (*Desk, error) {
	disp, err := newDisplay(st)
	if err != nil {
		return nil, err
	}
	return st.With(disp, role), nil
}

// With is With for a desk whose standing is kept in this State.
func (st State) With(disp Display, role Role) *Desk {
	return &Desk{disp: disp, role: role, state: st, created: time.Now()}
}

func (d *Desk) Handle() string { return Host + "/" + ID }

type perm int

const (
	permScreen perm = iota
	permShell
	permFiles
)

// gate is the one place a call is allowed or refused. A person passes; an
// agent needs a live share that covers the part it is reaching for, and a
// desk nobody else is using when it means to change something.
func (d *Desk) gate(p perm, mutating bool) error {
	if d.role == Person {
		return nil
	}
	sh, ok := d.state.LoadShare()
	if !ok {
		return ErrNotShared
	}
	switch p {
	case permShell:
		if !sh.Shell {
			return errors.New("the user shared their desktop's screen but not commands: `bangboo local share --shell` allows shell")
		}
	case permFiles:
		if !sh.Files {
			return errors.New("the user shared their desktop's screen but not its files: `bangboo local share --files` allows file tools")
		}
	}
	if mutating && d.state.PersonHasIt() {
		return errPaused
	}
	return nil
}

func (d *Desk) Info(context.Context) (api.Desk, error) {
	if err := d.gate(permScreen, false); err != nil {
		return api.Desk{}, err
	}
	w, h, err := d.disp.Size()
	if err != nil {
		return api.Desk{}, err
	}
	return api.Desk{
		ID: ID, Name: ID, OS: runtime.GOOS, State: api.DeskReady,
		Width: w, Height: h, CPUs: runtime.NumCPU(),
		Created: d.created, LastUsed: time.Now(),
		Paused: d.state.PersonHasIt(),
	}, nil
}

func (d *Desk) Wait(ctx context.Context) (api.Desk, error) { return d.Info(ctx) }

// Close ends an agent's turn at the desktop: it is the agent saying it has
// finished, so the share ends with it. For a person it means nothing; the
// desktop does not go anywhere.
func (d *Desk) Close(context.Context) error {
	if d.role == Agent {
		return d.state.Unshare()
	}
	return nil
}

// ---- the screen -----------------------------------------------------------

// Capture is the screen as it is, for a live view. It is not gated: a person
// watching is the point of it, and an agent's Shoot goes through the gate.
func (d *Desk) Capture(cursor bool) (*image.RGBA, error) { return d.disp.Capture(cursor) }

// streamer is a display that can watch the screen as it changes, faster than
// a capture per frame (the Mac's, through ScreenCaptureKit).
type streamer interface {
	Stream(cursor bool) (*image.RGBA, error)
}

// Stream is the screen for a live view asking frame after frame: as Capture,
// but from a stream where the display has one. A frame it returns may be
// returned again while the screen is unchanged, and must not be changed.
func (d *Desk) Stream(cursor bool) (*image.RGBA, error) {
	if s, ok := d.disp.(streamer); ok {
		return s.Stream(cursor)
	}
	return d.disp.Capture(cursor)
}

// Ready is whether the screen can be seen and driven, for a check before
// anyone asks to: a picture taken and the pointer found, or, on a display
// that asks the person at the screen before sharing it (Wayland's portal),
// everything short of asking. The size is 0x0 when it isn't known yet.
func (d *Desk) Ready() (w, h int, err error) {
	if r, ok := d.disp.(readier); ok {
		return 0, 0, r.Ready()
	}
	if w, h, err = d.disp.Size(); err != nil {
		return 0, 0, err
	}
	if _, err = d.disp.Capture(false); err != nil {
		return 0, 0, err
	}
	if _, _, err = d.disp.Pointer(); err != nil {
		return 0, 0, err
	}
	return w, h, nil
}

// Waiting is why the screen can't be shown yet on a display that asks the
// person at it first: the question still on their screen, or their no. It
// asks nothing itself, so it is what a page wondering why its stream was
// refused can be told. Nil on any other display, or when nothing waits.
func (d *Desk) Waiting() error {
	if w, ok := d.disp.(waiter); ok {
		return w.Waiting()
	}
	return nil
}

// Size is the screen's size in logical pixels.
func (d *Desk) Size() (int, int, error) { return d.disp.Size() }

func (d *Desk) Shoot(ctx context.Context, o client.ShotOptions) (client.Shot, error) {
	if err := d.gate(permScreen, false); err != nil {
		return client.Shot{}, err
	}
	var (
		img *image.RGBA
		err error
	)
	if o.SettleMS > 0 {
		img, err = d.settle(ctx, o.SettleMS, !o.NoCursor)
	} else {
		img, err = d.disp.Capture(!o.NoCursor)
	}
	if err != nil {
		return client.Shot{}, err
	}
	b := img.Bounds()
	sh := client.Shot{ScreenW: b.Dx(), ScreenH: b.Dy()}

	var out image.Image = img
	if o.W > 0 && o.H > 0 {
		r := image.Rect(o.X, o.Y, o.X+o.W, o.Y+o.H).Intersect(b)
		if r.Empty() {
			return client.Shot{}, fmt.Errorf("that region is off the screen (%dx%d)", b.Dx(), b.Dy())
		}
		out = img.SubImage(r)
	}
	if o.FitW > 0 && o.FitH > 0 {
		out = fit(out, o.FitW, o.FitH)
	}
	ob := out.Bounds()
	sh.ImageW, sh.ImageH = ob.Dx(), ob.Dy()

	var buf bytes.Buffer
	if strings.EqualFold(o.Format, "jpeg") || strings.EqualFold(o.Format, "jpg") {
		q := o.Quality
		if q <= 0 || q > 100 {
			q = 80
		}
		if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: q}); err != nil {
			return client.Shot{}, err
		}
		sh.MIME = "image/jpeg"
	} else {
		if err := png.Encode(&buf, out); err != nil {
			return client.Shot{}, err
		}
		sh.MIME = "image/png"
	}
	sh.Data = buf.Bytes()
	return sh, nil
}

// fit scales an image down to sit inside w x h, keeping its shape. It never
// scales up.
func fit(src image.Image, w, h int) image.Image {
	b := src.Bounds()
	if b.Dx() <= w && b.Dy() <= h {
		return src
	}
	k := min(float64(w)/float64(b.Dx()), float64(h)/float64(b.Dy()))
	nw, nh := max(1, int(float64(b.Dx())*k)), max(1, int(float64(b.Dy())*k))
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, b, xdraw.Src, nil)
	return dst
}

// settle takes a screenshot once the screen has stopped changing, or after
// ms milliseconds, whichever is first. A screen with a clock on it never
// stops entirely, so "stopped" is a fraction of a percent of the pixels.
func (d *Desk) settle(ctx context.Context, ms int, cursor bool) (*image.RGBA, error) {
	deadline := time.Now().Add(time.Duration(ms) * time.Millisecond)
	prev, err := d.disp.Capture(cursor)
	if err != nil {
		return nil, err
	}
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return prev, nil
		case <-time.After(120 * time.Millisecond):
		}
		cur, err := d.disp.Capture(cursor)
		if err != nil {
			return prev, nil
		}
		if changedFraction(prev, cur) < 0.0015 {
			return cur, nil
		}
		prev = cur
	}
	return prev, nil
}

func changedFraction(a, b *image.RGBA) float64 {
	if a.Bounds() != b.Bounds() {
		return 1
	}
	n, diff := len(a.Pix)/4, 0
	for i := 0; i < len(a.Pix); i += 4 {
		if a.Pix[i] != b.Pix[i] || a.Pix[i+1] != b.Pix[i+1] || a.Pix[i+2] != b.Pix[i+2] {
			diff++
		}
	}
	if n == 0 {
		return 0
	}
	return float64(diff) / float64(n)
}

func (d *Desk) Cursor(context.Context) (api.Cursor, error) {
	if err := d.gate(permScreen, false); err != nil {
		return api.Cursor{}, err
	}
	x, y, err := d.disp.Pointer()
	return api.Cursor{X: x, Y: y}, err
}

// ---- input ----------------------------------------------------------------

// A secret placeholder is filled in by a hollow host; the desktop has no
// vault, so typing one would put the braces into someone's real document.
// \{{ is how a literal pair of braces is written, as everywhere else.
var placeholder = regexp.MustCompile(`(^|[^\\])\{\{`)

func (d *Desk) Input(ctx context.Context, in api.Input) error {
	if err := d.gate(permScreen, true); err != nil {
		return err
	}
	return d.input(ctx, in)
}

func (d *Desk) input(ctx context.Context, in api.Input) error {
	btn, err := button(in.Button)
	if err != nil {
		return err
	}
	moveTo := func(x, y *int) error {
		if x == nil && y == nil {
			return nil
		}
		if x == nil || y == nil {
			return errors.New("x and y go together")
		}
		return d.disp.MoveTo(*x, *y)
	}
	needXY := func() error {
		if in.X == nil || in.Y == nil {
			return fmt.Errorf("%s needs x and y", in.Action)
		}
		return nil
	}
	mods := strings.Join(strings.FieldsFunc(in.Modifiers, func(r rune) bool { return r == ' ' || r == '+' }), "+")
	withMods := func(f func() error) error {
		if mods == "" {
			return f()
		}
		if err := d.disp.KeyDown(mods); err != nil {
			return err
		}
		err := f()
		if uerr := d.disp.KeyUp(mods); err == nil {
			err = uerr
		}
		return err
	}
	click := func(times int) error {
		return withMods(func() error {
			for i := 0; i < times; i++ {
				if i > 0 {
					if err := sleep(ctx, 60*time.Millisecond); err != nil {
						return err
					}
				}
				if err := d.disp.Button(btn, true); err != nil {
					return err
				}
				if err := d.disp.Button(btn, false); err != nil {
					return err
				}
			}
			return nil
		})
	}

	switch in.Action {
	case api.InputMove:
		if err := needXY(); err != nil {
			return err
		}
		return moveTo(in.X, in.Y)
	case api.InputClick, api.InputDblClick, api.InputTripleClick:
		if err := moveTo(in.X, in.Y); err != nil {
			return err
		}
		n := map[string]int{api.InputClick: 1, api.InputDblClick: 2, api.InputTripleClick: 3}[in.Action]
		return click(n)
	case api.InputDown:
		if err := moveTo(in.X, in.Y); err != nil {
			return err
		}
		return d.disp.Button(btn, true)
	case api.InputUp:
		if err := moveTo(in.X, in.Y); err != nil {
			return err
		}
		return d.disp.Button(btn, false)
	case api.InputScroll:
		if in.DX == 0 && in.DY == 0 {
			return errors.New("scroll needs dx or dy")
		}
		if err := moveTo(in.X, in.Y); err != nil {
			return err
		}
		return withMods(func() error { return d.disp.Scroll(in.DX, in.DY) })
	case api.InputType:
		if in.Text == "" {
			return errors.New("type needs text")
		}
		if placeholder.MatchString(in.Text) {
			return errors.New("secret placeholders like {{github}} are filled in by a hollow host, and the user's own desktop has none; ask the user to type it, or write \\{{ for literal braces")
		}
		return d.disp.Type(strings.ReplaceAll(in.Text, `\{{`, "{{"))
	case api.InputKey:
		chords := strings.Fields(in.Keys)
		if len(chords) == 0 {
			return errors.New("key needs keys, such as ctrl+l or Return")
		}
		for _, c := range chords {
			if err := d.disp.KeyDown(c); err != nil {
				return err
			}
			if err := d.disp.KeyUp(c); err != nil {
				return err
			}
			if err := sleep(ctx, 40*time.Millisecond); err != nil {
				return err
			}
		}
		return nil
	case api.InputHold:
		chords := strings.Fields(in.Keys)
		if len(chords) == 0 {
			return errors.New("hold needs keys")
		}
		ms := min(max(in.DurationMS, 0), 30000)
		if ms == 0 {
			ms = 500
		}
		held := 0
		var herr error
		for _, c := range chords {
			if herr = d.disp.KeyDown(c); herr != nil {
				break
			}
			held++
		}
		if herr == nil {
			herr = sleep(ctx, time.Duration(ms)*time.Millisecond)
		}
		for i := held - 1; i >= 0; i-- {
			if err := d.disp.KeyUp(chords[i]); herr == nil {
				herr = err
			}
		}
		return herr
	case api.InputDrag:
		if err := needXY(); err != nil {
			return err
		}
		if in.ToX == nil || in.ToY == nil {
			return errors.New("drag needs to_x and to_y")
		}
		if err := moveTo(in.X, in.Y); err != nil {
			return err
		}
		// Moved in steps: a drag that jumps to its end is not seen as a drag
		// by a good share of toolkits.
		if err := d.disp.Button(btn, true); err != nil {
			return err
		}
		var derr error
		const steps = 8
		for i := 1; i <= steps && derr == nil; i++ {
			derr = sleep(ctx, 25*time.Millisecond)
			if derr == nil {
				derr = d.disp.MoveTo(*in.X+(*in.ToX-*in.X)*i/steps, *in.Y+(*in.ToY-*in.Y)*i/steps)
			}
		}
		if uerr := d.disp.Button(btn, false); derr == nil {
			derr = uerr
		}
		return derr
	}
	return fmt.Errorf("unknown input action %q", in.Action)
}

func button(b string) (Button, error) {
	switch strings.ToLower(b) {
	case "", "left", "1":
		return Left, nil
	case "middle", "2":
		return Middle, nil
	case "right", "3":
		return Right, nil
	}
	return 0, fmt.Errorf("unknown button %q: left, middle or right", b)
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// ---- commands and files ---------------------------------------------------

func (d *Desk) Exec(ctx context.Context, req api.Exec) (api.ExecResult, error) {
	if err := d.gate(permShell, true); err != nil {
		return api.ExecResult{}, err
	}
	var cmd *exec.Cmd
	if req.Shell {
		cmd = exec.Command("/bin/sh", "-c", req.Cmd)
	} else {
		cmd = exec.Command(req.Cmd, req.Args...)
	}
	cmd.Dir = req.Dir
	if cmd.Dir == "" {
		cmd.Dir, _ = os.UserHomeDir()
	} else {
		cmd.Dir = expand(cmd.Dir)
	}
	cmd.Env = append(os.Environ(), req.Env...)
	if req.Stdin != "" {
		cmd.Stdin = strings.NewReader(req.Stdin)
	}
	ownGroup(cmd)

	if req.Detach {
		if err := cmd.Start(); err != nil {
			return api.ExecResult{}, err
		}
		pid := cmd.Process.Pid
		go func() { _ = cmd.Wait() }()
		return api.ExecResult{PID: pid}, nil
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		return api.ExecResult{}, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	timeout := time.Duration(req.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	var res api.ExecResult
	select {
	case err := <-done:
		res.Code = exitCode(err)
	case <-time.After(timeout):
		killTree(cmd)
		<-done
		res.TimedOut, res.Code = true, -1
	case <-ctx.Done():
		killTree(cmd)
		<-done
		return api.ExecResult{}, ctx.Err()
	}
	res.Stdout, res.Stderr = stdout.String(), stderr.String()
	return res, nil
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

// expand makes a path mean what it means to the user: ~ is their home, and a
// relative path is under it, as it is on a VM desk.
func expand(p string) string {
	home, _ := os.UserHomeDir()
	switch {
	case p == "~":
		return home
	case strings.HasPrefix(p, "~/"):
		return filepath.Join(home, p[2:])
	case !filepath.IsAbs(p):
		return filepath.Join(home, p)
	}
	return p
}

func (d *Desk) GetFile(_ context.Context, path string) (io.ReadCloser, error) {
	if err := d.gate(permFiles, false); err != nil {
		return nil, err
	}
	return os.Open(expand(path))
}

func (d *Desk) PutFile(_ context.Context, path string, r io.Reader) error {
	if err := d.gate(permFiles, true); err != nil {
		return err
	}
	p := expand(path)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.Create(p)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// ---- windows and clipboard ------------------------------------------------

func (d *Desk) Windows(context.Context) ([]api.Window, error) {
	if err := d.gate(permScreen, false); err != nil {
		return nil, err
	}
	return d.disp.Windows()
}

func (d *Desk) WindowAction(_ context.Context, a api.WindowAction) error {
	if err := d.gate(permScreen, true); err != nil {
		return err
	}
	if a.Action != "activate" && a.Action != "close" {
		return fmt.Errorf("unknown window action %q: activate or close", a.Action)
	}
	return d.disp.WindowAction(a.ID, a.Action)
}

func (d *Desk) Clipboard(context.Context) (string, error) {
	if err := d.gate(permScreen, false); err != nil {
		return "", err
	}
	return d.disp.Clipboard()
}

func (d *Desk) SetClipboard(_ context.Context, text string) error {
	if err := d.gate(permScreen, true); err != nil {
		return err
	}
	return d.disp.SetClipboard(text)
}

// ---- what the desktop does not do yet -------------------------------------

var errNoRecord = errors.New("recording is not available on the user's own desktop yet; take screenshots with the computer tool")

func (d *Desk) RecordStart(context.Context, int) error { return errNoRecord }
func (d *Desk) RecordStop(context.Context) ([]byte, error) {
	return nil, errNoRecord
}

var errNoBrowser = errors.New("the browser tools drive the Chromium on a VM desk. On the user's own desktop use the computer tool: its screenshots and clicks work in whatever browser they have open")

func (d *Desk) BrowserOpen(context.Context, api.BrowserOpen) (api.BrowserResult, error) {
	return api.BrowserResult{}, errNoBrowser
}
func (d *Desk) BrowserRead(context.Context, api.BrowserRead) (api.BrowserState, error) {
	return api.BrowserState{}, errNoBrowser
}
func (d *Desk) BrowserClick(context.Context, api.BrowserClick) (api.BrowserResult, error) {
	return api.BrowserResult{}, errNoBrowser
}
func (d *Desk) BrowserType(context.Context, api.BrowserType) (api.BrowserResult, error) {
	return api.BrowserResult{}, errNoBrowser
}
func (d *Desk) BrowserEval(context.Context, string) (json.RawMessage, error) {
	return nil, errNoBrowser
}

var _ desk.Desk = (*Desk)(nil)
