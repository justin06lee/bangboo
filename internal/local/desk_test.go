package local

import (
	"context"
	"errors"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/justin06lee/hollow/api"
	"github.com/justin06lee/hollow/client"
)

// fake is a display that draws nothing real and remembers what it was asked.
type fake struct {
	mu    sync.Mutex
	calls []string
	w, h  int
	px    color.RGBA
	clip  string
}

func newFake() *fake { return &fake{w: 400, h: 300, px: color.RGBA{10, 20, 30, 255}} }

func (f *fake) log(s string) {
	f.mu.Lock()
	f.calls = append(f.calls, s)
	f.mu.Unlock()
}

func (f *fake) got() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, ";")
}

func (f *fake) Size() (int, int, error) { return f.w, f.h, nil }
func (f *fake) Capture(bool) (*image.RGBA, error) {
	img := image.NewRGBA(image.Rect(0, 0, f.w, f.h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = f.px.R, f.px.G, f.px.B, 255
	}
	return img, nil
}
func (f *fake) Pointer() (int, int, error) { return 7, 9, nil }
func (f *fake) MoveTo(x, y int) error      { f.log("move " + itoa(x) + "," + itoa(y)); return nil }
func (f *fake) Button(b Button, down bool) error {
	s := "up"
	if down {
		s = "down"
	}
	f.log(s + itoa(int(b)))
	return nil
}
func (f *fake) Scroll(dx, dy int) error { f.log("scroll " + itoa(dx) + "," + itoa(dy)); return nil }
func (f *fake) KeyDown(c string) error  { f.log("kd " + c); return nil }
func (f *fake) KeyUp(c string) error    { f.log("ku " + c); return nil }
func (f *fake) Type(t string) error     { f.log("type " + t); return nil }
func (f *fake) Windows() ([]api.Window, error) {
	return []api.Window{{ID: "1", Title: "term", Width: 10, Height: 10}}, nil
}
func (f *fake) WindowAction(id, a string) error { f.log("win " + a + " " + id); return nil }
func (f *fake) Clipboard() (string, error)      { return f.clip, nil }
func (f *fake) SetClipboard(t string) error     { f.clip = t; return nil }

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	if neg {
		b = append([]byte{'-'}, b...)
	}
	return string(b)
}

func p(n int) *int { return &n }

// home isolates the state directory and the home directory.
func home(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("BANGBOO_HOME", filepath.Join(dir, "bangboo"))
	t.Setenv("HOME", dir)
	return dir
}

func share(t *testing.T, s Share) {
	t.Helper()
	if s.Until.IsZero() {
		s.Until = time.Now().Add(time.Hour)
	}
	if err := SaveShare(s); err != nil {
		t.Fatal(err)
	}
}

