//go:build darwin

package local

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestParseChord(t *testing.T) {
	tests := []struct {
		in   string
		mods []modKey
		keys []keyPress
	}{
		{"ctrl+l", []modKey{{59, flagControl}}, []keyPress{{37, 0}}},
		{"alt+F4", []modKey{{58, flagOption}}, []keyPress{{118, flagFn}}},
		{"super+space", []modKey{{55, flagCommand}}, []keyPress{{49, 0}}},
		{"ctrl+shift+t", []modKey{{59, flagControl}, {56, flagShift}}, []keyPress{{17, 0}}},
		{"shift", []modKey{{56, flagShift}}, nil},
		{"ctrl+shift", []modKey{{59, flagControl}, {56, flagShift}}, nil},
		{"super", []modKey{{55, flagCommand}}, nil},
		{"alt", []modKey{{58, flagOption}}, nil},
		{"ctrl", []modKey{{59, flagControl}}, nil},
		// The same modifier twice is one press, whichever way it is spelled.
		{"ctrl+control+a", []modKey{{59, flagControl}}, []keyPress{{0, 0}}},
		// Right-hand modifiers keep their own keys.
		{"Shift_R+a", []modKey{{60, flagShift}}, []keyPress{{0, 0}}},

		{"Return", nil, []keyPress{{36, 0}}},
		{"Escape", nil, []keyPress{{53, 0}}},
		{"BackSpace", nil, []keyPress{{51, 0}}},
		{"Delete", nil, []keyPress{{117, flagFn}}},
		{"Tab", nil, []keyPress{{48, 0}}},
		{"ISO_Left_Tab", nil, []keyPress{{48, flagShift}}},
		{"Page_Down", nil, []keyPress{{121, flagFn}}},
		{"Page_Up", nil, []keyPress{{116, flagFn}}},
		{"Home", nil, []keyPress{{115, flagFn}}},
		{"End", nil, []keyPress{{119, flagFn}}},
		{"Left", nil, []keyPress{{123, flagFn | flagNumPad}}},
		{"Right", nil, []keyPress{{124, flagFn | flagNumPad}}},
		{"Down", nil, []keyPress{{125, flagFn | flagNumPad}}},
		{"Up", nil, []keyPress{{126, flagFn | flagNumPad}}},
		{"space", nil, []keyPress{{49, 0}}},
		{"KP_Enter", nil, []keyPress{{76, flagNumPad}}},
		{"KP_5", nil, []keyPress{{87, flagNumPad}}},

		// Names are matched without regard to case; characters are not.
		{"RETURN", nil, []keyPress{{36, 0}}},
		{"page_down", nil, []keyPress{{121, flagFn}}},
		{"CTRL+A", []modKey{{59, flagControl}}, []keyPress{{0, flagShift}}},
		{"ctrl+a", []modKey{{59, flagControl}}, []keyPress{{0, 0}}},

		// Letters, digits, punctuation, and shifted symbols by character.
		{"a", nil, []keyPress{{0, 0}}},
		{"z", nil, []keyPress{{6, 0}}},
		{"5", nil, []keyPress{{23, 0}}},
		{"0", nil, []keyPress{{29, 0}}},
		{"-", nil, []keyPress{{27, 0}}},
		{"=", nil, []keyPress{{24, 0}}},
		{"[", nil, []keyPress{{33, 0}}},
		{"/", nil, []keyPress{{44, 0}}},
		{"`", nil, []keyPress{{50, 0}}},
		{"!", nil, []keyPress{{18, flagShift}}},
		{"?", nil, []keyPress{{44, flagShift}}},
		{"~", nil, []keyPress{{50, flagShift}}},
		// And by X11's names for them.
		{"ctrl+plus", []modKey{{59, flagControl}}, []keyPress{{24, flagShift}}},
		{"ctrl+minus", []modKey{{59, flagControl}}, []keyPress{{27, 0}}},
		{"shift+exclam", []modKey{{56, flagShift}}, []keyPress{{18, flagShift}}},
		{"comma", nil, []keyPress{{43, 0}}},
		{"bracketleft", nil, []keyPress{{33, 0}}},
		// + is the separator, and so is spelled plus, but ctrl++ is what people write.
		{"ctrl++", []modKey{{59, flagControl}}, []keyPress{{24, flagShift}}},
		{"+", nil, []keyPress{{24, flagShift}}},
		// Two keys under one modifier.
		{"ctrl+a+b", []modKey{{59, flagControl}}, []keyPress{{0, 0}, {11, 0}}},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			c, err := parseChord(tc.in, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(c.mods, tc.mods) {
				t.Errorf("mods = %v, want %v", c.mods, tc.mods)
			}
			if !reflect.DeepEqual(c.keys, tc.keys) {
				t.Errorf("keys = %v, want %v", c.keys, tc.keys)
			}
		})
	}
}

