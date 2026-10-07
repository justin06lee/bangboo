package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/justin06lee/bangboo/desk"
	"github.com/justin06lee/bangboo/hosts"
	"github.com/justin06lee/bangboo/local"
	"github.com/justin06lee/hollow/api"
	"github.com/justin06lee/hollow/client"
)

// A desktop, served to other machines.
//
// A Host answers for this machine's own desktop the way a hollow host answers
// for its VMs, route for route, so another bangboo adds it like any host —
// `bangboo host add <code>` — and finds it there as NAME/desktop: listed with
// the VM desks, watched and taken over through its gateway and the
// <phaethon-desk> element, and driven by agents with the tools. It has one
// desk, called desktop, and starts no VMs.
//
// Who gets in is the token's to say, or the network's: a mesh that proves
// who sent each packet (makima, Tailscale, WireGuard) can be trusted for the
// addresses it hands out (HostConfig.Trust). Whoever gets in has the desktop
// as its owner has it — a person: the screen, the keyboard, commands and
// files — unless the request says it asks for an agent (desk.RoleHeader), and
// then this machine's own share decides, exactly as for an agent here.
//
// It answers programs, not pages: a request a browser sent is refused. A page
// shows a served desktop through a gateway, which reaches it as a host.

// HostConfig is what a Host is made from.
type HostConfig struct {
	// Name is what the desktop calls itself. Default: this machine's name.
	Name string
	// Token is the bearer token a caller shows (HostToken keeps one). With
	// none, only callers Trust lets in get in.
	Token string
	// Trust lets a request in without a token: for a network that has
	// already proven who sent it (TrustNetworks). A request let in this way
	// must also have reached the desktop by an IP address or one of Names, so
	// a page whose own name points here (DNS rebinding) is turned away.
	Trust func(r *http.Request) bool
	// Names are host names, besides IP addresses and localhost, by which a
	// trusted caller may reach the desktop: name.makima, say.
	Names []string
	// ViewOnly serves the screen and nothing else, to everyone: no input,
	// take-over, commands, files, windows or clipboard.
	ViewOnly bool
	// Version is what the desktop says it runs.
	Version string
	// URLs, when set, is where the desktop says it can be reached.
	URLs func() []string
	// OpenLocal opens the desktop for a role. local.Open unless a test brings
	// a display of its own.
	OpenLocal func(local.Role) (*local.Desk, error)
	// Logf, when set, hears what happened: streams opening, take-overs.
	Logf func(format string, args ...any)
}

// Host is this machine's desktop, served. It is an http.Handler.
type Host struct {
	cfg     HostConfig
	mux     *http.ServeMux
	live    *Server // the gateway's stream machinery, for the one desk
	started time.Time
}

// NewHost makes a Host. It does not listen: serve it with any http.Server,
// or on loopback and the mesh with Listen.
func NewHost(cfg HostConfig) (*Host, error) {
	if cfg.Token == "" && cfg.Trust == nil {
		return nil, errors.New("gateway: a desktop host needs a token, a trusted network, or both")
	}
	if cfg.Name == "" {
		cfg.Name = shortHostname()
	}
	if cfg.OpenLocal == nil {
		cfg.OpenLocal = local.Open
	}
	if cfg.Version == "" {
		cfg.Version = "dev"
	}
	h := &Host{cfg: cfg, started: time.Now()}
	h.live = &Server{
		cfg: Config{
			OpenLocal: func() (*local.Desk, error) { return cfg.OpenLocal(local.Person) },
			Logf:      cfg.Logf,
		},
		holds:   newHolds(),
		baseCtx: context.Background(),
	}
	h.routes()
	return h, nil
}

func shortHostname() string {
	name, err := os.Hostname()
	if err != nil || name == "" {
		return "desktop"
	}
	if i := strings.IndexByte(name, '.'); i > 0 {
		name = name[:i]
	}
	return strings.ToLower(name)
}

// Name is what the desktop calls itself.
func (h *Host) Name() string { return h.cfg.Name }

