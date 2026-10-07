package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/justin06lee/bangboo/desk"
	"github.com/justin06lee/bangboo/local"
	"github.com/justin06lee/hollow/api"
	"github.com/justin06lee/hollow/client"
)

func obj(props map[string]any, required ...string) map[string]any {
	o := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		o["required"] = required
	}
	return o
}

func str(desc string) map[string]any  { return map[string]any{"type": "string", "description": desc} }
func num(desc string) map[string]any  { return map[string]any{"type": "integer", "description": desc} }
func flag(desc string) map[string]any { return map[string]any{"type": "boolean", "description": desc} }

var deskArg = str("Which desk: host/id as desk_list shows it, or a desk's name. Leave out to use the current desk.")

type hostStatus struct {
	name string
	url  string
	st   api.Status
	err  error
}

func (s *Session) statuses(ctx context.Context) []hostStatus {
	list := s.reg.List()
	out := make([]hostStatus, len(list))
	var wg sync.WaitGroup
	for i, h := range list {
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			out[i].name = name
			c, err := s.reg.Client(name)
			if err != nil {
				out[i].err = err
				return
			}
			cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			out[i].st, out[i].err = c.Status(cctx)
			out[i].url, _ = c.Reachable(cctx)
		}(i, h.Name)
	}
	wg.Wait()
	return out
}

func imageFor(st api.Status, osName string) (api.Image, bool) {
	for _, img := range st.Images {
		if img.OS == osName {
			return img, true
		}
	}
	return api.Image{}, false
}

// usable is whether desks can be made from an image now. A rebuild in
// progress, or one that failed, leaves the previous image in service.
func usable(img api.Image) bool {
	return img.State == api.ImageReady || (img.Recipe > 0 && img.Size > 0)
}

func runHosts(ctx context.Context, s *Session, _ json.RawMessage) (Result, error) {
	sh, shared := local.LoadShare()
	if len(s.reg.List()) == 0 && !shared {
		return Result{}, errNoHosts
	}
	var b strings.Builder
	if shared {
		fmt.Fprintf(&b, "%s — the user's own desktop, shared with you until %s%s\n", local.Host, sh.Until.Format("15:04"), shareParts(sh))
	}
	for _, h := range s.statuses(ctx) {
		if h.err != nil {
			fmt.Fprintf(&b, "%s — unreachable: %v\n", h.name, h.err)
			continue
		}
		st := h.st
		if st.Backend == desk.DesktopBackend {
			fmt.Fprintf(&b, "%s — the desktop of %s, served from that machine (%s): one desk, %s/%s, that you get only while its owner shares it there\n",
				h.name, st.Name, h.url, h.name, local.ID)
			continue
		}
		fmt.Fprintf(&b, "%s — hollow %s at %s · %d cpu · %.1f of %.1f GB free · %d desk(s)\n",
			h.name, st.Version, h.url, st.CPUs, float64(st.FreeMB)/1024, float64(st.MemMB)/1024, st.Desks)
		if !st.Ready {
			fmt.Fprintf(&b, "  cannot start desks: %s\n", st.Problem)
		}
		for _, img := range st.Images {
			line := img.State
			switch {
			case img.State == api.ImageReady && img.Outdated:
				line = "ready (outdated: `phaethon sync` rebuilds it)"
			case img.State == api.ImageMissing:
				line = "not built (`phaethon sync`, or `hollow pull " + img.OS + "` on the host)"
			case img.State != api.ImageReady:
				line = img.State + " " + img.Progress
			}
			fmt.Fprintf(&b, "  %s image: %s\n", img.OS, line)
		}
	}
	return ok(text("%s", strings.TrimRight(b.String(), "\n")))
}

