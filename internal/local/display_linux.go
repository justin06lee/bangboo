package local

import "errors"

// A stand-in until the X11 display lands.
func newDisplay() (Display, error) { return nil, errors.New("X11 display not written yet") }
