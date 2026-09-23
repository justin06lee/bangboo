package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/justin06lee/hollow/api"
)

type shellArgs struct {
	Command    string `json:"command"`
	TimeoutS   int    `json:"timeout_s"`
	Background bool   `json:"background"`
	Cwd        string `json:"cwd"`
	Desk       string `json:"desk"`
}

const maxShellOut = 30000

func runShell(ctx context.Context, s *Session, raw json.RawMessage) (Result, error) {
	var a shellArgs
	if err := decode(raw, &a); err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(a.Command) == "" {
		return Result{}, errors.New("command is required")
	}
	t, err := s.desk(ctx, a.Desk)
	if err != nil {
		return Result{}, err
	}
	if a.TimeoutS <= 0 {
		a.TimeoutS = 60
	}
	if a.TimeoutS > 600 {
		a.TimeoutS = 600
	}
	res, err := t.c.Exec(ctx, t.id, api.Exec{Cmd: a.Command, Shell: true, Detach: a.Background, Dir: a.Cwd, TimeoutMS: a.TimeoutS * 1000})
	if err != nil {
		return Result{}, err
	}
	if a.Background {
		return ok(text("started in the background as pid %d; its window, if it has one, is on the screen", res.PID))
	}
	var b strings.Builder
	switch {
	case res.TimedOut:
		fmt.Fprintf(&b, "timed out after %ds and was killed (raise timeout_s, or use background for things that keep running)\n", a.TimeoutS)
	default:
		fmt.Fprintf(&b, "exit %d\n", res.Code)
	}
	out, cut1 := truncate(res.Stdout, maxShellOut)
	errOut, cut2 := truncate(res.Stderr, maxShellOut/3)
	if out != "" {
		b.WriteString(out)
		if !strings.HasSuffix(out, "\n") {
			b.WriteString("\n")
		}
		if cut1 {
			fmt.Fprintf(&b, "[stdout truncated at %d characters of %d; redirect to a file and file_read it]\n", maxShellOut, len(res.Stdout))
		}
	}
	if errOut != "" {
		b.WriteString("--- stderr ---\n" + errOut)
		if cut2 {
			b.WriteString("\n[stderr truncated]")
		}
	}
	r := Result{Content: []Content{text("%s", strings.TrimRight(b.String(), "\n"))}}
	return r, nil
}

type pathArgs struct {
	Path   string `json:"path"`
	Offset int    `json:"offset"`
	Limit  int    `json:"limit"`
	Desk   string `json:"desk"`
}

var imageExts = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp"}

func runFileRead(ctx context.Context, s *Session, raw json.RawMessage) (Result, error) {
	var a pathArgs
	if err := decode(raw, &a); err != nil {
		return Result{}, err
	}
	t, err := s.desk(ctx, a.Desk)
	if err != nil {
		return Result{}, err
	}
	rc, err := t.c.GetFile(ctx, t.id, a.Path)
	if err != nil {
		return Result{}, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, 20<<20))
	if err != nil {
		return Result{}, err
	}
	if mime, isImg := imageExts[strings.ToLower(filepath.Ext(a.Path))]; isImg {
		if len(data) > 5<<20 {
			return Result{}, fmt.Errorf("%s is %d MB, too big to show; file_download it", a.Path, len(data)>>20)
		}
		return ok(text("%s (%d bytes)", a.Path, len(data)), image(data, mime))
	}
	if bytes.IndexByte(data[:min(len(data), 8192)], 0) >= 0 || !utf8.Valid(data[:min(len(data), 8192)]) {
		return ok(text("%s is a binary file of %d bytes; file_download it to this machine instead", a.Path, len(data)))
	}
	lines := strings.SplitAfter(string(data), "\n")
	if a.Offset < 0 {
		a.Offset = 0
	}
	if a.Limit <= 0 {
		a.Limit = 2000
	}
	if a.Offset >= len(lines) {
		return ok(text("%s has %d lines; offset %d is past the end", a.Path, len(lines), a.Offset))
	}
	end := min(len(lines), a.Offset+a.Limit)
	body := strings.Join(lines[a.Offset:end], "")
	body, cut := truncate(body, 100000)
	head := fmt.Sprintf("%s — lines %d–%d of %d\n", a.Path, a.Offset+1, end, len(lines))
	if end < len(lines) || cut {
		body += fmt.Sprintf("\n[more: file_read with offset=%d]", end)
	}
	return ok(text("%s%s", head, body))
}

