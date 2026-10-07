// Package desk is what a desk is to bangboo: a screen with a pointer and a
// keyboard, somewhere to run commands and keep files, and sometimes a
// browser. The tools speak to this, not to whatever runs the desk, so a
// desk can be a VM on a hollow host or the machine you are sitting at.
package desk

import (
	"context"
	"encoding/json"
	"io"

	"github.com/justin06lee/hollow/api"
	"github.com/justin06lee/hollow/client"
)

// Desk is one desk, already resolved: every method acts on it.
type Desk interface {
	// Handle is how the desk is named across hosts: host/id.
	Handle() string
	// Info is the desk as it is now: size, state, whether a person has it.
	Info(ctx context.Context) (api.Desk, error)
	// Wait returns once the desk can be driven.
	Wait(ctx context.Context) (api.Desk, error)
	// Close stops the desk and, where it has one, deletes what is on it.
	Close(ctx context.Context) error

	// Shoot takes a screenshot as asked. Coordinates are screen pixels.
	Shoot(ctx context.Context, o client.ShotOptions) (client.Shot, error)
	Input(ctx context.Context, in api.Input) error
	Cursor(ctx context.Context) (api.Cursor, error)

	Exec(ctx context.Context, req api.Exec) (api.ExecResult, error)
	GetFile(ctx context.Context, path string) (io.ReadCloser, error)
	PutFile(ctx context.Context, path string, r io.Reader) error

	Windows(ctx context.Context) ([]api.Window, error)
	WindowAction(ctx context.Context, a api.WindowAction) error
	Clipboard(ctx context.Context) (string, error)
	SetClipboard(ctx context.Context, text string) error

	RecordStart(ctx context.Context, fps int) error
	RecordStop(ctx context.Context) ([]byte, error)

	BrowserOpen(ctx context.Context, req api.BrowserOpen) (api.BrowserResult, error)
	BrowserRead(ctx context.Context, req api.BrowserRead) (api.BrowserState, error)
	BrowserClick(ctx context.Context, req api.BrowserClick) (api.BrowserResult, error)
	BrowserType(ctx context.Context, req api.BrowserType) (api.BrowserResult, error)
	BrowserEval(ctx context.Context, js string) (json.RawMessage, error)
}

// Hollow is a desk on a hollow host.
type Hollow struct {
	C    *client.Client
	Host string
	ID   string
}

func (h *Hollow) Handle() string { return h.Host + "/" + h.ID }

func (h *Hollow) Info(ctx context.Context) (api.Desk, error) { return h.C.Desk(ctx, h.ID) }
func (h *Hollow) Wait(ctx context.Context) (api.Desk, error) { return h.C.Wait(ctx, h.ID) }
func (h *Hollow) Close(ctx context.Context) error            { return h.C.Delete(ctx, h.ID) }

func (h *Hollow) Shoot(ctx context.Context, o client.ShotOptions) (client.Shot, error) {
	return h.C.Shoot(ctx, h.ID, o)
}
func (h *Hollow) Input(ctx context.Context, in api.Input) error  { return h.C.Input(ctx, h.ID, in) }
func (h *Hollow) Cursor(ctx context.Context) (api.Cursor, error) { return h.C.Cursor(ctx, h.ID) }

func (h *Hollow) Exec(ctx context.Context, req api.Exec) (api.ExecResult, error) {
	return h.C.Exec(ctx, h.ID, req)
}
func (h *Hollow) GetFile(ctx context.Context, path string) (io.ReadCloser, error) {
	return h.C.GetFile(ctx, h.ID, path)
}
func (h *Hollow) PutFile(ctx context.Context, path string, r io.Reader) error {
	return h.C.PutFile(ctx, h.ID, path, r)
}

func (h *Hollow) Windows(ctx context.Context) ([]api.Window, error) { return h.C.Windows(ctx, h.ID) }
func (h *Hollow) WindowAction(ctx context.Context, a api.WindowAction) error {
	return h.C.WindowAction(ctx, h.ID, a)
}
func (h *Hollow) Clipboard(ctx context.Context) (string, error) { return h.C.Clipboard(ctx, h.ID) }
func (h *Hollow) SetClipboard(ctx context.Context, text string) error {
	return h.C.SetClipboard(ctx, h.ID, text)
}

func (h *Hollow) RecordStart(ctx context.Context, fps int) error {
	return h.C.RecordStart(ctx, h.ID, fps)
}
func (h *Hollow) RecordStop(ctx context.Context) ([]byte, error) { return h.C.RecordStop(ctx, h.ID) }

func (h *Hollow) BrowserOpen(ctx context.Context, req api.BrowserOpen) (api.BrowserResult, error) {
	return h.C.BrowserOpen(ctx, h.ID, req)
}
func (h *Hollow) BrowserRead(ctx context.Context, req api.BrowserRead) (api.BrowserState, error) {
	return h.C.BrowserRead(ctx, h.ID, req)
}
func (h *Hollow) BrowserClick(ctx context.Context, req api.BrowserClick) (api.BrowserResult, error) {
	return h.C.BrowserClick(ctx, h.ID, req)
}
func (h *Hollow) BrowserType(ctx context.Context, req api.BrowserType) (api.BrowserResult, error) {
	return h.C.BrowserType(ctx, h.ID, req)
}
func (h *Hollow) BrowserEval(ctx context.Context, js string) (json.RawMessage, error) {
	return h.C.BrowserEval(ctx, h.ID, js)
}

// ViewURL is a one-time link to the desk's live view in a browser.
func (h *Hollow) ViewURL(ctx context.Context, all bool) (string, error) {
	id := h.ID
	if all {
		id = ""
	}
	return h.C.ViewURL(ctx, id)
}

// Viewer is a desk that can hand a person a link to watch it.
type Viewer interface {
	ViewURL(ctx context.Context, all bool) (string, error)
}

var (
	_ Desk   = (*Hollow)(nil)
	_ Viewer = (*Hollow)(nil)
)

// DesktopBackend is what a desktop served to other machines (bangboo local
// serve) says its backend is, where a hollow host names its VMs': it has one
// desk, called desktop, and starts no VMs.
const DesktopBackend = "desktop"