type deskNewArgs struct {
	Name   string `json:"name"`
	OS     string `json:"os"`
	Host   string `json:"host"`
	MemMB  int    `json:"mem_mb"`
	CPUs   int    `json:"cpus"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

func runDeskNew(ctx context.Context, s *Session, raw json.RawMessage) (Result, error) {
	var a deskNewArgs
	if err := decode(raw, &a); err != nil {
		return Result{}, err
	}
	if a.Host == local.Host {
		return s.attachLocal(ctx)
	}
	if a.OS == "" {
		a.OS = "linux"
	}
	if len(s.reg.List()) == 0 {
		return Result{}, errNoHosts
	}
	// A name is a desk you mean to come back to: if it is running anywhere,
	// this is the desk.
	if a.Name != "" {
		if t, err := s.desk(ctx, a.Name); err == nil {
			d, err := t.d.Info(ctx)
			if err == nil && (d.State == api.DeskReady || d.State == api.DeskBooting) {
				return s.attach(ctx, t, fmt.Sprintf("Desk %q was already running as %s; it is now the current desk.", a.Name, t.handle()))
			}
		}
	}

	host := a.Host
	if host == "" {
		var err error
		if host, err = s.pickHost(ctx, a.OS, a.MemMB); err != nil {
			return Result{}, err
		}
	}
	c, err := s.reg.Client(host)
	if err != nil {
		return Result{}, err
	}
	d, err := c.Create(ctx, api.DeskSpec{OS: a.OS, Name: a.Name, MemMB: a.MemMB, CPUs: a.CPUs, Width: a.Width, Height: a.Height})
	if err != nil {
		if client.IsStatus(err, http.StatusConflict) && strings.Contains(err.Error(), "exists") && a.Name != "" {
			if t, err2 := s.desk(ctx, host+"/"+a.Name); err2 == nil {
				return s.attach(ctx, t, fmt.Sprintf("Desk %q was already running; it is now the current desk.", a.Name))
			}
		}
		return Result{}, err
	}
	wctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	start := time.Now()
	if d, err = c.Wait(wctx, d.ID); err != nil {
		return Result{}, fmt.Errorf("the desk did not come up: %w", err)
	}
	t := hollowTarget(c, host, d.ID)
	s.mu.Lock()
	s.screens[t.handle()] = screen{d.Width, d.Height}
	s.mu.Unlock()
	s.setCurrent(t.handle())
	img, err := s.shot(ctx, t, 1500)
	if err != nil {
		return Result{}, err
	}
	note := fmt.Sprintf("Desk %s is ready (%s, %dx%d, %d MB, booted in %s) and is now the current desk.\n"+
		"It has Chromium, a terminal (xterm), python3, git and the usual command-line tools; the user is `bot`, with passwordless sudo.\n"+
		"Close it with desk_close when you are finished, unless you were asked to keep it.",
		t.handle(), d.OS, d.Width, d.Height, d.MemMB, time.Since(start).Round(time.Second))
	if d.Name != d.ID {
		note = strings.Replace(note, "Desk "+t.handle(), fmt.Sprintf("Desk %s (%q)", t.handle(), d.Name), 1)
	}
	return ok(text("%s", note), img)
}

// pickHost chooses where a new desk goes: a host that answers, can start
// VMs, has a usable image for the OS and room for the desk; of those, the
// one with the most memory free.
func (s *Session) pickHost(ctx context.Context, osName string, memMB int) (string, error) {
	if memMB == 0 {
		memMB = 768
	}
	var best string
	bestFree := -1
	var why []string
	for _, h := range s.statuses(ctx) {
		switch {
		case h.err != nil:
			why = append(why, fmt.Sprintf("%s: unreachable (%v)", h.name, h.err))
			continue
		case h.st.Backend == desk.DesktopBackend:
			why = append(why, fmt.Sprintf("%s: another machine's desktop, which starts no VMs", h.name))
			continue
		case !h.st.Ready:
			why = append(why, fmt.Sprintf("%s: cannot start VMs (%s)", h.name, h.st.Problem))
			continue
		}
		img, found := imageFor(h.st, osName)
		if !found {
			why = append(why, fmt.Sprintf("%s: does not build %s images", h.name, osName))
			continue
		}
		if !usable(img) {
			why = append(why, fmt.Sprintf("%s: no %s image yet (%s) — `phaethon sync` builds it", h.name, osName, img.State))
			continue
		}
		if h.st.FreeMB > 0 && h.st.FreeMB < memMB+512 {
			why = append(why, fmt.Sprintf("%s: only %d MB free", h.name, h.st.FreeMB))
			continue
		}
		if h.st.FreeMB > bestFree {
			best, bestFree = h.name, h.st.FreeMB
		}
	}
	if best == "" {
		return "", fmt.Errorf("no host can take a %s desk right now:\n  %s", osName, strings.Join(why, "\n  "))
	}
	return best, nil
}

func (s *Session) attach(ctx context.Context, t target, note string) (Result, error) {
	wctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	d, err := t.d.Wait(wctx)
	if err != nil {
		return Result{}, err
	}
	s.mu.Lock()
	s.screens[t.handle()] = screen{d.Width, d.Height}
	s.mu.Unlock()
	s.setCurrent(t.handle())
	img, err := s.shot(ctx, t, 800)
	if err != nil {
		return Result{}, err
	}
	return ok(text("%s", note), img)
}

// attachLocal makes the user's own desktop the current desk, if they have
// shared it.
func (s *Session) attachLocal(ctx context.Context) (Result, error) {
	t, err := s.localTarget()
	if err != nil {
		return Result{}, err
	}
	sh, _ := local.LoadShare()
	d, err := t.d.Wait(ctx)
	if err != nil {
		return Result{}, err
	}
	s.mu.Lock()
	s.screens[t.handle()] = screen{d.Width, d.Height}
	s.mu.Unlock()
	s.setCurrent(t.handle())
	img, err := s.shot(ctx, t, 400)
	if err != nil {
		return Result{}, err
	}
	return ok(text("You have the user's own desktop (%s, %dx%d), shared until %s%s. It is their real machine, not a VM: what you close, type or delete is theirs. "+
		"Leave windows and files you did not open alone, do not touch anything private you happen to see, and if they take the screen over (desk_list says so) wait for them. "+
		"When you are finished, desk_close ends the share.",
		d.OS, d.Width, d.Height, sh.Until.Format("15:04"), shareParts(sh)), img)
}

// shareParts says what a share covers beyond the screen.
func shareParts(sh local.Share) string {
	var parts []string
	if sh.Shell {
		parts = append(parts, "commands")
	}
	if sh.Files {
		parts = append(parts, "files")
	}
	if len(parts) == 0 {
		return " (the screen only: no commands or files)"
	}
	return " (screen, " + strings.Join(parts, " and ") + ")"
}

func runDeskList(ctx context.Context, s *Session, _ json.RawMessage) (Result, error) {
	list := s.reg.List()
	sh, shared := local.LoadShare()
	if len(list) == 0 && !shared {
		return Result{}, errNoHosts
	}
	type row struct {
		handle string
		d      api.Desk
	}
	var (
		rows []row
		errs []string
		mu   sync.Mutex
		wg   sync.WaitGroup
	)
	for _, h := range list {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			c, err := s.reg.Client(name)
			var desks []api.Desk
			if err == nil {
				desks, err = c.Desks(ctx)
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", name, err))
				return
			}
			for _, d := range desks {
				rows = append(rows, row{name + "/" + d.ID, d})
			}
		}(h.Name)
	}
	wg.Wait()
	sort.Slice(rows, func(i, j int) bool { return rows[i].d.Created.Before(rows[j].d.Created) })
	cur := s.getCurrent()
	var b strings.Builder
	if len(rows) == 0 && !shared {
		b.WriteString("No desks are running. desk_new starts one.\n")
	}
	if shared {
		mark := " "
		if isLocal(cur) {
			mark = "*"
		}
		state := "ready"
		if local.PersonHasIt() {
			state += " (the user has it: wait)"
		}
		fmt.Fprintf(&b, "%s %s/%s — the user's own desktop, %s, shared until %s%s\n", mark, local.Host, local.ID, state, sh.Until.Format("15:04"), shareParts(sh))
	}
	for _, r := range rows {
		mark := " "
		if r.handle == cur {
			mark = "*"
		}
		name := ""
		if r.d.Name != r.d.ID {
			name = fmt.Sprintf(" %q", r.d.Name)
		}
		state := r.d.State
		if r.d.Paused {
			state += " (the user has it: wait)"
		} else if r.d.Watchers > 0 {
			state += " (the user is watching)"
		}
		fmt.Fprintf(&b, "%s %s%s — %s, %s, %dx%d, %d MB, up %s, idle %s\n", mark, r.handle, name, state, r.d.OS,
			r.d.Width, r.d.Height, r.d.MemMB, since(r.d.Created), since(r.d.LastUsed))
	}
	for _, e := range errs {
		fmt.Fprintf(&b, "! %s\n", e)
	}
	if cur != "" {
		b.WriteString("(* is the current desk)\n")
	}
	return ok(text("%s", strings.TrimRight(b.String(), "\n")))
}

type deskRef struct {
	Desk string `json:"desk"`
}

func runDeskUse(ctx context.Context, s *Session, raw json.RawMessage) (Result, error) {
	var a deskRef
	if err := decode(raw, &a); err != nil {
		return Result{}, err
	}
	if a.Desk == "" {
		return Result{}, errors.New("desk is required: which desk to switch to")
	}
	t, err := s.desk(ctx, a.Desk)
	if err != nil {
		return Result{}, err
	}
	return s.attach(ctx, t, fmt.Sprintf("Now working on %s.", t.handle()))
}

func runDeskClose(ctx context.Context, s *Session, raw json.RawMessage) (Result, error) {
	var a deskRef
	if err := decode(raw, &a); err != nil {
		return Result{}, err
	}
	t, err := s.desk(ctx, a.Desk)
	if err != nil {
		return Result{}, err
	}
	if err := t.d.Close(ctx); err != nil {
		return Result{}, err
	}
	if isLocal(t.handle()) {
		s.setCurrent("")
		return ok(text("Done with the user's own desktop: it is no longer shared with you. Nothing on it was closed."))
	}
	if s.getCurrent() == t.handle() || (a.Desk == "" && s.getCurrent() != "") {
		s.setCurrent("")
	}
	s.mu.Lock()
	delete(s.screens, t.handle())
	s.mu.Unlock()
	return ok(text("Desk %s is closed; everything on it is gone.", t.handle()))
}
