//go:build darwin

package local

import (
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func TestClickTracker(t *testing.T) {
	const within = 500 * time.Millisecond
	t0 := time.Unix(1000, 0)
	at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }

	type press struct {
		b    Button
		x, y float64
		ms   int
		want int
	}
	tests := []struct {
		name string
		seq  []press
	}{
		{"single", []press{{Left, 10, 10, 0, 1}}},
		{"double", []press{{Left, 10, 10, 0, 1}, {Left, 10, 10, 60, 2}}},
		{"triple", []press{{Left, 10, 10, 0, 1}, {Left, 10, 10, 60, 2}, {Left, 10, 10, 120, 3}}},
		{"a fourth keeps counting", []press{
			{Left, 1, 1, 0, 1}, {Left, 1, 1, 50, 2}, {Left, 1, 1, 100, 3}, {Left, 1, 1, 150, 4}}},
		{"too slow", []press{{Left, 10, 10, 0, 1}, {Left, 10, 10, 501, 1}}},
		{"just in time", []press{{Left, 10, 10, 0, 1}, {Left, 10, 10, 500, 2}}},
		{"measured press to press, so a slow run of quick pairs holds", []press{
			{Left, 10, 10, 0, 1}, {Left, 10, 10, 400, 2}, {Left, 10, 10, 800, 3}}},
		{"another button starts over", []press{{Left, 10, 10, 0, 1}, {Right, 10, 10, 60, 1}, {Right, 10, 10, 120, 2}}},
		{"another button breaks the left run", []press{{Left, 10, 10, 0, 1}, {Right, 10, 10, 60, 1}, {Left, 10, 10, 120, 1}}},
		{"within 5 points", []press{{Left, 10, 10, 0, 1}, {Left, 15, 5, 60, 2}}},
		{"6 points away", []press{{Left, 10, 10, 0, 1}, {Left, 16, 10, 60, 1}}},
		{"6 points away vertically", []press{{Left, 10, 10, 0, 1}, {Left, 10, 4, 60, 1}}},
		{"fractions of a point count", []press{{Left, 10.4, 10.4, 0, 1}, {Left, 15.4, 10.4, 60, 2}, {Left, 15.5, 10.4, 90, 1}}},
		{"a crawl is not one click", []press{
			{Left, 10, 10, 0, 1}, {Left, 14, 10, 60, 2}, {Left, 18, 10, 120, 1}}},
		{"a new run starts where it began", []press{
			{Left, 10, 10, 0, 1}, {Left, 40, 10, 60, 1}, {Left, 44, 10, 120, 2}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var tr clickTracker
			for i, p := range tc.seq {
				if got := tr.press(p.b, p.x, p.y, at(p.ms), within); got != p.want {
					t.Errorf("press %d (%v at %g,%g +%dms) = %d, want %d", i, p.b, p.x, p.y, p.ms, got, p.want)
				}
			}
		})
	}
}

func TestCGButton(t *testing.T) {
	for b, want := range map[Button]int{Left: 0, Right: 1, Middle: 2} {
		if got, err := cgButton(b); err != nil || got != want {
			t.Errorf("cgButton(%d) = %d, %v; want %d", b, got, err, want)
		}
	}
	if _, err := cgButton(0); err == nil {
		t.Error("button 0 should be refused")
	}
}

func TestCheckPoint(t *testing.T) {
	const w, h = 1680, 1050
	for _, tc := range []struct {
		x, y int
		ok   bool
	}{
		{0, 0, true}, {w - 1, h - 1, true}, {840, 525, true},
		{-1, 0, false}, {0, -1, false}, {w, 0, false}, {0, h, false}, {5000, 5000, false},
	} {
		err := checkPoint(tc.x, tc.y, w, h)
		if (err == nil) != tc.ok {
			t.Errorf("checkPoint(%d,%d) = %v, want ok=%v", tc.x, tc.y, err, tc.ok)
		}
	}
	if err := checkPoint(2000, 10, w, h); !strings.Contains(err.Error(), "1680x1050") {
		t.Errorf("the error should say how big the screen is: %v", err)
	}
}

func TestScrollLines(t *testing.T) {
	// CoreGraphics counts up and left as positive; the desk counts down and
	// right, in notches of three lines.
	for _, tc := range []struct {
		dx, dy         int
		vertical, horz int32
	}{
		{0, 1, -3, 0},
		{0, -1, 3, 0},
		{1, 0, 0, -3},
		{-2, 0, 0, 6},
		{2, 5, -15, -6},
		{0, 0, 0, 0},
		{0, 1 << 30, -maxNotches * 3, 0},
		{-(1 << 30), 0, 0, maxNotches * 3},
	} {
		v, h := scrollLines(tc.dx, tc.dy)
		if v != tc.vertical || h != tc.horz {
			t.Errorf("scrollLines(%d, %d) = %d, %d; want %d, %d", tc.dx, tc.dy, v, h, tc.vertical, tc.horz)
		}
	}
}

