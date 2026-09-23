package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/justin06lee/hollow/api"
	"github.com/justin06lee/hollow/client"
)

// The computer tool speaks the action vocabulary of Anthropic's computer-use
// tool — left_click, key, scroll, zoom — because models trained on it already
// know how to use it well. Every action that changes the screen answers with
// a screenshot taken once the screen has settled, so an agent sees what its
// action did without spending a call to look.

type computerArgs struct {
	Action          string    `json:"action"`
	Coordinate      []float64 `json:"coordinate"`
	StartCoordinate []float64 `json:"start_coordinate"`
	Text            string    `json:"text"`
	ScrollDirection string    `json:"scroll_direction"`
	ScrollAmount    int       `json:"scroll_amount"`
	Duration        float64   `json:"duration"`
	Region          []float64 `json:"region"`
	Desk            string    `json:"desk"`
}

var computerSchema = obj(map[string]any{
	"action": map[string]any{
		"type": "string",
		"enum": []string{"screenshot", "left_click", "right_click", "middle_click", "double_click", "triple_click",
			"mouse_move", "left_click_drag", "left_mouse_down", "left_mouse_up", "scroll", "type", "key",
			"hold_key", "wait", "zoom", "cursor_position"},
		"description": "What to do.",
	},
	"coordinate": map[string]any{
		"type": "array", "items": map[string]any{"type": "number"}, "minItems": 2, "maxItems": 2,
		"description": "[x, y] in screenshot pixels. Where to click, move to, scroll at, or end a drag. Clicks without it happen where the pointer is.",
	},
	"start_coordinate": map[string]any{
		"type": "array", "items": map[string]any{"type": "number"}, "minItems": 2, "maxItems": 2,
		"description": "[x, y] where left_click_drag starts.",
	},
	"text": str("For type: the text. For key and hold_key: xdotool key names, e.g. Return, Tab, Escape, BackSpace, Page_Down, ctrl+l, ctrl+shift+t, alt+F4; several separated by spaces are pressed in turn. For clicks and scroll: modifier keys to hold, e.g. shift or ctrl."),
	"scroll_direction": map[string]any{
		"type": "string", "enum": []string{"up", "down", "left", "right"}, "description": "For scroll.",
	},
	"scroll_amount": num("For scroll: how many wheel notches (default 3; about 3 lines each)."),
	"duration":      map[string]any{"type": "number", "description": "Seconds, for wait (default 1) and hold_key (default 0.5)."},
	"region": map[string]any{
		"type": "array", "items": map[string]any{"type": "number"}, "minItems": 4, "maxItems": 4,
		"description": "For zoom: [x1, y1, x2, y2], the corners of the area to magnify, in screenshot pixels.",
	},
	"desk": deskArg,
}, "action")

func point(v []float64, name string) (float64, float64, error) {
	if len(v) != 2 {
		return 0, 0, fmt.Errorf("%s needs [x, y]", name)
	}
	return v[0], v[1], nil
}

func ip(n int) *int { return &n }

