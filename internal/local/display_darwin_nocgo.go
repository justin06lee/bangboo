//go:build darwin && !cgo

package local

import "errors"

// The Mac's screen, pointer and keyboard are reached through CoreGraphics and
// the Accessibility API, and those are reached through cgo.
func newDisplay(State) (Display, error) {
	return nil, errors.New("this bangboo was built without cgo, and the desktop backend on a Mac needs it: " +
		"install the Xcode command line tools (xcode-select --install) and build with CGO_ENABLED=1")
}
