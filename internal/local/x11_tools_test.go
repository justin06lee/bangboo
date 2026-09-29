package local

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestChordKeys(t *testing.T) {
	tests := []struct {
		chord string
		down  bool
		want  []string
	}{
		{"Return", true, []string{"Return"}},
		{"Return", false, []string{"Return"}},
		{"ctrl+shift", true, []string{"ctrl", "shift"}},
		{"ctrl+shift", false, []string{"shift", "ctrl"}},
		{"ctrl+l", true, []string{"ctrl", "l"}},
		{"ctrl+l", false, []string{"l", "ctrl"}},
		// Modifiers go down first and come up last, wherever they were written.
		{"a+ctrl", true, []string{"ctrl", "a"}},
		{"a+ctrl", false, []string{"a", "ctrl"}},
		{"ctrl+alt+Delete", false, []string{"Delete", "alt", "ctrl"}},
		{"Control_L+Shift_L+Tab", true, []string{"Control_L", "Shift_L", "Tab"}},
		{"SUPER+e", true, []string{"SUPER", "e"}},
		{" ctrl + l ", true, []string{"ctrl", "l"}},
		{"alt+F4", true, []string{"alt", "F4"}},
		// + separates keys, so the key is called by its name.
		{"+", true, []string{"plus"}},
		{"ctrl++", true, []string{"ctrl", "plus"}},
		{"ctrl+plus", true, []string{"ctrl", "plus"}},
	}
	for _, tc := range tests {
		got, err := chordKeys(tc.chord, tc.down)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("chordKeys(%q, down=%v) = %v, %v; want %v", tc.chord, tc.down, got, err, tc.want)
		}
	}
	for _, bad := range []string{"", "  ", "ctrl+", "+ctrl", "ctrl++l", "ctrl+-l", "--help"} {
		if got, err := chordKeys(bad, true); err == nil {
			t.Errorf("chordKeys(%q) = %v, want an error", bad, got)
		}
	}
}

func TestXdotoolProblem(t *testing.T) {
	if err := xdotoolProblem(""); err != nil {
		t.Error(err)
	}
	if err := xdotoolProblem("Warning: something harmless"); err != nil {
		t.Error(err)
	}
	err := xdotoolProblem("No such key name 'ctlr'. Ignoring it.\n")
	if err == nil || !strings.Contains(err.Error(), "ctlr") {
		t.Errorf("a key xdotool ignored must be an error, got %v", err)
	}
}

func TestPickClipboard(t *testing.T) {
	have := func(bins ...string) func(string) bool {
		return func(b string) bool {
			for _, x := range bins {
				if x == b {
					return true
				}
			}
			return false
		}
	}
	if c, err := pickClipboard(have("xclip", "xsel")); err != nil || c.bin != "xclip" {
		t.Errorf("both installed: %v, %v; xclip is preferred", c.bin, err)
	}
	if c, err := pickClipboard(have("xsel")); err != nil || c.bin != "xsel" {
		t.Errorf("only xsel: %v, %v", c.bin, err)
	}
	_, err := pickClipboard(have())
	if err == nil || !strings.Contains(err.Error(), "xclip") || !strings.Contains(err.Error(), "install") {
		t.Errorf("neither: %v; it should say what to install", err)
	}
}

