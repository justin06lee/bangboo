package tools

import (
	"context"
	"encoding/json"
	goimage "image"
	"strings"
	"testing"
	"time"

	"github.com/justin06lee/bangboo/internal/desk"
	"github.com/justin06lee/bangboo/internal/hosts"
	"github.com/justin06lee/bangboo/internal/local"
	"github.com/justin06lee/hollow/api"
)

// fakeScreen is a 1000x600 desktop that records what was done to it.
type fakeScreen struct{ calls []string }

func (s *fakeScreen) Size() (int, int, error) { return 1000, 600, nil }
func (s *fakeScreen) Capture(bool) (*goimage.RGBA, error) {
	return goimage.NewRGBA(goimage.Rect(0, 0, 1000, 600)), nil
}
func (s *fakeScreen) Pointer() (int, int, error) { return 10, 20, nil }
func (s *fakeScreen) MoveTo(x, y int) error      { s.calls = append(s.calls, "move"); return nil }
func (s *fakeScreen) Button(b local.Button, down bool) error {
	if down {
		s.calls = append(s.calls, "down")
	}
	return nil
}
func (s *fakeScreen) Scroll(int, int) error             { return nil }
func (s *fakeScreen) KeyDown(string) error              { return nil }
func (s *fakeScreen) KeyUp(string) error                { return nil }
func (s *fakeScreen) Type(t string) error               { s.calls = append(s.calls, "type "+t); return nil }
func (s *fakeScreen) Windows() ([]api.Window, error)    { return nil, nil }
func (s *fakeScreen) WindowAction(string, string) error { return nil }
func (s *fakeScreen) Clipboard() (string, error)        { return "", nil }
func (s *fakeScreen) SetClipboard(string) error         { return nil }

func session(t *testing.T) (*Session, *fakeScreen) {
	t.Helper()
	t.Setenv("BANGBOO_HOME", t.TempDir())
	reg, err := hosts.Load()
	if err != nil {
		t.Fatal(err)
	}
	sc := &fakeScreen{}
	s := NewSession(reg, "")
	s.openLocal = func() (desk.Desk, error) { return local.With(sc, local.Agent), nil }
	return s, sc
}

func call(s *Session, tool string, args any) (Result, string) {
	raw, _ := json.Marshal(args)
	res := s.Call(context.Background(), tool, raw)
	var b strings.Builder
	for _, c := range res.Content {
		if c.Type == "text" {
			b.WriteString(c.Text + "\n")
		}
	}
	return res, b.String()
}

func TestLocalDeskIsRefusedUntilShared(t *testing.T) {
	s, _ := session(t)
	for _, c := range []struct {
		tool string
		args any
	}{
		{"desk_new", map[string]any{"host": "local"}},
		{"desk_use", map[string]any{"desk": "local"}},
		{"computer", map[string]any{"action": "screenshot", "desk": "local/desktop"}},
		{"shell", map[string]any{"command": "true", "desk": "local"}},
	} {
		res, out := call(s, c.tool, c.args)
		if !res.IsError || !strings.Contains(out, "bangboo local share") {
			t.Errorf("%s on an unshared desktop: error=%v %q", c.tool, res.IsError, out)
		}
	}
	if _, out := call(s, "desk_list", nil); strings.Contains(out, "local/desktop") {
		t.Errorf("desk_list showed an unshared desktop: %q", out)
	}
}

func TestSharedLocalDeskWorksLikeAnyDesk(t *testing.T) {
	s, sc := session(t)
	if err := local.SaveShare(local.Share{Until: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}

	// No hollow host is registered: the desktop is all there is.
	res, out := call(s, "hosts", nil)
	if res.IsError || !strings.Contains(out, "local") || !strings.Contains(out, "screen only") {
		t.Fatalf("hosts: %v %q", res.IsError, out)
	}

	res, out = call(s, "desk_new", map[string]any{"host": "local"})
	if res.IsError || !strings.Contains(out, "real machine") {
		t.Fatalf("desk_new host=local: %v %q", res.IsError, out)
	}
	if got := s.getCurrent(); got != "local/desktop" {
		t.Fatalf("current desk %q", got)
	}
	hasImage := false
	for _, c := range res.Content {
		hasImage = hasImage || c.Type == "image"
	}
	if !hasImage {
		t.Fatal("no screenshot came back")
	}

	if _, out = call(s, "desk_list", nil); !strings.Contains(out, "* local/desktop") {
		t.Fatalf("desk_list: %q", out)
	}

	// The screenshot is scaled to fit a model (1000x600 is 0.6 MP: it is not),
	// so coordinates are the screen's.
	if res, out = call(s, "computer", map[string]any{"action": "left_click", "coordinate": []int{500, 300}}); res.IsError {
		t.Fatalf("click: %q", out)
	}
	if strings.Join(sc.calls, ",") != "move,down" {
		t.Fatalf("display saw %v", sc.calls)
	}

	// Things that only a VM has say so instead of failing mysteriously.
	res, out = call(s, "browser_open", map[string]any{"url": "example.com"})
	if !res.IsError || !strings.Contains(out, "computer tool") {
		t.Fatalf("browser_open: %v %q", res.IsError, out)
	}
	// A secret placeholder must not be typed into somebody's real desktop.
	res, out = call(s, "computer", map[string]any{"action": "type", "text": "{{github}}"})
	if !res.IsError || strings.Contains(strings.Join(sc.calls, ","), "type") {
		t.Fatalf("placeholder was typed: %v %q %v", res.IsError, out, sc.calls)
	}
	// Commands were not part of the share.
	if res, out = call(s, "shell", map[string]any{"command": "true"}); !res.IsError || !strings.Contains(out, "--shell") {
		t.Fatalf("shell: %v %q", res.IsError, out)
	}

	// desk_view does not mint a link for it: the user is at the machine.
	if res, out = call(s, "desk_view", nil); res.IsError || !strings.Contains(out, "bangboo view local") {
		t.Fatalf("desk_view: %v %q", res.IsError, out)
	}

	// Closing hands it back.
	if res, out = call(s, "desk_close", nil); res.IsError || !strings.Contains(out, "no longer shared") {
		t.Fatalf("desk_close: %v %q", res.IsError, out)
	}
	if _, ok := local.LoadShare(); ok {
		t.Fatal("the share outlived desk_close")
	}
	if res, _ = call(s, "computer", map[string]any{"action": "screenshot", "desk": "local"}); !res.IsError {
		t.Fatal("the desktop answered after desk_close")
	}
}

func TestAPersonAtTheLocalDeskPausesTheAgent(t *testing.T) {
	s, sc := session(t)
	if err := local.SaveShare(local.Share{Until: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := local.Claim(); err != nil {
		t.Fatal(err)
	}
	res, out := call(s, "computer", map[string]any{"action": "left_click", "coordinate": []int{5, 5}, "desk": "local"})
	if !res.IsError || !strings.Contains(out, "taken this desk over") || len(sc.calls) != 0 {
		t.Fatalf("click while a person has it: %v %q %v", res.IsError, out, sc.calls)
	}
	if _, out = call(s, "desk_list", nil); !strings.Contains(out, "the user has it") {
		t.Fatalf("desk_list: %q", out)
	}
	// Looking is allowed.
	if res, out = call(s, "computer", map[string]any{"action": "screenshot", "desk": "local"}); res.IsError {
		t.Fatalf("screenshot: %q", out)
	}
}
