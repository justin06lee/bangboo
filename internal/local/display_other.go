//go:build !darwin && !linux

package local

import (
	"fmt"
	"runtime"
)

func newDisplay(State) (Display, error) {
	return nil, fmt.Errorf("bangboo cannot drive the desktop on %s yet: macOS and Linux (X11) only", runtime.GOOS)
}