func runComputer(ctx context.Context, s *Session, raw json.RawMessage) (Result, error) {
	var a computerArgs
	if err := decode(raw, &a); err != nil {
		return Result{}, err
	}
	t, err := s.desk(ctx, a.Desk)
	if err != nil {
		return Result{}, err
	}
	sc, err := s.screenOf(ctx, t)
	if err != nil {
		return Result{}, err
	}
	// at converts an agent's coordinate into the input's x and y.
	at := func(in *api.Input, v []float64, name string) error {
		if v == nil {
			return nil
		}
		x, y, err := point(v, name)
		if err != nil {
			return err
		}
		sx, sy := sc.toScreen(x, y)
		in.X, in.Y = ip(sx), ip(sy)
		return nil
	}
	did := a.Action
	settle := 1200
	var in *api.Input

	switch a.Action {
	case "screenshot":
		img, err := s.shot(ctx, t, 0)
		if err != nil {
			return Result{}, err
		}
		return ok(img)

	case "left_click", "right_click", "middle_click", "double_click", "triple_click":
		in = &api.Input{Action: api.InputClick, Modifiers: a.Text}
		switch a.Action {
		case "right_click":
			in.Button = "right"
		case "middle_click":
			in.Button = "middle"
		case "double_click":
			in.Action = api.InputDblClick
		case "triple_click":
			in.Action = api.InputTripleClick
		}
		if err := at(in, a.Coordinate, "coordinate"); err != nil {
			return Result{}, err
		}
		if a.Coordinate != nil {
			did = fmt.Sprintf("%s at (%g, %g)", a.Action, a.Coordinate[0], a.Coordinate[1])
		}

	case "mouse_move":
		if a.Coordinate == nil {
			return Result{}, errors.New("mouse_move needs coordinate")
		}
		in = &api.Input{Action: api.InputMove}
		if err := at(in, a.Coordinate, "coordinate"); err != nil {
			return Result{}, err
		}
		settle = 400

	case "left_click_drag":
		if a.StartCoordinate == nil || a.Coordinate == nil {
			return Result{}, errors.New("left_click_drag needs start_coordinate and coordinate")
		}
		in = &api.Input{Action: api.InputDrag}
		if err := at(in, a.StartCoordinate, "start_coordinate"); err != nil {
			return Result{}, err
		}
		x, y, err := point(a.Coordinate, "coordinate")
		if err != nil {
			return Result{}, err
		}
		tx, ty := sc.toScreen(x, y)
		in.ToX, in.ToY = ip(tx), ip(ty)

	case "left_mouse_down", "left_mouse_up":
		in = &api.Input{Action: api.InputDown}
		if a.Action == "left_mouse_up" {
			in.Action = api.InputUp
		}
		if err := at(in, a.Coordinate, "coordinate"); err != nil {
			return Result{}, err
		}
		settle = 400

	case "scroll":
		n := a.ScrollAmount
		if n <= 0 {
			n = 3
		}
		in = &api.Input{Action: api.InputScroll}
		switch a.ScrollDirection {
		case "down", "":
			in.DY = n
		case "up":
			in.DY = -n
		case "right":
			in.DX = n
		case "left":
			in.DX = -n
		default:
			return Result{}, fmt.Errorf("scroll_direction %q: up, down, left or right", a.ScrollDirection)
		}
		if err := at(in, a.Coordinate, "coordinate"); err != nil {
			return Result{}, err
		}
		in.Modifiers = a.Text // ctrl+scroll zooms a page, shift+scroll goes sideways
		did = fmt.Sprintf("scrolled %s %d", orDefault(a.ScrollDirection, "down"), n)
		settle = 800

	case "type":
		if a.Text == "" {
			return Result{}, errors.New("type needs text")
		}
		in = &api.Input{Action: api.InputType, Text: a.Text}
		did = fmt.Sprintf("typed %d characters", len([]rune(a.Text)))
		if strings.Contains(a.Text, "{{") {
			did = "typed it, with the secrets filled in by the host"
		}
		settle = 700

	case "key":
		if strings.TrimSpace(a.Text) == "" {
			return Result{}, errors.New("key needs text: the keys to press, e.g. Return or ctrl+l")
		}
		in = &api.Input{Action: api.InputKey, Keys: a.Text}
		did = "pressed " + a.Text

	case "hold_key":
		if strings.TrimSpace(a.Text) == "" {
			return Result{}, errors.New("hold_key needs text: the keys to hold")
		}
		d := a.Duration
		if d <= 0 {
			d = 0.5
		}
		in = &api.Input{Action: api.InputHold, Keys: a.Text, DurationMS: int(d * 1000)}
		did = fmt.Sprintf("held %s for %gs", a.Text, d)

	case "wait":
		d := a.Duration
		if d <= 0 {
			d = 1
		}
		if d > 60 {
			d = 60
		}
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		case <-time.After(time.Duration(d * float64(time.Second))):
		}
		img, err := s.shot(ctx, t, 0)
		if err != nil {
			return Result{}, err
		}
		return ok(text("waited %gs", d), img)

	case "cursor_position":
		cur, err := t.c.Cursor(ctx, t.id)
		if err != nil {
			return Result{}, err
		}
		x, y := sc.fromScreen(cur.X, cur.Y)
		return ok(text("the pointer is at (%d, %d)", x, y))

	case "zoom":
		return zoom(ctx, s, t, sc, a.Region)

	default:
		return Result{}, fmt.Errorf("unknown action %q", a.Action)
	}

	if err := t.c.Input(ctx, t.id, *in); err != nil {
		return Result{}, err
	}
	img, err := s.shot(ctx, t, settle)
	if err != nil {
		return Result{}, err
	}
	return ok(text("%s", did), img)
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// zoom magnifies part of the screen, for text too small to read in a whole
// screenshot. The picture is not the screen: its coordinates cannot be
// clicked, so the answer says how to map them back.
func zoom(ctx context.Context, s *Session, t target, sc screen, region []float64) (Result, error) {
	if len(region) != 4 {
		return Result{}, errors.New("zoom needs region: [x1, y1, x2, y2]")
	}
	x1, y1 := sc.toScreen(math.Min(region[0], region[2]), math.Min(region[1], region[3]))
	x2, y2 := sc.toScreen(math.Max(region[0], region[2]), math.Max(region[1], region[3]))
	w, h := x2-x1, y2-y1
	if w < 8 || h < 8 {
		return Result{}, errors.New("that region is too small to zoom into; give at least 8 pixels each way")
	}
	fw, fh, _ := fitFor(1280, 800)
	sh, err := t.c.Shoot(ctx, t.id, client.ShotOptions{X: x1, Y: y1, W: w, H: h, FitW: fw, FitH: fh})
	if err != nil {
		return Result{}, err
	}
	k := float64(sh.ImageW) / float64(w) / sc.scale()
	return ok(
		text("Zoom of (%g, %g)–(%g, %g), magnified %.1fx. This picture's coordinates are not the screen's: a point (px, py) in it is at (%g + px/%.2f, %g + py/%.2f) in a screenshot.",
			region[0], region[1], region[2], region[3], k, math.Min(region[0], region[2]), k, math.Min(region[1], region[3]), k),
		image(sh.Data, sh.MIME))
}