// standIns puts fake programs first on PATH: each is a script that is given
// its name, so the test sees exactly the command line the code ran.
func standIns(t *testing.T, scripts map[string]string) (dir string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("stand-in programs are shell scripts")
	}
	dir = t.TempDir()
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_DIR", dir)
	return dir
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestXdotoolCommands(t *testing.T) {
	dir := standIns(t, map[string]string{
		// Each call's stdin is kept, numbered, so that what reached xdotool is
		// checked exactly and not through a shell's idea of a trailing newline.
		"xdotool": `echo "$DISPLAY: $*" >> "$FAKE_DIR/calls"
n=$(wc -l < "$FAKE_DIR/calls" | tr -d ' ')
cat > "$FAKE_DIR/stdin.$n"
`,
	})
	tools := xtools{display: ":7"}

	if err := tools.key("ctrl+shift+a", true); err != nil {
		t.Fatal(err)
	}
	if err := tools.key("ctrl+shift+a", false); err != nil {
		t.Fatal(err)
	}
	if err := tools.typeText("héllo -- $(not run)\n"); err != nil {
		t.Fatal(err)
	}
	if err := tools.typeText(""); err != nil {
		t.Fatal(err)
	}
	calls := strings.Split(strings.TrimSpace(read(t, filepath.Join(dir, "calls"))), "\n")
	// The ASCII is typed fast and the é slowly, in three goes that make the
	// one text.
	want := []string{
		":7: keydown ctrl shift a",
		":7: keyup a shift ctrl",
		":7: type --clearmodifiers --delay 8 --file -",
		":7: type --clearmodifiers --delay 40 --file -",
		":7: type --clearmodifiers --delay 8 --file -",
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("xdotool was run as\n%s\nwant\n%s", strings.Join(calls, "\n"), strings.Join(want, "\n"))
	}
	for n, text := range map[int]string{3: "h", 4: "é", 5: "llo -- $(not run)\n"} {
		if got := read(t, filepath.Join(dir, fmt.Sprintf("stdin.%d", n))); got != text {
			t.Errorf("call %d got the text %q, want %q", n, got, text)
		}
	}
}

func TestTypeRuns(t *testing.T) {
	tests := []struct {
		text string
		want []typeRun
	}{
		{"", nil},
		{"hello", []typeRun{{"hello", false}}},
		{"é", []typeRun{{"é", true}}},
		{"héllo", []typeRun{{"h", false}, {"é", true}, {"llo", false}}},
		{"日本語 text 한국어", []typeRun{{"日本語", true}, {" text ", false}, {"한국어", true}}},
		{"😀\n", []typeRun{{"😀", true}, {"\n", false}}},
		{"a→b→", []typeRun{{"a", false}, {"→", true}, {"b", false}, {"→", true}}},
	}
	for _, tc := range tests {
		got := typeRuns(tc.text)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("typeRuns(%q) = %v, want %v", tc.text, got, tc.want)
		}
		// However it is cut, nothing is lost or moved.
		var joined string
		for _, r := range got {
			joined += r.text
		}
		if joined != tc.text {
			t.Errorf("typeRuns(%q) joins to %q", tc.text, joined)
		}
	}
}

func TestXdotoolFailures(t *testing.T) {
	standIns(t, map[string]string{
		"xdotool": `case "$*" in
*bogus*) echo "No such key name 'bogus'. Ignoring it." >&2 ;;
*broken*) echo "Can't open display" >&2; exit 1 ;;
esac
`,
	})
	tools := xtools{display: ":7"}
	if err := tools.key("bogus", true); err == nil || !strings.Contains(err.Error(), "bogus") {
		t.Errorf("an ignored key must be an error, got %v", err)
	}
	if err := tools.key("broken", true); err == nil || !strings.Contains(err.Error(), "open display") {
		t.Errorf("a failed xdotool must say why, got %v", err)
	}
	if err := tools.key("ctrl+l", true); err != nil {
		t.Errorf("a good chord failed: %v", err)
	}
	if err := tools.key("", true); err == nil {
		t.Error("an empty chord must not reach xdotool")
	}
}

func TestNoXdotoolIsAnError(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	tools := xtools{}
	for name, err := range map[string]error{
		"KeyDown": tools.key("ctrl", true),
		"KeyUp":   tools.key("ctrl", false),
		"Type":    tools.typeText("hi"),
	} {
		if err == nil || !strings.Contains(err.Error(), "install") || !strings.Contains(err.Error(), "xdotool") {
			t.Errorf("%s without xdotool: %v; it should say to install xdotool", name, err)
		}
	}
	// Typing nothing needs no program, and is not worth an error about one.
	if err := tools.typeText(""); err != nil {
		t.Errorf("typing nothing: %v", err)
	}
}

