//go:build darwin

package local

import (
	"image"
	"image/color"
	"image/draw"
	"strings"
	"testing"
)

func gray(w, h int, v uint8) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.RGBA{v, v, v, 255}}, image.Point{}, draw.Src)
	return img
}

func TestIsFlat(t *testing.T) {
	img := gray(50, 40, 90)
	if !isFlat(img) {
		t.Error("one gray is flat")
	}
	// One pixel that differs, anywhere, is a screen.
	for _, p := range []image.Point{{0, 0}, {1, 0}, {49, 39}, {25, 20}} {
		img := gray(50, 40, 90)
		img.SetRGBA(p.X, p.Y, color.RGBA{91, 90, 90, 255})
		if isFlat(img) {
			t.Errorf("a pixel at %v differs, and it is not flat", p)
		}
	}
	// A black screen is flat too: nothing to look at, and better said.
	if !isFlat(gray(10, 10, 0)) {
		t.Error("black is flat")
	}
	if !isFlat(image.NewRGBA(image.Rect(0, 0, 0, 0))) {
		t.Error("nothing is flat")
	}
}

func TestDrawPointer(t *testing.T) {
	img := gray(100, 100, 128)
	drawPointer(img, 40, 30)
	// The hotspot, the top left, is on the outline.
	if got := img.RGBAAt(40, 30); got != (color.RGBA{0, 0, 0, 255}) {
		t.Errorf("hotspot = %v, want black", got)
	}
	// There is a white inside, and a black outline, and nothing else drawn.
	var black, white, untouched int
	for y := 0; y < 100; y++ {
		for x := 0; x < 100; x++ {
			switch img.RGBAAt(x, y) {
			case color.RGBA{0, 0, 0, 255}:
				black++
			case color.RGBA{255, 255, 255, 255}:
				white++
			case color.RGBA{128, 128, 128, 255}:
				untouched++
			default:
				t.Fatalf("pixel %d,%d is %v", x, y, img.RGBAAt(x, y))
			}
		}
	}
	if black == 0 || white == 0 || black+white != drawnPixels() {
		t.Errorf("black %d, white %d, want %d drawn in all", black, white, drawnPixels())
	}
	// Outside the arrow's box, the picture is as it was.
	for _, p := range []image.Point{{39, 30}, {40, 29}, {52, 30}, {40, 49}, {0, 0}, {99, 99}} {
		if got := img.RGBAAt(p.X, p.Y); got != (color.RGBA{128, 128, 128, 255}) {
			t.Errorf("%v = %v, outside the pointer and changed", p, got)
		}
	}
}

func drawnPixels() int {
	n := 0
	for _, row := range pointerShape {
		n += len(row) - strings.Count(row, " ")
	}
	return n
}

func TestDrawPointerClips(t *testing.T) {
	// At an edge, past an edge, and nowhere near: none of it may panic, and what
	// is on the image is drawn.
	img := gray(30, 30, 128)
	for _, p := range []image.Point{{28, 28}, {29, 29}, {-5, -5}, {-100, 10}, {10, -100}, {500, 500}, {30, 0}, {0, 30}} {
		drawPointer(img, p.X, p.Y)
	}
	if got := img.RGBAAt(29, 29); got == (color.RGBA{128, 128, 128, 255}) {
		t.Error("the hotspot in the last corner is on the image and should be drawn")
	}
	// Bounds that do not begin at 0, as a sub-image's do.
	sub := gray(100, 100, 128).SubImage(image.Rect(10, 10, 60, 60)).(*image.RGBA)
	drawPointer(sub, 5, 5)
	if got := sub.RGBAAt(15, 15); got != (color.RGBA{0, 0, 0, 255}) {
		t.Errorf("hotspot in a sub-image = %v", got)
	}
}

func TestPermissionErrorsSayWhatAndToWhom(t *testing.T) {
	for name, err := range map[string]error{
		"screen":        errScreenRecording,
		"accessibility": errAccessibility("press keys"),
		"flat":          errFlat("display"),
	} {
		msg := err.Error()
		for _, want := range []string{"Privacy & Security", "System Settings", "the app running bangboo", "terminal", "harness"} {
			if !strings.Contains(msg, want) {
				t.Errorf("%s error lacks %q: %s", name, want, msg)
			}
		}
	}
	if !strings.Contains(errScreenRecording.Error(), "Screen Recording") || !strings.Contains(errScreenRecording.Error(), "reopen") {
		t.Errorf("the screen error should name Screen Recording and say to reopen the app: %v", errScreenRecording)
	}
	if !strings.Contains(errAccessibility("press keys").Error(), "cannot press keys") ||
		!strings.Contains(errAccessibility("press keys").Error(), "Accessibility") {
		t.Errorf("the accessibility error should name Accessibility and what was tried: %v", errAccessibility("press keys"))
	}
}
