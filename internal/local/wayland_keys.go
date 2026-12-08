package local

// The Wayland backend's keyboard, as far as it needs no desktop: the portal
// takes keys as X keysyms (NotifyKeyboardKeysym), and the compositor finds
// them on the keyboard layout in use, so a chord written as xdotool writes it
// only has to be spelled in keysyms. Like x11_pure.go this has no tag, so it
// is tested wherever the code is written.

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// namedKeysyms are xdotool's key names, lower-cased, as keysyms
// (X11/keysymdef.h). The short names an agent writes (ctrl, alt, super,
// enter, esc) sit beside the keysyms' own.
var namedKeysyms = map[string]uint32{
	// modifiers
	"ctrl": 0xffe3, "control": 0xffe3, "control_l": 0xffe3, "control_r": 0xffe4,
	"shift": 0xffe1, "shift_l": 0xffe1, "shift_r": 0xffe2,
	"alt": 0xffe9, "alt_l": 0xffe9, "alt_r": 0xffea, "option": 0xffe9,
	"super": 0xffeb, "super_l": 0xffeb, "super_r": 0xffec,
	"cmd": 0xffeb, "command": 0xffeb, "win": 0xffeb, "windows": 0xffeb,
	"meta": 0xffe7, "meta_l": 0xffe7, "meta_r": 0xffe8,
	"hyper": 0xffed, "hyper_l": 0xffed, "hyper_r": 0xffee,
	"iso_level3_shift": 0xfe03, "caps_lock": 0xffe5,

	// editing and moving
	"return": 0xff0d, "enter": 0xff0d, "kp_enter": 0xff8d,
	"tab": 0xff09, "iso_left_tab": 0xfe20,
	"escape": 0xff1b, "esc": 0xff1b,
	"backspace": 0xff08, "delete": 0xffff, "del": 0xffff, "insert": 0xff63,
	"home": 0xff50, "end": 0xff57,
	"left": 0xff51, "up": 0xff52, "right": 0xff53, "down": 0xff54,
	"page_up": 0xff55, "prior": 0xff55, "pageup": 0xff55,
	"page_down": 0xff56, "next": 0xff56, "pagedown": 0xff56,
	"print": 0xff61, "menu": 0xff67, "pause": 0xff13, "scroll_lock": 0xff14, "num_lock": 0xff7f,
	"space": 0x20,

	// ASCII punctuation by its keysym name
	"exclam": 0x21, "quotedbl": 0x22, "numbersign": 0x23, "dollar": 0x24, "percent": 0x25,
	"ampersand": 0x26, "apostrophe": 0x27, "parenleft": 0x28, "parenright": 0x29,
	"asterisk": 0x2a, "plus": 0x2b, "comma": 0x2c, "minus": 0x2d, "period": 0x2e,
	"slash": 0x2f, "colon": 0x3a, "semicolon": 0x3b, "less": 0x3c, "equal": 0x3d,
	"greater": 0x3e, "question": 0x3f, "at": 0x40, "bracketleft": 0x5b, "backslash": 0x5c,
	"bracketright": 0x5d, "asciicircum": 0x5e, "underscore": 0x5f, "grave": 0x60,
	"braceleft": 0x7b, "bar": 0x7c, "braceright": 0x7d, "asciitilde": 0x7e,

	// media keys (XF86keysym.h)
	"xf86audioraisevolume": 0x1008ff13, "xf86audiolowervolume": 0x1008ff11,
	"xf86audiomute": 0x1008ff12, "xf86audioplay": 0x1008ff14, "xf86audionext": 0x1008ff17,
	"xf86audioprev": 0x1008ff16,
}

// keysymName is the keysym a key name in a chord stands for: a name from the
// table, F1 to F35, or a single character, which is itself (a and A differ,
// as they do to xdotool).
func keysymName(name string) (uint32, error) {
	if utf8.RuneCountInString(name) == 1 {
		r, _ := utf8.DecodeRuneInString(name)
		return runeKeysym(r), nil
	}
	low := strings.ToLower(name)
	if sym, ok := namedKeysyms[low]; ok {
		return sym, nil
	}
	var n int
	if _, err := fmt.Sscanf(low, "f%d", &n); err == nil && fmt.Sprintf("f%d", n) == low && n >= 1 && n <= 35 {
		return 0xffbe + uint32(n-1), nil
	}
	// a keysym written as a number, as xdotool also takes them
	if strings.HasPrefix(low, "0x") {
		var sym uint32
		if _, err := fmt.Sscanf(low, "0x%x", &sym); err == nil && sym > 0 {
			return sym, nil
		}
	}
	return 0, fmt.Errorf("no such key name %q", name)
}

// runeKeysym is the keysym that types a character. Latin-1 is its own
// keysym; everything else is Unicode's, 0x01000000 above the code point.
// Line and tab breaks are the keys that make them.
func runeKeysym(r rune) uint32 {
	switch r {
	case '\n', '\r':
		return 0xff0d
	case '\t':
		return 0xff09
	case '\b':
		return 0xff08
	}
	if (r >= 0x20 && r <= 0x7e) || (r >= 0xa0 && r <= 0xff) {
		return uint32(r)
	}
	return 0x01000000 | uint32(r)
}

// chordKeysyms are a chord's keys as keysyms, in the order they go down or up
// (chordKeys in x11_tools.go puts the modifiers first going down and last
// coming up).
func chordKeysyms(chord string, down bool) ([]uint32, error) {
	keys, err := chordKeys(chord, down)
	if err != nil {
		return nil, err
	}
	syms := make([]uint32, 0, len(keys))
	for _, k := range keys {
		sym, err := keysymName(k)
		if err != nil {
			return nil, err
		}
		syms = append(syms, sym)
	}
	return syms, nil
}

// evdev's button codes (linux/input-event-codes.h), which is what the portal
// takes for a pointer button.
const (
	btnLeft   = 0x110
	btnRight  = 0x111
	btnMiddle = 0x112
)

func evdevButton(b Button) (int32, error) {
	switch b {
	case Left:
		return btnLeft, nil
	case Middle:
		return btnMiddle, nil
	case Right:
		return btnRight, nil
	}
	return 0, fmt.Errorf("no such mouse button %d", b)
}
