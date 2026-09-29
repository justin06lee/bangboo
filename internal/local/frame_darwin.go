//go:build darwin

package local

import (
	"errors"
	"image"
	"image/color"
)

// What macOS asks for is granted to an app, and for a program run from a
// terminal that app is the terminal, or whatever launched bangboo: an agent's
// harness, an editor. So the errors name who to grant it to, and not only what.
const grantTo = "the app running bangboo (your terminal, or the agent harness that launched it)"

var errScreenRecording = errors.New("bangboo cannot see the screen: Screen Recording is not granted. " +
	"Grant it to " + grantTo + " in System Settings > Privacy & Security > Screen Recording " +
	"(named Screen & System Audio Recording on macOS 15 and later), then quit and reopen that app, " +
	"because macOS only lets a program capture the screen once it has been restarted with the grant")

// errAccessibility is for what needs Accessibility, which is all of driving the
// desktop; what is what was being tried.
func errAccessibility(what string) error {
	return errors.New("bangboo cannot " + what + ": Accessibility is not granted. " +
		"Grant it to " + grantTo + " in System Settings > Privacy & Security > Accessibility, " +
		"then try again")
}

var errNoDisplay = errors.New("there is no display: bangboo drives the desktop of a Mac that is logged in at its screen, and not one reached only over SSH")

// errFlat is a capture that came back as one flat color. macOS does not refuse
// a capture without permission; it hands back the wallpaper, or nothing. A real
// desktop is never one color, so this says what the blank probably means
// instead of passing it on as a screenshot.
func errFlat(how string) error {
	return errors.New("the screen capture (" + how + ") came back as one flat color, which a desktop almost never is: " +
		"the display is asleep or locked, or a full-screen app really is showing one color, or Screen Recording is not really granted to " + grantTo +
		"; if it is the last, grant it in System Settings > Privacy & Security > Screen Recording, then quit and reopen that app")
}

// isFlat is whether every pixel is the first one. A real screen ends the scan
// at once, so it costs nothing when it matters.
func isFlat(img *image.RGBA) bool {
	p := img.Pix
	if len(p) < 8 {
		return true
	}
	r, g, b := p[0], p[1], p[2]
	for i := 4; i+2 < len(p); i += 4 {
		if p[i] != r || p[i+1] != g || p[i+2] != b {
			return false
		}
	}
	return true
}

// pointerShape is the arrow, hotspot at its top left: X is the outline, . the
// inside. Drawn by us because the capture does not have the pointer in it.
var pointerShape = []string{
	"X           ",
	"XX          ",
	"X.X         ",
	"X..X        ",
	"X...X       ",
	"X....X      ",
	"X.....X     ",
	"X......X    ",
	"X.......X   ",
	"X........X  ",
	"X.....XXXXX ",
	"X..X..X     ",
	"X.X X..X    ",
	"XX  X..X    ",
	"X    X..X   ",
	"     X..X   ",
	"      X..X  ",
	"      X..X  ",
	"       XX   ",
}

// drawPointer puts the arrow at x, y, clipped to the image. The image is in
// points, so the arrow is drawn at the size a real one has in points.
func drawPointer(img *image.RGBA, x, y int) {
	b := img.Bounds()
	black, white := color.RGBA{0, 0, 0, 255}, color.RGBA{255, 255, 255, 255}
	for dy, row := range pointerShape {
		for dx, c := range row {
			p := image.Pt(b.Min.X+x+dx, b.Min.Y+y+dy)
			if !p.In(b) {
				continue
			}
			switch c {
			case 'X':
				img.SetRGBA(p.X, p.Y, black)
			case '.':
				img.SetRGBA(p.X, p.Y, white)
			}
		}
	}
}
