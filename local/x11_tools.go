package local

// What the X11 backend has other programs do for it: the keyboard, which is
// xdotool's, and the clipboard, which is xclip's or xsel's. Like x11_pure.go
// this needs no X connection, and no tag, so the exact commands it runs are
// tested against stand-in programs on any machine.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Keyboard input is done with xdotool rather than XTEST directly. Pressing a
// key is easy; typing arbitrary text, every keysym, characters that need a
// spare keycode remapped for a moment, is what xdotool spent years getting
// right, and a program that is one package away is cheaper than that.
var errNoXdotool = errors.New("keyboard input on X11 needs xdotool and it is not installed: install it (apt install xdotool, dnf install xdotool, pacman -S xdotool, apk add xdotool)")

var errNoClipboardTool = errors.New("the clipboard on X11 needs xclip or xsel and neither is installed: install one (apt install xclip, dnf install xclip, pacman -S xclip, apk add xclip)")

// xtools runs those programs against one display.
type xtools struct {
	display string
}

func (t xtools) env() []string {
	env := os.Environ()
	if t.display != "" {
		// The last of a repeated name wins, so this beats an inherited DISPLAY.
		env = append(env, "DISPLAY="+t.display)
	}
	return env
}

// modifierKeys are the keys a chord holds rather than presses, by lower-cased
// name: xdotool's short names and the keysyms they stand for.
var modifierKeys = map[string]bool{
	"ctrl": true, "control": true, "alt": true, "shift": true, "super": true, "meta": true, "hyper": true,
	"control_l": true, "control_r": true, "shift_l": true, "shift_r": true,
	"alt_l": true, "alt_r": true, "super_l": true, "super_r": true,
	"meta_l": true, "meta_r": true, "hyper_l": true, "hyper_r": true,
	"iso_level3_shift": true,
}

// chordKeys are the keys of a chord in the order they go down, or up. Down
// puts the modifiers first, whatever order the chord was written in, and up
// is that order reversed, so that a modifier is the last thing to let go of.
func chordKeys(chord string, down bool) ([]string, error) {
	c := strings.TrimSpace(chord)
	// + joins keys, so the key itself is spelled out, as xdotool does.
	if c == "+" {
		c = "plus"
	} else if strings.HasSuffix(c, "++") {
		c = c[:len(c)-1] + "plus"
	}
	if c == "" {
		return nil, errors.New("a key chord is empty; write keys such as ctrl+l or Return")
	}
	var mods, rest []string
	for _, k := range strings.Split(c, "+") {
		k = strings.TrimSpace(k)
		switch {
		case k == "":
			return nil, fmt.Errorf("key chord %q has an empty key in it", chord)
		case strings.HasPrefix(k, "-"):
			// A name is never one, and xdotool would take it for an option.
			return nil, fmt.Errorf("%q is not a key name", k)
		case modifierKeys[strings.ToLower(k)]:
			mods = append(mods, k)
		default:
			rest = append(rest, k)
		}
	}
	keys := append(mods, rest...)
	if !down {
		for i, j := 0, len(keys)-1; i < j; i, j = i+1, j-1 {
			keys[i], keys[j] = keys[j], keys[i]
		}
	}
	return keys, nil
}

// xdotoolProblem finds what xdotool complains about and then carries on
// regardless. It says "No such key name 'foo'. Ignoring it." and exits 0, so
// a mistyped key would be a success that pressed nothing.
func xdotoolProblem(output string) error {
	for _, line := range strings.Split(output, "\n") {
		if strings.Contains(line, "No such key name") {
			return fmt.Errorf("xdotool: %s", strings.TrimSpace(line))
		}
	}
	return nil
}

func (t xtools) xdotool(ctx context.Context, stdin string, args ...string) error {
	bin, err := exec.LookPath("xdotool")
	if err != nil {
		return errNoXdotool
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = t.env()
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	out, err := cmd.CombinedOutput()
	msg := strings.TrimSpace(string(out))
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("xdotool %s: %w", args[0], ctx.Err())
		}
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("xdotool %s: %s", strings.Join(args, " "), msg)
	}
	return xdotoolProblem(msg)
}

