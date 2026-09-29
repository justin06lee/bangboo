package local

import "errors"

// A stand-in until the macOS display lands.
func newDisplay() (Display, error) { return nil, errors.New("macOS display not written yet") }