func TestFunctionKeys(t *testing.T) {
	// F1 to F12 are not in order in key codes, and are the easiest thing to get wrong.
	want := []uint16{122, 120, 99, 118, 96, 97, 98, 100, 101, 109, 103, 111}
	for i, code := range want {
		name := fmt.Sprintf("F%d", i+1)
		c, err := parseChord(name, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := c.keys[0]; got != (keyPress{code, flagFn}) {
			t.Errorf("%s = %v, want code %d with fn", name, got, code)
		}
	}
}

func TestParseChordErrors(t *testing.T) {
	for _, in := range []string{"", "  ", "ctrl+", "+ctrl", "ctrl++x", "ctrl+nosuchkey", "Hyper_L", "é", "ctrl+F13x"} {
		t.Run(in, func(t *testing.T) {
			if c, err := parseChord(in, nil); err == nil {
				t.Errorf("parseChord(%q) = %v, want an error", in, c)
			}
		})
	}
	// The error says which key it was, and what is understood.
	_, err := parseChord("ctrl+wat", nil)
	if err == nil || !strings.Contains(err.Error(), `"wat"`) || !strings.Contains(err.Error(), "Return") {
		t.Errorf("error should name the key and the names that work, got %v", err)
	}
}

func TestANSITable(t *testing.T) {
	// Every key code from 0 to 50 types two characters, plain and with shift,
	// but for the four that type none: the ISO key (10) and the named keys.
	seen := map[uint16]int{}
	for r, k := range ansiKeys {
		if r == ' ' {
			continue
		}
		seen[k.code]++
	}
	for code := uint16(0); code <= 50; code++ {
		switch code {
		case 10, keyReturn, keyTab, keySpace:
			if seen[code] != 0 {
				t.Errorf("code %d should have no character, has %d", code, seen[code])
			}
		default:
			if seen[code] != 2 {
				t.Errorf("code %d types %d characters, want 2", code, seen[code])
			}
		}
	}
	for r := 'a'; r <= 'z'; r++ {
		lower, ok1 := ansiKeys[r]
		upper, ok2 := ansiKeys[r-'a'+'A']
		if !ok1 || !ok2 || lower.code != upper.code || lower.flags != 0 || upper.flags != flagShift {
			t.Errorf("%c: plain %v (%v), capital %v (%v)", r, lower, ok1, upper, ok2)
		}
	}
}

func TestLayoutWinsOverANSI(t *testing.T) {
	// Dvorak puts c where ANSI has j, and j where ANSI has c.
	dvorak := layoutFrom(
		[]uint16{8: 'j', 38: 'c'},
		[]uint16{8: 'J', 38: 'C'},
	)
	c, err := parseChord("ctrl+c", dvorak)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.keys[0]; got != (keyPress{38, 0}) {
		t.Errorf("ctrl+c on Dvorak = %v, want the key at code 38", got)
	}
	c, _ = parseChord("C", dvorak)
	if got := c.keys[0]; got != (keyPress{38, flagShift}) {
		t.Errorf("C on Dvorak = %v, want code 38 with shift", got)
	}
	// What the layout does not have is still found, by the US layout.
	c, _ = parseChord("ctrl+q", dvorak)
	if got := c.keys[0]; got != (keyPress{12, 0}) {
		t.Errorf("ctrl+q with no q in the layout = %v, want the ANSI key", got)
	}
	// Named keys are the same on every layout.
	c, _ = parseChord("Return", dvorak)
	if got := c.keys[0]; got != (keyPress{36, 0}) {
		t.Errorf("Return = %v", got)
	}
}

func TestLayoutFrom(t *testing.T) {
	// Code 1 types s and S; code 2 types s too, and must lose the tie; the
	// same character plain on one key and shifted on another is typed plain.
	l := layoutFrom(
		[]uint16{1: 's', 2: 's', 3: '!', 4: 'x', keyReturn: '\r', keyTab: '\t', keySpace: ' ', 5: 0},
		[]uint16{1: 'S', 2: 'S', 3: 'x', 4: 'X'},
	)
	for r, want := range map[rune]keyPress{
		's': {1, 0}, 'S': {1, flagShift}, '!': {3, 0}, 'x': {4, 0}, 'X': {4, flagShift},
	} {
		if got, ok := l[r]; !ok || got != want {
			t.Errorf("%q = %v (%v), want %v", r, got, ok, want)
		}
	}
	for _, r := range []rune{'\r', '\t', ' ', 0} {
		if _, ok := l[r]; ok {
			t.Errorf("%q should not be a character to look up", r)
		}
	}
}

func TestPressAndRelease(t *testing.T) {
	c, err := parseChord("ctrl+shift+t", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctrl, shift := flagControl, flagControl|flagShift
	down, held := c.press(0)
	wantDown := []keyEvent{
		{code: 59, down: true, mod: true, flags: ctrl},
		{code: 56, down: true, mod: true, flags: shift},
		{code: 17, down: true, flags: shift},
	}
	if !reflect.DeepEqual(down, wantDown) || held != shift {
		t.Errorf("press = %v (held %#x), want %v (held %#x)", down, held, wantDown, shift)
	}
	up, held := c.release(held)
	wantUp := []keyEvent{
		{code: 17, flags: shift},
		{code: 56, mod: true, flags: ctrl},
		{code: 59, mod: true, flags: 0},
	}
	if !reflect.DeepEqual(up, wantUp) || held != 0 {
		t.Errorf("release = %v (held %#x), want %v (held 0)", up, held, wantUp)
	}
}

func TestHoldModifiersOnly(t *testing.T) {
	// KeyDown("ctrl+shift") holds both, and what is pressed after goes under both.
	c, _ := parseChord("ctrl+shift", nil)
	evs, held := c.press(0)
	if len(evs) != 2 || held != flagControl|flagShift {
		t.Fatalf("press = %v, held %#x", evs, held)
	}
	for _, e := range evs {
		if !e.mod || !e.down {
			t.Errorf("%v: a modifier goes down as a flag change", e)
		}
	}
	k, _ := parseChord("a", nil)
	evs, _ = k.press(held)
	if evs[0].flags != flagControl|flagShift {
		t.Errorf("a under ctrl+shift carries %#x", evs[0].flags)
	}
	// Releasing them, in reverse: shift first, leaving ctrl, then ctrl.
	evs, held = c.release(held)
	if held != 0 || evs[0].code != 56 || evs[0].flags != flagControl || evs[1].code != 59 || evs[1].flags != 0 {
		t.Errorf("release = %v, held %#x", evs, held)
	}
}

func TestPressKeepsHeldModifiers(t *testing.T) {
	// A modifier already held (a click under shift) is neither pressed again nor
	// let go of by a chord that does not name it.
	c, _ := parseChord("ctrl+l", nil)
	evs, held := c.press(flagShift)
	if held != flagShift|flagControl {
		t.Errorf("held = %#x", held)
	}
	if last := evs[len(evs)-1]; last.flags != flagShift|flagControl {
		t.Errorf("l carries %#x", last.flags)
	}
	_, held = c.release(held)
	if held != flagShift {
		t.Errorf("after release held = %#x, want shift still down", held)
	}
}

func TestImpliedShiftIsOnTheKeyOnly(t *testing.T) {
	c, _ := parseChord("ctrl+L", nil)
	evs, held := c.press(0)
	if held != flagControl {
		t.Errorf("a capital does not hold shift down, held = %#x", held)
	}
	if got := evs[len(evs)-1].flags; got != flagControl|flagShift {
		t.Errorf("L carries %#x, want ctrl and shift", got)
	}
}

// abcLayout is what the system itself said each key types on the ABC layout,
// which is the US one: UCKeyTranslate's answer for key codes 0 to 50, plain
// and with shift, captured from a Mac and not written by hand. A code that
// types no character is left out.
const abcPlain = "0=a 1=s 2=d 3=f 4=h 5=g 6=z 7=x 8=c 9=v 11=b 12=q 13=w 14=e 15=r 16=y 17=t 18=1 19=2 20=3 21=4 22=6 23=5 24== 25=9 26=7 27=- 28=8 29=0 30=] 31=o 32=u 33=[ 34=i 35=p 37=l 38=j 39=' 40=k 41=; 42=\\ 43=, 44=/ 45=n 46=m 47=. 50=`"
const abcShift = "0=A 1=S 2=D 3=F 4=H 5=G 6=Z 7=X 8=C 9=V 11=B 12=Q 13=W 14=E 15=R 16=Y 17=T 18=! 19=@ 20=# 21=$ 22=^ 23=% 24=+ 25=( 26=& 27=_ 28=* 29=) 30=} 31=O 32=U 33={ 34=I 35=P 37=L 38=J 39=\" 40=K 41=: 42=| 43=< 44=? 45=N 46=M 47=> 50=~"

func TestANSITableIsTheSystemsABCLayout(t *testing.T) {
	parse := func(s string) map[uint16]rune {
		m := map[uint16]rune{}
		for _, f := range strings.Fields(s) {
			var code int
			var ch rune
			if _, err := fmt.Sscanf(f[:strings.Index(f, "=")], "%d", &code); err != nil {
				t.Fatalf("%q: %v", f, err)
			}
			ch = []rune(f[strings.Index(f, "=")+1:])[0]
			m[uint16(code)] = ch
		}
		return m
	}
	plain, shifted := parse(abcPlain), parse(abcShift)
	// 51 key codes, less Return, Tab, Space and the ISO key, which type no character.
	if len(plain) != 47 || len(shifted) != 47 {
		t.Fatalf("captured %d and %d keys, want 47 each", len(plain), len(shifted))
	}
	for code, r := range plain {
		if got := ansiKeys[r]; got != (keyPress{code, 0}) {
			t.Errorf("%q: ansiKeys has %v, the system has code %d", r, got, code)
		}
	}
	for code, r := range shifted {
		if got := ansiKeys[r]; got != (keyPress{code, flagShift}) {
			t.Errorf("%q: ansiKeys has %v, the system has code %d with shift", r, got, code)
		}
	}
	// And nothing more than the system has, but the space: which makes it
	// every printable ASCII character, 0x20 to 0x7e, and each once.
	if got, want := len(ansiKeys), len(plain)+len(shifted)+1; got != want || got != 0x7e-0x20+1 {
		t.Errorf("ansiKeys has %d characters, the system %d, ASCII has %d", got, want, 0x7e-0x20+1)
	}
}