type writeArgs struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Desk    string `json:"desk"`
}

func runFileWrite(ctx context.Context, s *Session, raw json.RawMessage) (Result, error) {
	var a writeArgs
	if err := decode(raw, &a); err != nil {
		return Result{}, err
	}
	t, err := s.desk(ctx, a.Desk)
	if err != nil {
		return Result{}, err
	}
	if err := t.c.PutFile(ctx, t.id, a.Path, strings.NewReader(a.Content)); err != nil {
		return Result{}, err
	}
	return ok(text("wrote %d bytes to %s", len(a.Content), a.Path))
}

type uploadArgs struct {
	LocalPath string `json:"local_path"`
	Path      string `json:"path"`
	Desk      string `json:"desk"`
}

func runFileUpload(ctx context.Context, s *Session, raw json.RawMessage) (Result, error) {
	var a uploadArgs
	if err := decode(raw, &a); err != nil {
		return Result{}, err
	}
	if a.LocalPath == "" {
		return Result{}, errors.New("local_path is required: a file on this machine")
	}
	f, err := os.Open(a.LocalPath)
	if err != nil {
		return Result{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return Result{}, err
	}
	if a.Path == "" {
		a.Path = filepath.Base(a.LocalPath)
	}
	t, err := s.desk(ctx, a.Desk)
	if err != nil {
		return Result{}, err
	}
	if err := t.c.PutFile(ctx, t.id, a.Path, f); err != nil {
		return Result{}, err
	}
	return ok(text("copied %s (%d bytes) to %s on %s", a.LocalPath, st.Size(), a.Path, t.handle()))
}

type downloadArgs struct {
	Path      string `json:"path"`
	LocalPath string `json:"local_path"`
	Desk      string `json:"desk"`
}

func runFileDownload(ctx context.Context, s *Session, raw json.RawMessage) (Result, error) {
	var a downloadArgs
	if err := decode(raw, &a); err != nil {
		return Result{}, err
	}
	t, err := s.desk(ctx, a.Desk)
	if err != nil {
		return Result{}, err
	}
	if a.LocalPath == "" {
		a.LocalPath = filepath.Join(localDir(t.host+"-"+t.id), filepath.Base(a.Path))
	}
	rc, err := t.c.GetFile(ctx, t.id, a.Path)
	if err != nil {
		return Result{}, err
	}
	defer rc.Close()
	if err := os.MkdirAll(filepath.Dir(a.LocalPath), 0o755); err != nil {
		return Result{}, err
	}
	f, err := os.Create(a.LocalPath)
	if err != nil {
		return Result{}, err
	}
	n, err := io.Copy(f, rc)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return Result{}, err
	}
	abs, _ := filepath.Abs(a.LocalPath)
	return ok(text("saved %s from %s to %s on this machine (%d bytes)", a.Path, t.handle(), abs, n))
}

type windowsArgs struct {
	Activate string `json:"activate"`
	Close    string `json:"close"`
	Desk     string `json:"desk"`
}

