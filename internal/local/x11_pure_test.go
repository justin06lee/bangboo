package local

import (
	"reflect"
	"strings"
	"testing"
)

// env is an environment of the names and values given, for getenv.
func env(kv ...string) func(string) string {
	m := map[string]string{}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return func(k string) string { return m[k] }
}

func TestX11DisplayName(t *testing.T) {
	socket := func(exists bool) func(string) bool {
		return func(p string) bool { return exists && p == x11Socket0 }
	}

	tests := []struct {
		name    string
		env     func(string) string
		socket  bool
		want    string
		wantErr string
	}{
		{"DISPLAY wins", env("DISPLAY", ":1"), true, ":1", ""},
		{"DISPLAY over a Wayland session, which is XWayland", env("DISPLAY", ":0", "WAYLAND_DISPLAY", "wayland-0"), false, ":0", ""},
		{"DISPLAY is trimmed", env("DISPLAY", " :2 "), false, ":2", ""},
		{"no DISPLAY but a server on :0", env(), true, ":0", ""},
		{"nothing at all", env(), false, "", "no X display"},
		{"an empty DISPLAY is none", env("DISPLAY", ""), false, "", "no X display"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := x11DisplayName(tc.env, socket(tc.socket))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want one saying %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestWaylandSession(t *testing.T) {
	tests := []struct {
		name string
		env  func(string) string
		want bool
	}{
		{"an X11 session", env("DISPLAY", ":0"), false},
		{"Wayland, even with XWayland's DISPLAY beside it", env("DISPLAY", ":0", "WAYLAND_DISPLAY", "wayland-0"), true},
		{"Wayland alone", env("WAYLAND_DISPLAY", "wayland-1"), true},
		{"told x11", env("WAYLAND_DISPLAY", "wayland-0", "DISPLAY", ":0", "BANGBOO_DISPLAY", "X11"), false},
		{"told wayland", env("DISPLAY", ":0", "BANGBOO_DISPLAY", "wayland"), true},
		{"nothing at all", env(), false},
	}
	for _, tc := range tests {
		if got := waylandSession(tc.env); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestDecodeBGRX(t *testing.T) {
	f := pixelFormat{bpp: 32, pad: 32, red: 0xff0000, green: 0xff00, blue: 0xff}
	// Two pixels, B G R X each, as an Xorg server at depth 24 sends them.
	img, err := f.decode([]byte{0x30, 0x20, 0x10, 0x00, 0x03, 0x02, 0x01, 0x7f}, 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []uint8{0x10, 0x20, 0x30, 0xff, 0x01, 0x02, 0x03, 0xff}
	if !reflect.DeepEqual(img.Pix, want) {
		t.Fatalf("pix = %x, want %x", img.Pix, want)
	}
}

func TestDecodeUnknownMasksAreBGRX(t *testing.T) {
	// A server whose visual could not be found still gets the layout nearly
	// every one has, and not a black screen.
	f := pixelFormat{bpp: 32, pad: 32}
	img, err := f.decode([]byte{0x30, 0x20, 0x10, 0x00}, 1, 1)
	if err != nil || img.Pix[0] != 0x10 || img.Pix[2] != 0x30 {
		t.Fatalf("pix = %x, %v", img.Pix, err)
	}
}

func TestDecodeMSBFirst(t *testing.T) {
	f := pixelFormat{bpp: 32, pad: 32, msbFirst: true, red: 0xff0000, green: 0xff00, blue: 0xff}
	img, err := f.decode([]byte{0x00, 0x10, 0x20, 0x30}, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if want := []uint8{0x10, 0x20, 0x30, 0xff}; !reflect.DeepEqual(img.Pix, want) {
		t.Fatalf("pix = %x, want %x", img.Pix, want)
	}
}

func TestDecode565WithRowPadding(t *testing.T) {
	f := pixelFormat{bpp: 16, pad: 32, red: 0xf800, green: 0x07e0, blue: 0x001f}
	// Three pixels a row take six bytes and the server pads rows to four-byte
	// multiples: eight, so the second row starts at byte 8.
	row := func(px ...uint16) []byte {
		b := make([]byte, 8)
		for i, p := range px {
			b[i*2], b[i*2+1] = byte(p), byte(p>>8)
		}
		return b
	}
	data := append(row(0xf800, 0x07e0, 0x001f), row(0xffff, 0x0000, 0x8410)...)
	img, err := f.decode(data, 3, 2)
	if err != nil {
		t.Fatal(err)
	}
	want := []uint8{
		255, 0, 0, 255, 0, 255, 0, 255, 0, 0, 255, 255,
		255, 255, 255, 255, 0, 0, 0, 255, 131, 129, 131, 255,
	}
	if !reflect.DeepEqual(img.Pix, want) {
		t.Fatalf("pix = %v, want %v", img.Pix, want)
	}
}

func TestDecodeRejectsWhatItCannotRead(t *testing.T) {
	if _, err := (pixelFormat{bpp: 8, pad: 8}).decode(make([]byte, 4), 2, 2); err == nil {
		t.Error("8 bits per pixel is a palette, not colour")
	}
	if _, err := (pixelFormat{bpp: 32, pad: 32}).decode(make([]byte, 4), 2, 2); err == nil || !strings.Contains(err.Error(), "short") {
		t.Errorf("a short image gave %v", err)
	}
	if _, err := (pixelFormat{bpp: 32, pad: 32}).decode(nil, 0, 0); err == nil {
		t.Error("an empty screen has nothing to capture")
	}
}

func TestParseWindowID(t *testing.T) {
	for in, want := range map[string]uint32{"41943046": 41943046, "0x2800006": 0x2800006, " 12 ": 12, "0X10": 16, "010": 10} {
		got, err := parseWindowID(in)
		if err != nil || got != want {
			t.Errorf("parseWindowID(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "abc", "-1", "0x", "99999999999"} {
		if _, err := parseWindowID(in); err == nil {
			t.Errorf("parseWindowID(%q) should fail", in)
		}
	}
}

func TestWMClass(t *testing.T) {
	for in, want := range map[string]string{
		"xterm\x00XTerm\x00":           "XTerm",
		"Navigator\x00firefox\x00":     "firefox",
		"alone\x00":                    "alone",
		"":                             "",
		"chromium\x00Chromium-browser": "Chromium-browser",
		"\x00\x00":                     "",
		"a\x00b\x00c\x00":              "b",
	} {
		if got := wmClass([]byte(in)); got != want {
			t.Errorf("wmClass(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWindowText(t *testing.T) {
	if got := windowText([]byte("héllo → 日本")); got != "héllo → 日本" {
		t.Errorf("utf-8 title mangled: %q", got)
	}
	// A WM_NAME in Latin-1: "café" with a lone 0xe9.
	if got := windowText([]byte("caf\xe9")); got != "café" {
		t.Errorf("latin-1 title = %q", got)
	}
}
