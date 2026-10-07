//go:build darwin

package local

import (
	"fmt"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Chords are written the way xdotool writes them, because that is what the
// agent already knows from every other desk. This file is the part of turning
// them into key events that needs no display, so it can be tested without one.

// CGEventFlags, from CGEventTypes.h, spelled out here so nothing above the cgo
// boundary needs cgo.
const (
	flagShift   uint64 = 0x00020000
	flagControl uint64 = 0x00040000
	flagOption  uint64 = 0x00080000
	flagCommand uint64 = 0x00100000
	flagNumPad  uint64 = 0x00200000
	flagFn      uint64 = 0x00800000
)

// Virtual key codes that more than the tables below need to know.
const (
	keyReturn uint16 = 36
	keyTab    uint16 = 48
	keySpace  uint16 = 49
)

// modKey is a modifier: the key pressed for it, and the flag it puts on every
// event for as long as it is down.
type modKey struct {
	code uint16
	flag uint64
}

// alt is Option and super is Command: they sit where they sit on a PC
// keyboard, and it is what a chord written for another desk means here.
var modifierNames = map[string]modKey{
	"ctrl": {59, flagControl}, "control": {59, flagControl}, "control_l": {59, flagControl},
	"control_r": {62, flagControl},
	"shift":     {56, flagShift}, "shift_l": {56, flagShift}, "shift_r": {60, flagShift},
	"alt": {58, flagOption}, "alt_l": {58, flagOption}, "alt_r": {61, flagOption},
	"option": {58, flagOption}, "opt": {58, flagOption},
	"super": {55, flagCommand}, "super_l": {55, flagCommand}, "super_r": {54, flagCommand},
	"cmd": {55, flagCommand}, "command": {55, flagCommand},
	"win": {55, flagCommand}, "windows": {55, flagCommand},
	"fn": {63, flagFn},
}

// keyPress is one key that is not a modifier: its virtual key code, and the
// flags that key carries by itself. A capital carries shift, and arrows and
// F-keys carry fn, as they do from a real keyboard.
type keyPress struct {
	code  uint16
	flags uint64
}

// namedKeys are the keys with a name rather than a character, by the names
// xdotool knows them by, lower-cased: they are matched without regard to case.
var namedKeys = func() map[string]keyPress {
	m := map[string]keyPress{
		"return": {keyReturn, 0}, "enter": {keyReturn, 0}, "kp_enter": {76, flagNumPad},
		"escape": {53, 0}, "esc": {53, 0},
		"tab": {keyTab, 0}, "iso_left_tab": {keyTab, flagShift},
		"space":     {keySpace, 0},
		"backspace": {51, 0},
		// Delete is the key that deletes forwards, as it is on every other
		// desk; the Mac's own delete key is BackSpace.
		"delete": {117, flagFn}, "del": {117, flagFn},
		"home": {115, flagFn}, "end": {119, flagFn},
		"page_up": {116, flagFn}, "prior": {116, flagFn}, "pageup": {116, flagFn}, "pgup": {116, flagFn},
		"page_down": {121, flagFn}, "next": {121, flagFn}, "pagedown": {121, flagFn}, "pgdn": {121, flagFn},
		"left": {123, flagFn | flagNumPad}, "right": {124, flagFn | flagNumPad},
		"down": {125, flagFn | flagNumPad}, "up": {126, flagFn | flagNumPad},
		// The Mac has no Insert; Help is where it sits.
		"insert": {114, flagFn}, "help": {114, flagFn},
		"kp_decimal": {65, flagNumPad}, "kp_multiply": {67, flagNumPad}, "kp_add": {69, flagNumPad},
		"kp_divide": {75, flagNumPad}, "kp_subtract": {78, flagNumPad}, "kp_equal": {81, flagNumPad},
	}
	for i, code := range []uint16{122, 120, 99, 118, 96, 97, 98, 100, 101, 109, 103, 111, 105, 107, 113, 106, 64, 79, 80, 90} {
		m[fmt.Sprintf("f%d", i+1)] = keyPress{code, flagFn}
	}
	for i, code := range []uint16{82, 83, 84, 85, 86, 87, 88, 89, 91, 92} {
		m[fmt.Sprintf("kp_%d", i)] = keyPress{code, flagNumPad}
	}
	return m
}()

// keysyms are X11's names for the characters that are not letters or digits,
// which is what xdotool takes for them ("ctrl+plus", "shift+exclam").
var keysyms = map[string]rune{
	"exclam": '!', "quotedbl": '"', "numbersign": '#', "dollar": '$', "percent": '%',
	"ampersand": '&', "apostrophe": '\'', "quoteright": '\'', "parenleft": '(', "parenright": ')',
	"asterisk": '*', "plus": '+', "comma": ',', "minus": '-', "period": '.', "slash": '/',
	"colon": ':', "semicolon": ';', "less": '<', "equal": '=', "greater": '>', "question": '?',
	"at": '@', "bracketleft": '[', "backslash": '\\', "bracketright": ']', "asciicircum": '^',
	"underscore": '_', "grave": '`', "quoteleft": '`', "braceleft": '{', "bar": '|',
	"braceright": '}', "asciitilde": '~',
}

// layout is what the keyboard in front of the user types: the key, and whether
// with shift, that makes each character. Virtual key codes name positions on a
// US keyboard, so on Dvorak or AZERTY ctrl+c is found by the letter and not by
// the code the ANSI c has.
type layout map[rune]keyPress

// layoutFrom reads a layout out of what the system says each key types plain
// and with shift, indexed by key code. A character that can be typed both ways
// is typed the plain way, and the lower key code wins a tie.
func layoutFrom(plain, shifted []uint16) layout {
	l := make(layout)
	add := func(chars []uint16, flags uint64) {
		for code, u := range chars {
			// Return, Tab and Space are named keys and not characters to look
			// for, and nothing below a space is a character at all.
			if u < 0x20 || u == 0x7f || uint16(code) == keyReturn || uint16(code) == keyTab || uint16(code) == keySpace {
				continue
			}
			if _, dup := l[rune(u)]; !dup {
				l[rune(u)] = keyPress{uint16(code), flags}
			}
		}
	}
	add(plain, 0)
	add(shifted, flagShift)
	return l
}

// ansiKeys is the US layout, for when the system will not say what the layout
// is and for every character a layout does not have. One character per key
// code, from 0; \x00 is a code with no character.
var ansiKeys = func() layout {
	const (
		plain   = "asdfhgzxcv\x00bqweryt" + "123465=97-80" + "]ou[ip\x00lj'k;\\,/nm.\x00 `"
		shifted = "ASDFHGZXCV\x00BQWERYT" + "!@#$^%+(&_*)" + "}OU{IP\x00LJ\"K:|<?NM>\x00 ~"
	)
	toUnits := func(s string) []uint16 {
		u := make([]uint16, len(s))
		for i := range s {
			u[i] = uint16(s[i])
		}
		return u
	}
	l := layoutFrom(toUnits(plain), toUnits(shifted))
	l[' '] = keyPress{keySpace, 0}
	return l
}()

// A chord is what "ctrl+shift+t" means: modifiers, in the order they are
// pressed, and the keys pressed under them.
type chord struct {
	mods []modKey
	keys []keyPress
}

// parseChord reads a chord. lay is the layout that letters and punctuation are
// looked up in first, and may be nil.
func parseChord(s string, lay layout) (chord, error) {
	spec := strings.TrimSpace(s)
	// + is what the keys are joined with, so the plus key is written plus;
	// "ctrl++" is what people type for it anyway.
	switch {
	case spec == "+":
		spec = "plus"
	case strings.HasSuffix(spec, "++"):
		spec = spec[:len(spec)-1] + "plus"
	}
	if spec == "" {
		return chord{}, fmt.Errorf("empty chord: write keys such as ctrl+l or Return")
	}
	var c chord
	have := uint64(0)
	for _, tok := range strings.Split(spec, "+") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			return chord{}, fmt.Errorf("empty key in chord %q", s)
		}
		if m, ok := modifierNames[strings.ToLower(tok)]; ok {
			if have&m.flag == 0 {
				have |= m.flag
				c.mods = append(c.mods, m)
			}
			continue
		}
		k, ok := lookupKey(tok, lay)
		if !ok {
			return chord{}, fmt.Errorf("unknown key %q in chord %q: use xdotool's names, such as Return, Escape, BackSpace, Tab, Page_Down, Left, F5, space, or a character", tok, s)
		}
		c.keys = append(c.keys, k)
	}
	return c, nil
}

