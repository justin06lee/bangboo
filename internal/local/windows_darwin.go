//go:build darwin

package local

import (
	"fmt"
	"math"
	"strconv"

	"github.com/justin06lee/hollow/api"
)

// rawWindow is a window as CoreGraphics lists it, before anything is decided
// about it. Windows come front to back.
type rawWindow struct {
	id         uint32
	pid        int
	layer      int
	alpha      float64
	x, y, w, h float64
	owner      string
	title      string
}

// keepWindow is whether a window is one a person would call a window. The
// list has everything that is drawn: the menu bar, the Dock, the pointer's own
// window, every menu bar extra and an app's invisible helper. Those are on
// other layers, or are nothing to look at. A window that is not on the main
// display is not on the screen that the desk is, so it is left out too.
func keepWindow(w rawWindow, screenW, screenH int) bool {
	if w.layer != 0 || w.alpha <= 0 || w.w <= 1 || w.h <= 1 {
		return false
	}
	return w.x < float64(screenW) && w.y < float64(screenH) && w.x+w.w > 0 && w.y+w.h > 0
}

// listWindows is the windows of the desk, back to front, from the front-to-back
// list the system gives. frontPID is the app that has the keyboard, or -1 when
// that is not known, and then the frontmost window is taken to be the active
// one, which is nearly always so. Active is the frontmost window of the
// frontmost app, and no window when that app has none on the screen.
func listWindows(raw []rawWindow, frontPID, screenW, screenH int) []api.Window {
	var kept []rawWindow
	for _, w := range raw {
		if keepWindow(w, screenW, screenH) {
			kept = append(kept, w)
		}
	}
	active := -1
	for i, w := range kept {
		if frontPID < 0 || w.pid == frontPID {
			active = i
			break
		}
	}
	out := make([]api.Window, 0, len(kept))
	for i := len(kept) - 1; i >= 0; i-- {
		w := kept[i]
		out = append(out, api.Window{
			ID: strconv.FormatUint(uint64(w.id), 10), Title: w.title, Class: w.owner,
			X: round(w.x), Y: round(w.y), Width: round(w.w), Height: round(w.h),
			Active: i == active,
		})
	}
	return out
}

func round(f float64) int { return int(math.Round(f)) }

// What the window calls in C say, as bb_window_action returns them.
const (
	winOK = iota
	winNoWindow
	winNotTrusted
	winNoAXWindow
	winNoCloseButton
	winAXFailed
)

// windowError is what a window action's answer means to the agent that asked.
func windowError(rc, detail int, id, action string) error {
	switch rc {
	case winOK:
		return nil
	case winNoWindow:
		return fmt.Errorf("window %s is gone: it was closed, or it is on another Space", id)
	case winNotTrusted:
		return errAccessibility("raise or close windows")
	case winNoAXWindow:
		return fmt.Errorf("window %s cannot be reached from here: its app does not show it to Accessibility (it may be on another Space, or belong to an app that hides its windows)", id)
	case winNoCloseButton:
		return fmt.Errorf("window %s has no close button to press: it is a panel or a sheet, or cannot be closed", id)
	}
	return fmt.Errorf("its app would not %s window %s (Accessibility error %d)", action, id, detail)
}