// Connect is a connect code for the desktop at urls: what another machine
// gives `bangboo host add` (or hosts.Registry.Add) to add it.
func (h *Host) Connect(urls []string) string {
	return client.Connect{URLs: urls, Token: h.cfg.Token, Name: h.cfg.Name}.Encode()
}

// Wait waits up to timeout for the live streams to end, which hands back any
// take-over they held. An http.Server's Shutdown leaves streams running:
// cancel the context the server gives its requests (BaseContext) first.
func (h *Host) Wait(timeout time.Duration) {
	done := make(chan struct{})
	go func() { h.live.streams.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(timeout):
	}
}

// HostToken reads the token a served desktop keeps in bangboo's state, making
// one on the first run; fresh replaces it, which turns away every machine
// that added the desktop with the old one.
func HostToken(fresh bool) (string, error) {
	path := filepath.Join(hosts.Dir(), "serve.token")
	if !fresh {
		if b, err := os.ReadFile(path); err == nil {
			if tok := strings.TrimSpace(string(b)); len(tok) >= 32 {
				return tok, nil
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	tok := hex.EncodeToString(raw)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(tok+"\n"), 0o600); err != nil {
		return "", err
	}
	return tok, os.Rename(tmp, path)
}

// TrustNetworks trusts requests from the given networks (CIDRs such as
// 10.77.0.0/16 for makima, 100.64.0.0/10 for Tailscale). Only a network that
// proves who sent each packet — a WireGuard mesh does — should be trusted:
// on a LAN anyone can take an address.
func TrustNetworks(cidrs ...string) (func(*http.Request) bool, error) {
	var nets []netip.Prefix
	for _, c := range cidrs {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		p, err := netip.ParsePrefix(c)
		if err != nil {
			a, aerr := netip.ParseAddr(c)
			if aerr != nil {
				return nil, fmt.Errorf("%q is not a network (CIDR) or an address", c)
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		nets = append(nets, p.Masked())
	}
	if len(nets) == 0 {
		return nil, errors.New("no networks to trust")
	}
	return func(r *http.Request) bool {
		ap, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil {
			return false
		}
		a := ap.Addr().Unmap()
		for _, n := range nets {
			if n.Contains(a) {
				return true
			}
		}
		return false
	}, nil
}

// ---- the door -----------------------------------------------------------------

func (h *Host) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Header.Get("Origin") != "" {
		writeErr(w, http.StatusForbidden, "this is a desktop served to other machines, and it answers programs, not pages: "+
			"to show it on a page, add it to a gateway (bangboo host add) and embed it from there")
		return
	}
	if r.URL.Path != "/v1/hello" && !h.authed(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="bangboo desktop"`)
		writeErr(w, http.StatusUnauthorized, "missing or wrong token")
		return
	}
	h.mux.ServeHTTP(w, r)
}

func (h *Host) authed(r *http.Request) bool {
	if tok := bearer(r); tok != "" && h.cfg.Token != "" && isMaster(h.cfg.Token, tok) {
		return true
	}
	return h.cfg.Trust != nil && h.cfg.Trust(r) && h.plainHost(r.Host)
}

// plainHost is the DNS-rebinding check for trusted callers: a program
// reaches the desktop by an address or by a name it was given; a page that
// rebound its own name to this machine carries that name instead.
func (h *Host) plainHost(hostHeader string) bool {
	name := hostHeader
	if hh, _, err := net.SplitHostPort(hostHeader); err == nil {
		name = hh
	}
	name = strings.TrimSuffix(strings.ToLower(strings.Trim(name, "[]")), ".")
	if name == "localhost" || net.ParseIP(name) != nil {
		return true
	}
	for _, n := range h.cfg.Names {
		if strings.EqualFold(strings.TrimSuffix(n, "."), name) {
			return true
		}
	}
	return false
}

// role is who a request is for: a person, unless it says an agent.
func role(r *http.Request) local.Role {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get(desk.RoleHeader)), "agent") {
		return local.Agent
	}
	return local.Person
}

func (h *Host) routes() {
	m := http.NewServeMux()
	m.HandleFunc("GET /v1/hello", h.handleHello)
	m.HandleFunc("GET /v1/status", h.handleStatus)
	m.HandleFunc("GET /v1/images", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, http.StatusOK, []api.Image{}) })
	m.HandleFunc("GET /v1/images/{os}", h.noVMs)
	m.HandleFunc("POST /v1/images/{os}/pull", h.noVMs)
	m.HandleFunc("GET /v1/desks", h.handleList)
	m.HandleFunc("POST /v1/desks", h.noVMs)
	m.HandleFunc("POST /v1/view", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusNotImplemented, "a served desktop has no viewer of its own: watch it through a gateway (bangboo view, or <phaethon-desk>)")
	})
	m.HandleFunc("GET /v1/secrets", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, http.StatusOK, []api.Secret{}) })
	m.HandleFunc("PUT /v1/secrets/{name}", h.noVault)
	m.HandleFunc("DELETE /v1/secrets/{name}", h.noVault)
	m.HandleFunc("/v1/desks/{id}", h.desk(h.handleDesk))
	m.HandleFunc("/v1/desks/{id}/{rest...}", h.desk(h.handleAction))
	h.mux = m
}

func (h *Host) noVMs(w http.ResponseWriter, r *http.Request) {
	writeErr(w, http.StatusNotImplemented, h.problem())
}

func (h *Host) noVault(w http.ResponseWriter, r *http.Request) {
	writeErr(w, http.StatusNotImplemented, "a served desktop has no vault: secrets live on hollow hosts")
}

func (h *Host) problem() string {
	return fmt.Sprintf("this is the desktop of %s, served by bangboo: its one desk is %s, and it starts no VMs", h.cfg.Name, local.ID)
}

func (h *Host) handleHello(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, api.Hello{Hollow: "bangboo " + h.cfg.Version, Name: h.cfg.Name})
}

func (h *Host) handleStatus(w http.ResponseWriter, r *http.Request) {
	st := api.Status{
		Version: "bangboo " + h.cfg.Version, Name: h.cfg.Name, OS: runtime.GOOS, Arch: runtime.GOARCH,
		Backend: desk.DesktopBackend, Ready: false, Problem: h.problem(),
		CPUs: runtime.NumCPU(), Desks: 1, Images: []api.Image{}, URLs: []string{},
	}
	if h.cfg.URLs != nil {
		st.URLs = h.cfg.URLs()
	}
	writeJSON(w, http.StatusOK, st)
}

// info is the desk as a hollow host lists it. Listing is not gated: it says
// only that the desktop is here and how big, and an agent that tries it
// hears from the share what it may do.
func (h *Host) info(ctx context.Context) (api.Desk, error) {
	d, err := h.cfg.OpenLocal(local.Person)
	if err != nil {
		return api.Desk{}, err
	}
	return d.Info(ctx)
}

func (h *Host) handleList(w http.ResponseWriter, r *http.Request) {
	info, err := h.info(r.Context())
	if err != nil {
		info = api.Desk{ID: local.ID, Name: local.ID, OS: runtime.GOOS, State: api.DeskFailed, Error: err.Error()}
	}
	writeJSON(w, http.StatusOK, []api.Desk{info})
}

// desk checks the desk in the path is the one desk there is.
func (h *Host) desk(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if id := r.PathValue("id"); id != local.ID {
			writeErr(w, http.StatusNotFound, fmt.Sprintf("no desk %q: a served desktop has one desk, %s", id, local.ID))
			return
		}
		next(w, r)
	}
}

func (h *Host) handleDesk(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		info, err := h.info(r.Context())
		if err != nil {
			h.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, info)
	case http.MethodDelete:
		// For an agent, closing the desktop is saying it has finished, which
		// ends the share; for a person it means nothing.
		d, err := h.cfg.OpenLocal(role(r))
		if err == nil {
			err = d.Close(r.Context())
		}
		if err != nil {
			h.fail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "GET or DELETE")
	}
}

// hostStatus is how a refusal reads to a hollow client: 423 for a desk a
// person has, as hollow answers for a paused VM.
func hostStatus(err error) int {
	switch {
	case errors.Is(err, local.ErrPaused):
		return http.StatusLocked
	case errors.Is(err, local.ErrNotShared):
		return http.StatusForbidden
	case errors.Is(err, errors.ErrUnsupported):
		return http.StatusNotImplemented
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout
	}
	return http.StatusInternalServerError
}

func (h *Host) fail(w http.ResponseWriter, err error) { writeErr(w, hostStatus(err), err.Error()) }

// viewOnlyRefused answers for what a view-only desktop does not do.
func (h *Host) viewOnlyRefused(w http.ResponseWriter) bool {
	if h.cfg.ViewOnly {
		writeErr(w, http.StatusForbidden, "this desktop is served view-only: its screen, and nothing else")
		return true
	}
	return false
}

const maxHostBody = 1 << 20

func decodeBody(r *http.Request, v any) error {
	if err := json.NewDecoder(io.LimitReader(r.Body, maxHostBody)).Decode(v); err != nil {
		return fmt.Errorf("the body is not the JSON this wants: %v", err)
	}
	return nil
}

// handleAction is everything under /v1/desks/desktop/: what hollow's agent
// does inside a VM, done to the desktop.
func (h *Host) handleAction(w http.ResponseWriter, r *http.Request) {
	rest, method := r.PathValue("rest"), r.Method
	ctx := r.Context()
	if rest == "stream" && method == http.MethodGet {
		h.handleStream(w, r)
		return
	}
	if rest == "pause" && method == http.MethodPost {
		h.handlePause(w, r)
		return
	}
	switch {
	case rest == "health" && method == http.MethodGet,
		rest == "screenshot" && method == http.MethodGet,
		rest == "cursor" && method == http.MethodGet,
		rest == "windows" && method == http.MethodGet,
		rest == "logs" && method == http.MethodGet:
	default:
		if h.viewOnlyRefused(w) {
			return
		}
	}
	d, err := h.cfg.OpenLocal(role(r))
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "this machine's desktop is not available: "+err.Error())
		return
	}
	switch {
	case rest == "logs" && method == http.MethodGet:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	case rest == "health" && method == http.MethodGet:
		sw, sh, err := d.Size()
		if err != nil {
			h.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, api.Health{Display: runtime.GOOS, Width: sw, Height: sh,
			Uptime: time.Since(h.started).Seconds(), Agent: "bangboo " + h.cfg.Version, Features: []string{"windows", "clipboard"}})
	case rest == "screenshot" && method == http.MethodGet:
		h.handleShot(w, r, d)
	case rest == "cursor" && method == http.MethodGet:
		c, err := d.Cursor(ctx)
		if err != nil {
			h.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, c)
	case rest == "input" && method == http.MethodPost:
		var in api.Input
		if err := decodeBody(r, &in); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := d.Input(ctx, in); err != nil {
			h.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case rest == "exec" && method == http.MethodPost:
		var req api.Exec
		if err := decodeBody(r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		res, err := d.Exec(ctx, req)
		if err != nil {
			h.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	case rest == "files" && method == http.MethodGet:
		f, err := d.GetFile(ctx, r.URL.Query().Get("path"))
		if err != nil {
			h.fail(w, err)
			return
		}
		defer f.Close()
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = io.Copy(w, f)
	case rest == "files" && method == http.MethodPut:
		if err := d.PutFile(ctx, r.URL.Query().Get("path"), r.Body); err != nil {
			h.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case rest == "windows" && method == http.MethodGet:
		ws, err := d.Windows(ctx)
		if err != nil {
			h.fail(w, err)
			return
		}
		if ws == nil {
			ws = []api.Window{}
		}
		writeJSON(w, http.StatusOK, ws)
	case rest == "windows" && method == http.MethodPost:
		var a api.WindowAction
		if err := decodeBody(r, &a); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := d.WindowAction(ctx, a); err != nil {
			h.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case rest == "clipboard" && method == http.MethodGet:
		text, err := d.Clipboard(ctx)
		if err != nil {
			h.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, api.Clipboard{Text: text})
	case rest == "clipboard" && method == http.MethodPut:
		var c api.Clipboard
		if err := decodeBody(r, &c); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := d.SetClipboard(ctx, c.Text); err != nil {
			h.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case rest == "record/start" && method == http.MethodPost:
		var rec api.Record
		_ = decodeBody(r, &rec)
		h.fail(w, errOr(d.RecordStart(ctx, rec.FPS)))
	case rest == "record/stop" && method == http.MethodPost:
		_, err := d.RecordStop(ctx)
		h.fail(w, errOr(err))
	case strings.HasPrefix(rest, "browser/") && method == http.MethodPost:
		// The desktop has no browser of its own to drive; the desk says so.
		_, err := d.BrowserOpen(ctx, api.BrowserOpen{})
		h.fail(w, errOr(err))
	default:
		writeErr(w, http.StatusNotFound, "no such route on a served desktop")
	}
}

// errOr is err, or one that says the desktop does not do this, for the
// calls a desktop answers only with a refusal.
func errOr(err error) error {
	if err == nil {
		return fmt.Errorf("the desktop did not do this: %w", errors.ErrUnsupported)
	}
	return err
}

// handleShot is hollow's screenshot: the query asks, the headers say the
// geometry.
func (h *Host) handleShot(w http.ResponseWriter, r *http.Request, d *local.Desk) {
	q := r.URL.Query()
	num := func(k string) int { n, _ := strconv.Atoi(q.Get(k)); return n }
	o := client.ShotOptions{
		X: num("x"), Y: num("y"), W: num("w"), H: num("h"),
		SettleMS: min(max(num("settle"), 0), 5000), NoCursor: q.Get("cursor") == "0",
		Format: q.Get("format"), Quality: num("quality"),
	}
	if fw, fh, ok := strings.Cut(q.Get("fit"), "x"); ok {
		o.FitW, _ = strconv.Atoi(fw)
		o.FitH, _ = strconv.Atoi(fh)
	}
	sh, err := d.Shoot(r.Context(), o)
	if err != nil {
		h.fail(w, err)
		return
	}
	hd := w.Header()
	hd.Set("Content-Type", sh.MIME)
	hd.Set("Cache-Control", "no-store")
	hd.Set("X-Screen-Width", strconv.Itoa(sh.ScreenW))
	hd.Set("X-Screen-Height", strconv.Itoa(sh.ScreenH))
	hd.Set("X-Image-Width", strconv.Itoa(sh.ImageW))
	hd.Set("X-Image-Height", strconv.Itoa(sh.ImageH))
	_, _ = w.Write(sh.Data)
}

// handlePause is a person taking the desktop from agents, or handing it
// back: the same hold a person at a gateway takes.
func (h *Host) handlePause(w http.ResponseWriter, r *http.Request) {
	if h.viewOnlyRefused(w) {
		return
	}
	if role(r) == local.Agent {
		writeErr(w, http.StatusForbidden, "only a person takes a desk over")
		return
	}
	var p api.Pause
	if err := decodeBody(r, &p); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var err error
	if p.Paused {
		err = local.Claim()
	} else {
		err = local.Release()
	}
	if err != nil {
		h.fail(w, err)
		return
	}
	info, err := h.info(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// handleStream is the live screen, as hollow streams a VM's: for a gateway
// on another machine, which shows it to its own viewers and passes on their
// pointer and keyboard while they hold the desk.
func (h *Host) handleStream(w http.ResponseWriter, r *http.Request) {
	if role(r) == local.Agent {
		writeErr(w, http.StatusForbidden, "the live stream is for a person; an agent takes screenshots")
		return
	}
	sp := streamParams{
		fps:      queryInt(r, "fps", defaultFPS, 1, maxFPS),
		quality:  queryInt(r, "quality", defaultQuality, 10, 95),
		maxW:     queryInt(r, "max_w", 0, 0, 7680),
		viewOnly: r.URL.Query().Get("input") == "0" || h.cfg.ViewOnly,
	}
	upgrade := isUpgrade(r)
	st, err := h.live.prepLocal(sp, upgrade)
	if err != nil {
		writeErr(w, statusOf(err), err.Error())
		return
	}
	if !upgrade {
		writeErr(w, http.StatusUpgradeRequired, "this is a WebSocket: connect with ws://")
		return
	}
	h.live.pump(w, r, st, sp, time.Time{}, true)
}
