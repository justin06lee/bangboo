package local

// The X11 backend's decisions that need no X server: which display to talk
// to, how the server's pixels become an image, how a window property reads.
// They sit in a file of their own, not tagged for Linux, so that they are
// tested wherever the code is written and not only where it can run.

import (
	"errors"
	"fmt"
	"image"
	"math/bits"
	"strconv"
	"strings"
	"unicode/utf8"
)

// x11Socket0 is where the server for display :0 listens.
const x11Socket0 = "/tmp/.X11-unix/X0"

// waylandSession is whether the desktop is Wayland's, which is driven through
// its portal (wayland.go) rather than as X: XWayland's DISPLAY is often set
// beside it, but a rootless XWayland has no picture of the whole screen and
// reaches no window but its own. BANGBOO_DISPLAY=x11 or =wayland says which,
// for a desktop that is both or a test that needs one.
func waylandSession(getenv func(string) string) bool {
	switch strings.ToLower(strings.TrimSpace(getenv("BANGBOO_DISPLAY"))) {
	case "x11":
		return false
	case "wayland":
		return true
	}
	return getenv("WAYLAND_DISPLAY") != ""
}

// x11DisplayName is the display to drive: DISPLAY when it is set. Failing
// that, :0 is a guess worth making only when a server is plainly listening
// there.
func x11DisplayName(getenv func(string) string, socketExists func(string) bool) (string, error) {
	if d := strings.TrimSpace(getenv("DISPLAY")); d != "" {
		return d, nil
	}
	if socketExists(x11Socket0) {
		return ":0", nil
	}
	return "", errors.New("no X display to drive: DISPLAY is not set and nothing is listening on :0; run bangboo inside the desktop session, or set DISPLAY")
}

// pixelFormat is how the server lays out the pixels of the root window: the
// pixmap format for its depth, and the masks of its visual. A ZPixmap is
// whatever the server likes, not always the four bytes B G R X that nearly
// every one likes.
type pixelFormat struct {
	bpp, pad         int  // bits per pixel, and each row's padding in bits
	msbFirst         bool // byte order of a pixel
	red, green, blue uint32
}

// decode turns a ZPixmap of w x h into an RGBA image.
func (f pixelFormat) decode(data []byte, w, h int) (*image.RGBA, error) {
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("a screen of %dx%d has nothing to capture", w, h)
	}
	if f.bpp != 16 && f.bpp != 24 && f.bpp != 32 {
		return nil, fmt.Errorf("%d bits per pixel is not supported; run the display in 24-bit colour", f.bpp)
	}
	pad := f.pad
	if pad <= 0 {
		pad = 32
	}
	stride := (w*f.bpp + pad - 1) / pad * pad / 8
	if len(data) < stride*h {
		return nil, fmt.Errorf("short image: %d bytes for %dx%d", len(data), w, h)
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	pix := img.Pix

	if f.red == 0 && f.green == 0 && f.blue == 0 {
		f.red, f.green, f.blue = 0xff0000, 0x00ff00, 0x0000ff
	}
	if f.bpp == 32 && !f.msbFirst && f.red == 0xff0000 && f.green == 0x00ff00 && f.blue == 0x0000ff {
		// The case every desktop is in, kept out of the general loop below.
		for y := 0; y < h; y++ {
			src, dst := data[y*stride:], pix[y*img.Stride:]
			for x := 0; x < w; x++ {
				dst[x*4+0] = src[x*4+2]
				dst[x*4+1] = src[x*4+1]
				dst[x*4+2] = src[x*4+0]
				dst[x*4+3] = 0xff
			}
		}
		return img, nil
	}

	n := f.bpp / 8
	rs, gs, bs := bits.TrailingZeros32(f.red), bits.TrailingZeros32(f.green), bits.TrailingZeros32(f.blue)
	rn, gn, bn := bits.OnesCount32(f.red), bits.OnesCount32(f.green), bits.OnesCount32(f.blue)
	for y := 0; y < h; y++ {
		src, dst := data[y*stride:], pix[y*img.Stride:]
		for x := 0; x < w; x++ {
			var v uint32
			if f.msbFirst {
				for i := 0; i < n; i++ {
					v = v<<8 | uint32(src[x*n+i])
				}
			} else {
				for i := n - 1; i >= 0; i-- {
					v = v<<8 | uint32(src[x*n+i])
				}
			}
			dst[x*4+0] = channel8((v&f.red)>>rs, rn)
			dst[x*4+1] = channel8((v&f.green)>>gs, gn)
			dst[x*4+2] = channel8((v&f.blue)>>bs, bn)
			dst[x*4+3] = 0xff
		}
	}
	return img, nil
}

// channel8 widens an n-bit channel to eight bits, so that full is 255 in
// 565 colour as it is in 888.
func channel8(v uint32, n int) uint8 {
	switch {
	case n <= 0:
		return 0
	case n >= 8:
		return uint8(v >> (n - 8))
	}
	return uint8(v * 255 / (1<<n - 1))
}

// parseWindowID reads a window id as Windows writes it, in decimal, and as
// other tools write it, in hex.
func parseWindowID(id string) (uint32, error) {
	s := strings.TrimSpace(id)
	base := 10
	if rest, ok := strings.CutPrefix(strings.ToLower(s), "0x"); ok {
		s, base = rest, 16
	}
	n, err := strconv.ParseUint(s, base, 32)
	if err != nil {
		return 0, fmt.Errorf("window id %q is not a number; list the windows again", id)
	}
	return uint32(n), nil
}

// wmClass is a window's class as people know it. WM_CLASS is
// "instance\0Class\0", and the second is the one that reads as a program's
// name (XTerm, Chromium); the first is only what it was started as.
func wmClass(prop []byte) string {
	var parts []string
	for _, p := range strings.Split(string(prop), "\x00") {
		if p != "" {
			parts = append(parts, p)
		}
	}
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	}
	return parts[1]
}

// windowText is a title property as text. _NET_WM_NAME is UTF-8 by rule; the
// old WM_NAME is Latin-1 unless the client says otherwise, and most say nothing.
func windowText(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	r := make([]rune, len(b))
	for i, c := range b {
		r[i] = rune(c)
	}
	return string(r)
}