func runWindows(ctx context.Context, s *Session, raw json.RawMessage) (Result, error) {
	var a windowsArgs
	if err := decode(raw, &a); err != nil {
		return Result{}, err
	}
	t, err := s.desk(ctx, a.Desk)
	if err != nil {
		return Result{}, err
	}
	if a.Activate != "" || a.Close != "" {
		act, id := "activate", a.Activate
		if a.Close != "" {
			act, id = "close", a.Close
		}
		if err := t.c.WindowAction(ctx, t.id, api.WindowAction{ID: id, Action: act}); err != nil {
			return Result{}, err
		}
		img, err := s.shot(ctx, t, 1000)
		if err != nil {
			return Result{}, err
		}
		return ok(text("%sd window %s", strings.TrimSuffix(act, "e"), id), img)
	}
	list, err := t.c.Windows(ctx, t.id)
	if err != nil {
		return Result{}, err
	}
	if len(list) == 0 {
		return ok(text("no windows are open; the desktop is empty (shell with background, or browser_open, starts something)"))
	}
	sc, _ := s.screenOf(ctx, t)
	var b strings.Builder
	b.WriteString("Windows, top of the stack first (* has focus):\n")
	for i := len(list) - 1; i >= 0; i-- {
		w := list[i]
		mark := " "
		if w.Active {
			mark = "*"
		}
		x, y := sc.fromScreen(w.X, w.Y)
		ww, hh := sc.fromScreen(w.Width, w.Height)
		fmt.Fprintf(&b, "%s %s  %q  (%s)  at (%d, %d) size %dx%d\n", mark, w.ID, w.Title, w.Class, x, y, ww, hh)
	}
	return ok(text("%s", strings.TrimRight(b.String(), "\n")))
}

type clipArgs struct {
	Text *string `json:"text"`
	Desk string  `json:"desk"`
}

func runClipboard(ctx context.Context, s *Session, raw json.RawMessage) (Result, error) {
	var a clipArgs
	if err := decode(raw, &a); err != nil {
		return Result{}, err
	}
	t, err := s.desk(ctx, a.Desk)
	if err != nil {
		return Result{}, err
	}
	if a.Text != nil {
		if err := t.c.SetClipboard(ctx, t.id, *a.Text); err != nil {
			return Result{}, err
		}
		return ok(text("the clipboard now holds %d characters; ctrl+v pastes them", len([]rune(*a.Text))))
	}
	got, err := t.c.Clipboard(ctx, t.id)
	if err != nil {
		return Result{}, err
	}
	if got == "" {
		return ok(text("the clipboard is empty"))
	}
	out, cut := truncate(got, 50000)
	if cut {
		out += "\n[truncated]"
	}
	return ok(text("%s", out))
}

type recStartArgs struct {
	FPS  int    `json:"fps"`
	Desk string `json:"desk"`
}

func runRecordStart(ctx context.Context, s *Session, raw json.RawMessage) (Result, error) {
	var a recStartArgs
	if err := decode(raw, &a); err != nil {
		return Result{}, err
	}
	t, err := s.desk(ctx, a.Desk)
	if err != nil {
		return Result{}, err
	}
	if a.FPS <= 0 {
		a.FPS = 10
	}
	if err := t.c.RecordStart(ctx, t.id, a.FPS); err != nil {
		return Result{}, err
	}
	return ok(text("recording %s at %d fps; record_stop saves the video", t.handle(), a.FPS))
}

type recStopArgs struct {
	LocalPath string `json:"local_path"`
	Desk      string `json:"desk"`
}

func runRecordStop(ctx context.Context, s *Session, raw json.RawMessage) (Result, error) {
	var a recStopArgs
	if err := decode(raw, &a); err != nil {
		return Result{}, err
	}
	t, err := s.desk(ctx, a.Desk)
	if err != nil {
		return Result{}, err
	}
	data, err := t.c.RecordStop(ctx, t.id)
	if err != nil {
		return Result{}, err
	}
	if a.LocalPath == "" {
		a.LocalPath = filepath.Join(localDir("recordings"), fmt.Sprintf("%s-%s-%s.mp4", t.host, t.id, time.Now().Format("20060102-150405")))
	}
	if err := os.MkdirAll(filepath.Dir(a.LocalPath), 0o755); err != nil {
		return Result{}, err
	}
	if err := os.WriteFile(a.LocalPath, data, 0o644); err != nil {
		return Result{}, err
	}
	abs, _ := filepath.Abs(a.LocalPath)
	return ok(text("saved the recording to %s on this machine (%.1f MB, H.264 MP4)", abs, float64(len(data))/(1<<20)))
}
