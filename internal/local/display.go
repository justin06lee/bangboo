// Package local is the machine bangboo is running on, as a desk: its own
// screen, pointer and keyboard, with no VM and no hollow host in between.
//
// What a platform has to provide is small and is the Display interface. The
// rest — what a click, a drag or a chord means, screenshots at a size a model
// can use, who may drive the desk and when — is the same everywhere and lives
// in Desk.
package local

import (
	"image"

	"github.com/justin06lee/hollow/api"
)

// Host and ID are how the local desk is named next to hollow's host/id.
const (
	Host = "local"
	ID   = "desktop"
)

// Button is a mouse button.
type Button int

const (
	Left   Button = 1
	Middle Button = 2
	Right  Button = 3
)

// Display is the screen and the ways of acting on it that a platform gives.
//
// Every coordinate is in logical pixels: the space the pointer moves in and
// the screenshot is drawn in. On a Retina display that is points, not the
// panel's pixels, so a point in a screenshot is a point to click.
type Display interface {
	// Size is the main display, in logical pixels.
	Size() (w, h int, err error)
	// Capture is the main display as an image exactly Size big, with the
	// pointer drawn on it when cursor is set.
	Capture(cursor bool) (*image.RGBA, error)
	// Pointer is where the pointer is.
	Pointer() (x, y int, err error)

	// MoveTo puts the pointer at x, y.
	MoveTo(x, y int) error
	// Button presses or releases a button where the pointer is. Presses of
	// the same button in quick succession at one spot must count as a double
	// or triple click to the application receiving them.
	Button(b Button, down bool) error
	// Scroll turns the wheel by notches: positive dy reveals what is further
	// down the page, positive dx what is further right. A notch is about
	// three lines.
	Scroll(dx, dy int) error

	// KeyDown and KeyUp press and release a chord written as xdotool writes
	// it: keys joined by +, such as ctrl+l, alt+F4, shift, Return, Page_Down,
	// super (the Command key on a Mac). Down presses modifiers first, up
	// releases them last, so KeyDown("ctrl+shift") holds both.
	KeyDown(chord string) error
	KeyUp(chord string) error
	// Type enters text as typed characters, whatever the keyboard layout.
	Type(text string) error

	// Windows lists the open top-level windows, back to front, in logical
	// pixels. IDs are whatever WindowAction takes back.
	Windows() ([]api.Window, error)
	// WindowAction is activate (raise and focus) or close.
	WindowAction(id, action string) error

	Clipboard() (string, error)
	SetClipboard(text string) error
}