// key presses or releases a chord.
func (t xtools) key(chord string, down bool) error {
	keys, err := chordKeys(chord, down)
	if err != nil {
		return err
	}
	verb := "keyup"
	if down {
		verb = "keydown"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return t.xdotool(ctx, "", append([]string{verb}, keys...)...)
}

// How long xdotool waits between characters, in milliseconds. A character the
// keymap has no key for is typed by borrowing a keycode: xdotool binds it to
// the character, presses it and binds it back, and every client is told of each
// change. A client that reads the keymap again only after the second change,
// which a busy one does, has no key for the character when the press arrives
// and drops it. Measured on a loaded desk, typing "éàü ö" at 8ms lost
// characters in two tries of three and at 25ms and 40ms in none. Plain ASCII
// borrows nothing, so it keeps the fast pace.
const (
	typeDelayASCII  = 8
	typeDelayBorrow = 40
)

// typeRun is a stretch of text typed at one pace.
type typeRun struct {
	text   string
	borrow bool // it is not ASCII, so it may need keycodes borrowed
}

// typeRuns splits text into alternating stretches of ASCII and of everything
// else, so that only what needs the slow pace is typed at it.
func typeRuns(text string) []typeRun {
	var runs []typeRun
	start, cur := 0, false
	for i, r := range text {
		wide := r >= utf8.RuneSelf
		if i == 0 {
			cur = wide
			continue
		}
		if wide != cur {
			runs = append(runs, typeRun{text[start:i], cur})
			start, cur = i, wide
		}
	}
	if text != "" {
		runs = append(runs, typeRun{text[start:], cur})
	}
	return runs
}

// typeText types text as characters. The text goes in on stdin, not on the
// command line, so nothing in it is ever taken for an option and there is no
// length it can run into; --clearmodifiers keeps a modifier that happens to be
// held from turning the text into shortcuts.
func (t xtools) typeText(text string) error {
	for _, run := range typeRuns(text) {
		delay := typeDelayASCII
		if run.borrow {
			delay = typeDelayBorrow
		}
		// A character takes about its delay; the rest is for the process to
		// start and for a slow server. It is there so that a frozen X server
		// costs a timeout and not the whole run.
		timeout := 20*time.Second + time.Duration(utf8.RuneCountInString(run.text)*(delay+20))*time.Millisecond
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		err := t.xdotool(ctx, run.text, "type", "--clearmodifiers", "--delay", strconv.Itoa(delay), "--file", "-")
		cancel()
		if err != nil {
			return err
		}
	}
	return nil
}

// clipTool is one way of reaching the clipboard from a command line.
type clipTool struct {
	bin   string
	get   [][]string // argument lists, tried in turn until one answers
	set   []string
	clear []string // for setting nothing, where set with no input would not
}

var clipTools = []clipTool{
	{
		bin: "xclip",
		// UTF8_STRING first: it is what keeps text that is not Latin-1 whole.
		// STRING is for a selection whose owner offers nothing else.
		get: [][]string{
			{"-selection", "clipboard", "-o", "-t", "UTF8_STRING"},
			{"-selection", "clipboard", "-o", "-t", "STRING"},
		},
		set: []string{"-selection", "clipboard", "-i", "-t", "UTF8_STRING"},
	},
	{
		bin:   "xsel",
		get:   [][]string{{"--clipboard", "--output"}},
		set:   []string{"--clipboard", "--input"},
		clear: []string{"--clipboard", "--clear"},
	},
}

// pickClipboard is the first of xclip and xsel that is installed.
func pickClipboard(have func(bin string) bool) (clipTool, error) {
	for _, c := range clipTools {
		if have(c.bin) {
			return c, nil
		}
	}
	return clipTool{}, errNoClipboardTool
}

func (t xtools) clipboardTool() (clipTool, string, error) {
	c, err := pickClipboard(func(bin string) bool { _, err := exec.LookPath(bin); return err == nil })
	if err != nil {
		return clipTool{}, "", err
	}
	path, _ := exec.LookPath(c.bin)
	return c, path, nil
}

func (t xtools) clipboard() (string, error) {
	c, path, err := t.clipboardTool()
	if err != nil {
		return "", err
	}
	var lastErr error
	for _, args := range c.get {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Env = t.env()
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		err := cmd.Run()
		cancel()
		if err == nil {
			return out.String(), nil
		}
		msg := strings.TrimSpace(errb.String())
		// Nothing there in that form. Asking for the next form is right, and if
		// there is none the clipboard is empty, which is not a failure.
		if strings.Contains(msg, "not available") {
			lastErr = nil
			continue
		}
		if msg == "" {
			msg = err.Error()
		}
		lastErr = fmt.Errorf("%s: %s", c.bin, msg)
		break
	}
	return "", lastErr
}

func (t xtools) setClipboard(text string) error {
	c, path, err := t.clipboardTool()
	if err != nil {
		return err
	}
	args := c.set
	if text == "" && c.clear != nil {
		args = c.clear
	}
	cmd := exec.Command(path, args...)
	cmd.Env = t.env()
	cmd.Stdin = strings.NewReader(text)
	// No pipes on stdout or stderr. An X selection is held by a running
	// client, so the tool forks a child to keep the text after we return, and
	// a pipe would be held open by that child, and this call with it, until
	// somebody else copied something.
	cmd.Stdout, cmd.Stderr = nil, nil
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w (is DISPLAY right?)", c.bin, err)
	}
	return nil
}
