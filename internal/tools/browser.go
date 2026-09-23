package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/justin06lee/hollow/api"
)

// The browser tools read a page as text and act on it by element number.
// For most web work that is faster, cheaper and surer than screenshots and
// coordinates: the page's words come back as words, and a click lands on the
// element it names whatever the layout. It is the same browser the screen
// shows, so an agent can switch to the computer tool whenever the picture
// matters — a canvas, a map, a captcha, a layout to check.

const (
	readChars  = 6000
	afterChars = 2500
	readElems  = 80
)

func formatState(st api.BrowserState, handle string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n%s\n", strings.TrimSpace(st.Title), st.URL)
	end := st.Offset + len([]rune(st.Text))
	var where []string
	if st.Tabs > 1 {
		where = append(where, fmt.Sprintf("%d tabs open; this is the one on screen", st.Tabs))
	}
	if st.PageHeight > st.ViewHeight && st.ViewHeight > 0 {
		where = append(where, fmt.Sprintf("scrolled to %d of %d px", st.ScrollY, st.PageHeight-st.ViewHeight))
	}
	if st.TotalChars > 0 {
		where = append(where, fmt.Sprintf("text %d–%d of %d characters", st.Offset, end, st.TotalChars))
	}
	if len(where) > 0 {
		fmt.Fprintf(&b, "[%s]\n", strings.Join(where, " · "))
	}
	b.WriteString("\n")
	b.WriteString(strings.TrimSpace(st.Text))
	b.WriteString("\n")
	if end < st.TotalChars {
		fmt.Fprintf(&b, "\n[… %d more characters: browser_read with offset=%d]\n", st.TotalChars-end, end)
	}
	if len(st.Elements) > 0 {
		b.WriteString("\nElements — use the number with browser_click or browser_type:\n")
		for _, e := range st.Elements {
			label := e.Label
			if label == "" && e.Href != "" {
				label = e.Href
			}
			line := fmt.Sprintf("[%d] %s %q", e.Index, e.Kind, label)
			if e.Value != "" {
				line += fmt.Sprintf(" value=%q", e.Value)
			}
			if e.Disabled {
				line += " (disabled)"
			}
			if !e.Visible {
				line += " (off screen)"
			}
			b.WriteString(line + "\n")
		}
		if st.More > 0 {
			fmt.Fprintf(&b, "(+%d more elements further down the page)\n", st.More)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

type browserOpenArgs struct {
	URL        string `json:"url"`
	NewTab     bool   `json:"new_tab"`
	Screenshot bool   `json:"screenshot"`
	Desk       string `json:"desk"`
}

func (s *Session) afterBrowser(ctx context.Context, t target, prefix string, chars int, withShot bool) (Result, error) {
	st, err := t.c.BrowserRead(ctx, t.id, api.BrowserRead{MaxChars: chars, MaxElements: readElems})
	if err != nil {
		return Result{}, err
	}
	out := []Content{text("%s%s", prefix, formatState(st, t.handle()))}
	if withShot {
		img, err := s.shot(ctx, t, 600)
		if err != nil {
			return Result{}, err
		}
		out = append(out, img)
	}
	return ok(out...)
}

func runBrowserOpen(ctx context.Context, s *Session, raw json.RawMessage) (Result, error) {
	var a browserOpenArgs
	if err := decode(raw, &a); err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(a.URL) == "" {
		return Result{}, errors.New("url is required")
	}
	t, err := s.desk(ctx, a.Desk)
	if err != nil {
		return Result{}, err
	}
	if _, err := t.c.BrowserOpen(ctx, t.id, api.BrowserOpen{URL: a.URL, NewTab: a.NewTab}); err != nil {
		return Result{}, err
	}
	return s.afterBrowser(ctx, t, "", readChars, a.Screenshot)
}

type browserReadArgs struct {
	Offset     int    `json:"offset"`
	MaxChars   int    `json:"max_chars"`
	Screenshot bool   `json:"screenshot"`
	Desk       string `json:"desk"`
}

func runBrowserRead(ctx context.Context, s *Session, raw json.RawMessage) (Result, error) {
	var a browserReadArgs
	if err := decode(raw, &a); err != nil {
		return Result{}, err
	}
	t, err := s.desk(ctx, a.Desk)
	if err != nil {
		return Result{}, err
	}
	if a.MaxChars <= 0 {
		a.MaxChars = readChars
	}
	st, err := t.c.BrowserRead(ctx, t.id, api.BrowserRead{Offset: a.Offset, MaxChars: a.MaxChars, MaxElements: readElems})
	if err != nil {
		return Result{}, err
	}
	out := []Content{text("%s", formatState(st, t.handle()))}
	if a.Screenshot {
		img, err := s.shot(ctx, t, 0)
		if err != nil {
			return Result{}, err
		}
		out = append(out, img)
	}
	return ok(out...)
}

type browserClickArgs struct {
	Index      *int   `json:"index"`
	Screenshot bool   `json:"screenshot"`
	Desk       string `json:"desk"`
}

func runBrowserClick(ctx context.Context, s *Session, raw json.RawMessage) (Result, error) {
	var a browserClickArgs
	if err := decode(raw, &a); err != nil {
		return Result{}, err
	}
	if a.Index == nil {
		return Result{}, errors.New("index is required: an element number from the last read")
	}
	t, err := s.desk(ctx, a.Desk)
	if err != nil {
		return Result{}, err
	}
	res, err := t.c.BrowserClick(ctx, t.id, api.BrowserClick{Index: *a.Index})
	if err != nil {
		return Result{}, err
	}
	prefix := fmt.Sprintf("Clicked [%d]; the page did not navigate. The numbers below are fresh.\n\n", *a.Index)
	if res.Navigated {
		prefix = fmt.Sprintf("Clicked [%d] and went to %s.\n\n", *a.Index, res.URL)
	}
	return s.afterBrowser(ctx, t, prefix, afterChars, a.Screenshot)
}

type browserTypeArgs struct {
	Index      *int   `json:"index"`
	Text       string `json:"text"`
	Clear      *bool  `json:"clear"`
	Submit     bool   `json:"submit"`
	Screenshot bool   `json:"screenshot"`
	Desk       string `json:"desk"`
}

func runBrowserType(ctx context.Context, s *Session, raw json.RawMessage) (Result, error) {
	var a browserTypeArgs
	if err := decode(raw, &a); err != nil {
		return Result{}, err
	}
	if a.Index == nil {
		return Result{}, errors.New("index is required: an element number from the last read")
	}
	clear := true
	if a.Clear != nil {
		clear = *a.Clear
	}
	t, err := s.desk(ctx, a.Desk)
	if err != nil {
		return Result{}, err
	}
	res, err := t.c.BrowserType(ctx, t.id, api.BrowserType{Index: *a.Index, Text: a.Text, Clear: clear, Submit: a.Submit})
	if err != nil {
		return Result{}, err
	}
	prefix := fmt.Sprintf("Typed into [%d].\n\n", *a.Index)
	if a.Submit && res.Navigated {
		prefix = fmt.Sprintf("Typed into [%d], pressed Enter, and went to %s.\n\n", *a.Index, res.URL)
	} else if a.Submit {
		prefix = fmt.Sprintf("Typed into [%d] and pressed Enter; the address did not change.\n\n", *a.Index)
	}
	return s.afterBrowser(ctx, t, prefix, afterChars, a.Screenshot)
}

type browserEvalArgs struct {
	JS   string `json:"js"`
	Desk string `json:"desk"`
}

func runBrowserEval(ctx context.Context, s *Session, raw json.RawMessage) (Result, error) {
	var a browserEvalArgs
	if err := decode(raw, &a); err != nil {
		return Result{}, err
	}
	t, err := s.desk(ctx, a.Desk)
	if err != nil {
		return Result{}, err
	}
	v, err := t.c.BrowserEval(ctx, t.id, a.JS)
	if err != nil {
		return Result{}, err
	}
	out, cut := truncate(string(v), 60000)
	if cut {
		out += "\n[truncated at 60000 characters]"
	}
	return ok(text("%s", out))
}