func TestAgentNeedsAShare(t *testing.T) {
	home(t)
	d := With(newFake(), Agent)
	ctx := context.Background()

	if _, err := d.Shoot(ctx, client.ShotOptions{}); !errors.Is(err, ErrNotShared) {
		t.Fatalf("Shoot without a share: %v, want ErrNotShared", err)
	}
	if err := d.Input(ctx, api.Input{Action: api.InputMove, X: p(1), Y: p(1)}); !errors.Is(err, ErrNotShared) {
		t.Fatalf("Input without a share: %v", err)
	}

	share(t, Share{})
	if _, err := d.Shoot(ctx, client.ShotOptions{}); err != nil {
		t.Fatalf("Shoot with a share: %v", err)
	}

	// An expired share is no share.
	if err := os.WriteFile(State{}.sharePath(), []byte(`{"until":"2000-01-01T00:00:00Z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Info(ctx); !errors.Is(err, ErrNotShared) {
		t.Fatalf("Info with an expired share: %v", err)
	}
}

func TestAPersonNeedsNoShare(t *testing.T) {
	home(t)
	d := With(newFake(), Person)
	if err := d.Input(context.Background(), api.Input{Action: api.InputMove, X: p(3), Y: p(4)}); err != nil {
		t.Fatal(err)
	}
}

func TestShellAndFilesAreSeparateConsent(t *testing.T) {
	home(t)
	share(t, Share{})
	d := With(newFake(), Agent)
	ctx := context.Background()

	if _, err := d.Exec(ctx, api.Exec{Cmd: "true", Shell: true}); err == nil || !strings.Contains(err.Error(), "--shell") {
		t.Fatalf("Exec on a screen-only share: %v", err)
	}
	if _, err := d.GetFile(ctx, "x"); err == nil || !strings.Contains(err.Error(), "--files") {
		t.Fatalf("GetFile on a screen-only share: %v", err)
	}

	share(t, Share{Shell: true, Files: true})
	res, err := d.Exec(ctx, api.Exec{Cmd: "echo hi", Shell: true})
	if err != nil || strings.TrimSpace(res.Stdout) != "hi" || res.Code != 0 {
		t.Fatalf("Exec: %+v, %v", res, err)
	}
}

func TestAPersonUsingTheDeskPausesAgents(t *testing.T) {
	home(t)
	share(t, Share{})
	d := With(newFake(), Agent)
	ctx := context.Background()

	if err := Claim(); err != nil {
		t.Fatal(err)
	}
	if err := d.Input(ctx, api.Input{Action: api.InputMove, X: p(1), Y: p(1)}); !errors.Is(err, errPaused) {
		t.Fatalf("Input while a person has the desk: %v", err)
	}
	// Looking is still allowed, as on a VM desk.
	if _, err := d.Shoot(ctx, client.ShotOptions{}); err != nil {
		t.Fatalf("Shoot while a person has the desk: %v", err)
	}
	if info, _ := d.Info(ctx); !info.Paused {
		t.Fatal("Info does not say the person has it")
	}

	if err := Release(); err != nil {
		t.Fatal(err)
	}
	if err := d.Input(ctx, api.Input{Action: api.InputMove, X: p(1), Y: p(1)}); err != nil {
		t.Fatalf("Input after Release: %v", err)
	}

	// A person who stopped a minute ago has stopped.
	if err := Claim(); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * personWindow)
	if err := os.Chtimes(State{}.personPath(), old, old); err != nil {
		t.Fatal(err)
	}
	if PersonHasIt() {
		t.Fatal("a claim from two minutes ago still holds")
	}
}

func TestClosingEndsTheShare(t *testing.T) {
	home(t)
	share(t, Share{})
	if err := With(newFake(), Person).Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := LoadShare(); !ok {
		t.Fatal("a person closing the desk ended the agent's share")
	}
	if err := With(newFake(), Agent).Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := LoadShare(); ok {
		t.Fatal("the agent closed the desk and the share stayed")
	}
}

func TestInputBecomesDisplayCalls(t *testing.T) {
	home(t)
	cases := []struct {
		name string
		in   api.Input
		want string
	}{
		{"click", api.Input{Action: api.InputClick, X: p(5), Y: p(6)}, "move 5,6;down1;up1"},
		{"right click", api.Input{Action: api.InputClick, X: p(5), Y: p(6), Button: "right"}, "move 5,6;down3;up3"},
		{"double", api.Input{Action: api.InputDblClick, X: p(1), Y: p(2)}, "move 1,2;down1;up1;down1;up1"},
		{"triple", api.Input{Action: api.InputTripleClick}, "down1;up1;down1;up1;down1;up1"},
		{"shift click", api.Input{Action: api.InputClick, X: p(1), Y: p(1), Modifiers: "shift"}, "move 1,1;kd shift;down1;up1;ku shift"},
		{"ctrl+shift click", api.Input{Action: api.InputClick, Modifiers: "ctrl+shift"}, "kd ctrl+shift;down1;up1;ku ctrl+shift"},
		{"scroll", api.Input{Action: api.InputScroll, X: p(9), Y: p(9), DY: 3}, "move 9,9;scroll 0,3"},
		{"ctrl scroll", api.Input{Action: api.InputScroll, DY: -1, Modifiers: "ctrl"}, "kd ctrl;scroll 0,-1;ku ctrl"},
		{"type", api.Input{Action: api.InputType, Text: "hello"}, "type hello"},
		{"literal braces", api.Input{Action: api.InputType, Text: `a \{{ b`}, "type a {{ b"},
		{"keys", api.Input{Action: api.InputKey, Keys: "ctrl+l Return"}, "kd ctrl+l;ku ctrl+l;kd Return;ku Return"},
		{"hold", api.Input{Action: api.InputHold, Keys: "shift a", DurationMS: 10}, "kd shift;kd a;ku a;ku shift"},
		{"down", api.Input{Action: api.InputDown, X: p(4), Y: p(4)}, "move 4,4;down1"},
		{"up", api.Input{Action: api.InputUp}, "up1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFake()
			if err := With(f, Person).Input(context.Background(), c.in); err != nil {
				t.Fatal(err)
			}
			if got := f.got(); got != c.want {
				t.Fatalf("calls\n got  %s\n want %s", got, c.want)
			}
		})
	}
}

func TestDragMovesInStepsAndLetsGo(t *testing.T) {
	f := newFake()
	err := With(f, Person).Input(context.Background(), api.Input{Action: api.InputDrag, X: p(0), Y: p(0), ToX: p(80), ToY: p(40)})
	if err != nil {
		t.Fatal(err)
	}
	calls := strings.Split(f.got(), ";")
	if calls[0] != "move 0,0" || calls[1] != "down1" || calls[len(calls)-1] != "up1" || calls[len(calls)-2] != "move 80,40" {
		t.Fatalf("drag: %v", calls)
	}
	if moves := strings.Count(f.got(), "move"); moves < 4 {
		t.Fatalf("a drag of %d moves is a jump, not a drag", moves)
	}
}

func TestHeldModifiersAreReleasedOnAFailedClick(t *testing.T) {
	f := &failingButton{fake: newFake()}
	err := With(f, Person).Input(context.Background(), api.Input{Action: api.InputClick, Modifiers: "shift"})
	if err == nil {
		t.Fatal("expected the click to fail")
	}
	if !strings.HasSuffix(f.got(), "ku shift") {
		t.Fatalf("shift was left down: %s", f.got())
	}
}

type failingButton struct{ *fake }

func (f *failingButton) Button(Button, bool) error { return errors.New("no mouse") }

func TestInputRefusals(t *testing.T) {
	d := With(newFake(), Person)
	ctx := context.Background()
	bad := map[string]api.Input{
		"placeholder":        {Action: api.InputType, Text: "{{github}}"},
		"placeholder inside": {Action: api.InputType, Text: "user: {{github.username}}"},
		"empty type":         {Action: api.InputType},
		"empty key":          {Action: api.InputKey, Keys: "  "},
		"move without xy":    {Action: api.InputMove},
		"half a point":       {Action: api.InputClick, X: p(1)},
		"drag without end":   {Action: api.InputDrag, X: p(1), Y: p(1)},
		"scroll nothing":     {Action: api.InputScroll},
		"bad button":         {Action: api.InputClick, Button: "side"},
		"unknown":            {Action: "wiggle"},
	}
	for name, in := range bad {
		if err := d.Input(ctx, in); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestShoot(t *testing.T) {
	home(t)
	f := newFake()
	d := With(f, Person)
	ctx := context.Background()

	sh, err := d.Shoot(ctx, client.ShotOptions{})
	if err != nil || sh.ScreenW != 400 || sh.ScreenH != 300 || sh.ImageW != 400 || sh.MIME != "image/png" || len(sh.Data) == 0 {
		t.Fatalf("plain shot: %+v, %v", sh, err)
	}
	sh, err = d.Shoot(ctx, client.ShotOptions{FitW: 200, FitH: 200})
	if err != nil || sh.ImageW != 200 || sh.ImageH != 150 || sh.ScreenW != 400 {
		t.Fatalf("fitted shot: %+v, %v", sh, err)
	}
	sh, err = d.Shoot(ctx, client.ShotOptions{FitW: 4000, FitH: 4000})
	if err != nil || sh.ImageW != 400 {
		t.Fatalf("a fit box bigger than the screen scaled up: %+v, %v", sh, err)
	}
	sh, err = d.Shoot(ctx, client.ShotOptions{X: 100, Y: 50, W: 80, H: 40, Format: "jpeg"})
	if err != nil || sh.ImageW != 80 || sh.ImageH != 40 || sh.MIME != "image/jpeg" {
		t.Fatalf("region shot: %+v, %v", sh, err)
	}
	if _, err = d.Shoot(ctx, client.ShotOptions{X: 900, Y: 900, W: 10, H: 10}); err == nil {
		t.Fatal("a region off the screen was accepted")
	}
	// A screen that does not change settles at once.
	start := time.Now()
	if _, err = d.Shoot(ctx, client.ShotOptions{SettleMS: 5000}); err != nil || time.Since(start) > 2*time.Second {
		t.Fatalf("settle on a still screen took %s, %v", time.Since(start), err)
	}
}

func TestFilesAreUnderHome(t *testing.T) {
	dir := home(t)
	d := With(newFake(), Person)
	ctx := context.Background()

	if err := d.PutFile(ctx, "notes/a.txt", strings.NewReader("hello")); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "notes", "a.txt")); err != nil || string(b) != "hello" {
		t.Fatalf("relative path: %q, %v", b, err)
	}
	rc, err := d.GetFile(ctx, "~/notes/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	rc.Close()
	res, err := d.Exec(ctx, api.Exec{Cmd: "pwd", Shell: true})
	if err != nil || strings.TrimSpace(res.Stdout) != strings.TrimSpace(realpath(t, dir)) {
		t.Fatalf("a command starts in the home directory: %q, %v", res.Stdout, err)
	}
}

func realpath(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestExecTimeoutAndDetach(t *testing.T) {
	d := With(newFake(), Person)
	ctx := context.Background()

	start := time.Now()
	res, err := d.Exec(ctx, api.Exec{Cmd: "sleep 30", Shell: true, TimeoutMS: 200})
	if err != nil || !res.TimedOut || time.Since(start) > 5*time.Second {
		t.Fatalf("timeout: %+v after %s, %v", res, time.Since(start), err)
	}
	res, err = d.Exec(ctx, api.Exec{Cmd: "sh", Args: []string{"-c", "exit 3"}})
	if err != nil || res.Code != 3 {
		t.Fatalf("exit code: %+v, %v", res, err)
	}
	res, err = d.Exec(ctx, api.Exec{Cmd: "sleep 0.1", Shell: true, Detach: true})
	if err != nil || res.PID == 0 {
		t.Fatalf("detach: %+v, %v", res, err)
	}
}

func TestWhatTheDesktopDoesNotDo(t *testing.T) {
	d := With(newFake(), Person)
	ctx := context.Background()
	if _, err := d.BrowserOpen(ctx, api.BrowserOpen{URL: "example.com"}); err == nil || !strings.Contains(err.Error(), "computer tool") {
		t.Fatalf("browser: %v", err)
	}
	if err := d.RecordStart(ctx, 10); err == nil {
		t.Fatal("recording is not built")
	}
}

func TestWindowsAndClipboardPassThrough(t *testing.T) {
	f := newFake()
	d := With(f, Person)
	ctx := context.Background()
	if ws, err := d.Windows(ctx); err != nil || len(ws) != 1 {
		t.Fatalf("windows: %v, %v", ws, err)
	}
	if err := d.WindowAction(ctx, api.WindowAction{ID: "1", Action: "close"}); err != nil || f.got() != "win close 1" {
		t.Fatalf("window action: %q, %v", f.got(), err)
	}
	if err := d.WindowAction(ctx, api.WindowAction{ID: "1", Action: "explode"}); err == nil {
		t.Fatal("an unknown window action was accepted")
	}
	if err := d.SetClipboard(ctx, "héllo"); err != nil {
		t.Fatal(err)
	}
	if got, _ := d.Clipboard(ctx); got != "héllo" {
		t.Fatalf("clipboard: %q", got)
	}
}