func lookupKey(name string, lay layout) (keyPress, bool) {
	// A single character is itself, and case matters: "L" is shift and l.
	if utf8.RuneCountInString(name) == 1 {
		r, _ := utf8.DecodeRuneInString(name)
		return lookupRune(r, lay)
	}
	low := strings.ToLower(name)
	if k, ok := namedKeys[low]; ok {
		return k, true
	}
	if r, ok := keysyms[low]; ok {
		return lookupRune(r, lay)
	}
	return keyPress{}, false
}

func lookupRune(r rune, lay layout) (keyPress, bool) {
	if k, ok := lay[r]; ok {
		return k, true
	}
	k, ok := ansiKeys[r]
	return k, ok
}

// keyEvent is one event to post. Modifiers are posted as flag changes, as a
// keyboard does; everything else as a key going down or up.
type keyEvent struct {
	code  uint16
	down  bool
	mod   bool
	flags uint64 // what the event carries: every modifier held, and the key's own
}

// press is the events for pressing the chord while the modifiers in held are
// already down: its modifiers first, then its keys, each under the flags of
// every modifier down by then. It also says which modifiers are down after.
func (c chord) press(held uint64) ([]keyEvent, uint64) {
	var evs []keyEvent
	flags := held
	for _, m := range c.mods {
		flags |= m.flag
		evs = append(evs, keyEvent{code: m.code, down: true, mod: true, flags: flags})
	}
	for _, k := range c.keys {
		evs = append(evs, keyEvent{code: k.code, down: true, flags: flags | k.flags})
	}
	return evs, flags
}

// release is the events for letting go: the keys, last pressed first, and then
// the modifiers in the reverse of their order, so that the keys go up still
// under the modifiers they went down under.
func (c chord) release(held uint64) ([]keyEvent, uint64) {
	var evs []keyEvent
	for i := len(c.keys) - 1; i >= 0; i-- {
		k := c.keys[i]
		evs = append(evs, keyEvent{code: k.code, flags: held | k.flags})
	}
	flags := held
	for i := len(c.mods) - 1; i >= 0; i-- {
		m := c.mods[i]
		flags &^= m.flag
		evs = append(evs, keyEvent{code: m.code, mod: true, flags: flags})
	}
	return evs, flags
}

// units is text as the UTF-16 a key event carries it as.
func units(r rune) []uint16 { return utf16.Encode([]rune{r}) }