// keys renders a plan as text a table can hold: "a" is a key with a
// character, "Return" and "Tab" are keys, and "[é]" is a run.
func planText(steps []typeStep) []string {
	var out []string
	for _, s := range steps {
		switch {
		case s.key && s.code == keyReturn:
			out = append(out, "Return")
		case s.key && s.code == keyTab:
			out = append(out, "Tab")
		case s.key && s.flags&flagShift != 0:
			out = append(out, "shift+"+string(utf16.Decode(s.text)))
		case s.key:
			out = append(out, string(utf16.Decode(s.text)))
		default:
			out = append(out, "["+string(utf16.Decode(s.text))+"]")
		}
	}
	return out
}

func TestTypePlan(t *testing.T) {
	tests := []struct {
		name, in string
		want     []string
	}{
		{"ascii is keys", "hi", []string{"h", "i"}},
		{"capitals carry shift", "Hi", []string{"shift+H", "i"}},
		{"symbols", "a@1", []string{"a", "shift+@", "1"}},
		{"space is a key", "a b", []string{"a", " ", "b"}},
		{"newline is Return", "a\nb", []string{"a", "Return", "b"}},
		{"crlf is one Return", "a\r\nb", []string{"a", "Return", "b"}},
		{"lone cr is Return", "a\rb", []string{"a", "Return", "b"}},
		{"blank lines", "\n\n", []string{"Return", "Return"}},
		{"tab is Tab", "a\tb", []string{"a", "Tab", "b"}},
		{"other controls are nothing", "a\x00\x07\x1b\x7fb", []string{"a", "b"}},
		{"accents are a run", "é", []string{"[é]"}},
		{"a run ends at a key", "héllo", []string{"h", "[é]", "l", "l", "o"}},
		{"cjk stays together", "日本語", []string{"[日本語]"}},
		{"emoji is one character in two units", "a😀b", []string{"a", "[😀]", "b"}},
		{"a run ends at a newline", "日本\n語", []string{"[日本]", "Return", "[語]"}},
		{"empty", "", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := planText(typePlan(tc.in, nil))
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("typePlan(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestTypePlanRunsAreCutShort(t *testing.T) {
	// 45 characters no key types: runs of at most 20 units.
	steps := typePlan(strings.Repeat("日", 45), nil)
	var lens []int
	for _, s := range steps {
		lens = append(lens, len(s.text))
	}
	if !reflect.DeepEqual(lens, []int{20, 20, 5}) {
		t.Errorf("run lengths = %v", lens)
	}
	// A pair of units is never split across two events, even where the limit lands.
	steps = typePlan(strings.Repeat("日", 19)+"😀"+"日", nil)
	for i, s := range steps {
		if len(s.text) > maxRun {
			t.Errorf("step %d has %d units", i, len(s.text))
		}
		if got := utf16.Decode(s.text); strings.ContainsRune(string(got), '�') {
			t.Errorf("step %d split a surrogate pair: %q", i, string(got))
		}
	}
	if len(steps) != 2 || len(steps[0].text) != 19 {
		t.Errorf("want 19 units then 3, got %d steps", len(steps))
	}
}

func TestTypePlanUsesTheLayout(t *testing.T) {
	// On this layout j is where ANSI has c, and there is no key for #.
	l := layoutFrom([]uint16{8: 'j', 5: 'h'}, []uint16{8: 'J'})
	steps := typePlan("jJ#h", l)
	want := []typeStep{
		{code: 8, text: []uint16{'j'}, key: true},
		{code: 8, flags: flagShift, text: []uint16{'J'}, key: true},
		{text: []uint16{'#'}},
		{code: 5, text: []uint16{'h'}, key: true},
	}
	if !reflect.DeepEqual(steps, want) {
		t.Errorf("typePlan = %+v, want %+v", steps, want)
	}
	// # is a run and not the ANSI key for it, which is another key here.
	if steps[2].key {
		t.Error("a character the layout has no key for is not typed with a guess")
	}
}

func TestTypePlanASCIIKeyCodesAreRight(t *testing.T) {
	// The code sent for each is the one of the physical key.
	for _, tc := range []struct {
		ch    string
		code  uint16
		flags uint64
	}{{"a", 0, 0}, {"A", 0, flagShift}, {"1", 18, 0}, {"!", 18, flagShift}, {".", 47, 0}, {">", 47, flagShift}} {
		s := typePlan(tc.ch, nil)
		if len(s) != 1 || s[0].code != tc.code || s[0].flags != tc.flags || !s[0].key {
			t.Errorf("%q = %+v, want code %d flags %#x", tc.ch, s, tc.code, tc.flags)
		}
	}
}