func TestNoClipboardToolIsAnError(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	tools := xtools{}
	if _, err := tools.clipboard(); err == nil || !strings.Contains(err.Error(), "xclip") {
		t.Errorf("get: %v", err)
	}
	if err := tools.setClipboard("x"); err == nil || !strings.Contains(err.Error(), "xclip") {
		t.Errorf("set: %v", err)
	}
}

// An xclip that keeps the clipboard in a file, and answers for a selection
// nobody owns the way the real one does.
const fakeXclip = `store="$FAKE_DIR/clip"
echo "$DISPLAY: $*" >> "$FAKE_DIR/xclip.calls"
case "$*" in
*-o*)
	case "$*" in *UTF8_STRING*) [ -n "$FAKE_STRING_ONLY" ] && { echo "Error: target UTF8_STRING not available" >&2; exit 1; } ;; esac
	[ -f "$store" ] || { echo "Error: target STRING not available" >&2; exit 1; }
	cat "$store" ;;
*-i*) cat > "$store" ;;
esac
`

func TestClipboardRoundTripThroughXclip(t *testing.T) {
	dir := standIns(t, map[string]string{"xclip": fakeXclip})
	tools := xtools{display: ":7"}

	if got, err := tools.clipboard(); err != nil || got != "" {
		t.Fatalf("an unowned clipboard is empty, not an error: %q, %v", got, err)
	}
	text := "héllo → 日本語 😀\nsecond line\n"
	if err := tools.setClipboard(text); err != nil {
		t.Fatal(err)
	}
	if got, err := tools.clipboard(); err != nil || got != text {
		t.Fatalf("got %q, %v", got, err)
	}
	if calls := read(t, filepath.Join(dir, "xclip.calls")); !strings.Contains(calls, ":7: -selection clipboard -i -t UTF8_STRING") {
		t.Errorf("set was run as %q", calls)
	}

	// A selection whose owner offers plain STRING and nothing else is read as
	// that, after UTF8_STRING is refused.
	t.Setenv("FAKE_STRING_ONLY", "1")
	if got, err := tools.clipboard(); err != nil || got != text {
		t.Fatalf("STRING fallback: %q, %v", got, err)
	}
}

func TestClipboardErrorsAreReported(t *testing.T) {
	standIns(t, map[string]string{"xclip": `echo "Error: Can't open display: :9" >&2; exit 1` + "\n"})
	if _, err := (xtools{display: ":9"}).clipboard(); err == nil || !strings.Contains(err.Error(), "open display") {
		t.Errorf("a broken xclip must say why, got %v", err)
	}
}

func TestClipboardFallsBackToXsel(t *testing.T) {
	dir := standIns(t, map[string]string{
		"xsel": `echo "$*" >> "$FAKE_DIR/xsel.calls"
case "$*" in
*--output*) cat "$FAKE_DIR/clip" 2>/dev/null; true ;;
*--input*) cat > "$FAKE_DIR/clip" ;;
*--clear*) rm -f "$FAKE_DIR/clip" ;;
esac
`,
	})
	// A PATH with xsel and what xsel's script needs, and no xclip, whatever
	// this machine has installed.
	for _, name := range []string{"cat", "rm"} {
		p, err := exec.LookPath(name)
		if err != nil {
			t.Skip(err)
		}
		if err := os.Symlink(p, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	tools := xtools{display: ":7"}
	if got, err := tools.clipboard(); err != nil || got != "" {
		t.Fatalf("empty: %q, %v", got, err)
	}
	if err := tools.setClipboard("via xsel"); err != nil {
		t.Fatal(err)
	}
	if got, err := tools.clipboard(); err != nil || got != "via xsel" {
		t.Fatalf("got %q, %v", got, err)
	}
	if err := tools.setClipboard(""); err != nil {
		t.Fatal(err)
	}
	if got, err := tools.clipboard(); err != nil || got != "" {
		t.Fatalf("after clearing: %q, %v", got, err)
	}
	if calls := read(t, filepath.Join(dir, "xsel.calls")); !strings.Contains(calls, "--clipboard --clear") {
		t.Errorf("setting nothing should clear; xsel was run as %q", calls)
	}
}
