//go:build darwin

package local

import (
	"reflect"
	"strings"
	"testing"

	"github.com/justin06lee/hollow/api"
)

func win(id uint32, pid int, x, y, w, h float64) rawWindow {
	return rawWindow{id: id, pid: pid, alpha: 1, x: x, y: y, w: w, h: h, owner: "App", title: "T"}
}

func ids(ws []api.Window) []string {
	var out []string
	for _, w := range ws {
		out = append(out, w.ID)
	}
	return out
}

func TestKeepWindow(t *testing.T) {
	const sw, sh = 1680, 1050
	tests := []struct {
		name string
		w    rawWindow
		keep bool
	}{
		{"an ordinary window", win(1, 1, 100, 100, 800, 600), true},
		{"partly off the screen", win(1, 1, -200, -50, 800, 600), true},
		{"the menu bar's layer", func() rawWindow { w := win(1, 1, 0, 0, sw, 24); w.layer = 24; return w }(), false},
		{"the dock's layer", func() rawWindow { w := win(1, 1, 0, 900, sw, 100); w.layer = 20; return w }(), false},
		{"a floating panel's layer", func() rawWindow { w := win(1, 1, 0, 0, 200, 200); w.layer = 3; return w }(), false},
		{"invisible", func() rawWindow { w := win(1, 1, 0, 0, 800, 600); w.alpha = 0; return w }(), false},
		{"one point wide", win(1, 1, 0, 0, 1, 600), false},
		{"one point high", win(1, 1, 0, 0, 800, 1), false},
		{"nothing", win(1, 1, 0, 0, 0, 0), false},
		{"wholly right of the screen", win(1, 1, sw, 0, 500, 500), false},
		{"wholly below the screen", win(1, 1, 0, sh, 500, 500), false},
		{"wholly left of the screen", win(1, 1, -500, 0, 500, 500), false},
		{"wholly above the screen", win(1, 1, 0, -500, 500, 500), false},
		{"touching the last column", win(1, 1, sw-1, 0, 500, 500), true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := keepWindow(tc.w, sw, sh); got != tc.keep {
				t.Errorf("keepWindow = %v, want %v", got, tc.keep)
			}
		})
	}
}

func TestListWindowsIsBackToFront(t *testing.T) {
	// The system says front to back; the desk wants the other way about.
	front := []rawWindow{win(30, 3, 0, 0, 500, 500), win(20, 2, 10, 10, 500, 500), win(10, 1, 20, 20, 500, 500)}
	got := listWindows(front, -1, 1680, 1050)
	if want := []string{"10", "20", "30"}; !reflect.DeepEqual(ids(got), want) {
		t.Errorf("order = %v, want %v", ids(got), want)
	}
}

func TestListWindowsFields(t *testing.T) {
	raw := []rawWindow{{id: 42, pid: 7, alpha: 1, x: 10.4, y: 20.6, w: 800.5, h: 599.4, owner: "Safari", title: "Docs"}}
	got := listWindows(raw, 7, 1680, 1050)
	want := []api.Window{{ID: "42", Title: "Docs", Class: "Safari", X: 10, Y: 21, Width: 801, Height: 599, Active: true}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	// An empty title is what Screen Recording being off looks like; it is a window still.
	raw[0].title = ""
	if got := listWindows(raw, 7, 1680, 1050); len(got) != 1 || got[0].Title != "" {
		t.Errorf("a window with no title = %+v", got)
	}
}

func TestListWindowsActive(t *testing.T) {
	// Front to back: two windows of app 2, then one of app 1.
	front := []rawWindow{win(3, 2, 0, 0, 500, 500), win(2, 2, 0, 0, 500, 500), win(1, 1, 0, 0, 500, 500)}
	active := func(ws []api.Window) []string {
		var out []string
		for _, w := range ws {
			if w.Active {
				out = append(out, w.ID)
			}
		}
		return out
	}
	for _, tc := range []struct {
		name     string
		frontPID int
		want     []string
	}{
		{"the frontmost app's frontmost window", 2, []string{"3"}},
		{"an app further back", 1, []string{"1"}},
		{"the frontmost app has no window here", 9, nil},
		{"unknown, so the frontmost window", -1, []string{"3"}},
	} {
		if got := active(listWindows(front, tc.frontPID, 1680, 1050)); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: active = %v, want %v", tc.name, got, tc.want)
		}
	}
	// A window that is not kept is never the active one, even when it is in front.
	menu := win(99, 2, 0, 0, 1680, 24)
	menu.layer = 24
	got := listWindows(append([]rawWindow{menu}, front...), 2, 1680, 1050)
	if a := active(got); !reflect.DeepEqual(a, []string{"3"}) {
		t.Errorf("active = %v, want the app's window and not its menu bar", a)
	}
	if got := listWindows(nil, 1, 1680, 1050); len(got) != 0 {
		t.Errorf("no windows = %v", got)
	}
}

func TestWindowError(t *testing.T) {
	if err := windowError(winOK, 0, "5", "close"); err != nil {
		t.Errorf("ok = %v", err)
	}
	for _, tc := range []struct {
		rc     int
		detail int
		want   []string
	}{
		{winNoWindow, 0, []string{"window 5 is gone"}},
		{winNotTrusted, 0, []string{"Accessibility is not granted", "the app running bangboo", "raise or close windows"}},
		{winNoAXWindow, 0, []string{"window 5", "Accessibility"}},
		{winNoCloseButton, 0, []string{"window 5 has no close button"}},
		{winAXFailed, -25204, []string{"would not close window 5", "-25204"}},
	} {
		err := windowError(tc.rc, tc.detail, "5", "close")
		if err == nil {
			t.Errorf("rc %d: no error", tc.rc)
			continue
		}
		for _, w := range tc.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("rc %d: %q lacks %q", tc.rc, err, w)
			}
		}
	}
}
