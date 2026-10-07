package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/justin06lee/bangboo/desk"
	"github.com/justin06lee/bangboo/local"
	"github.com/justin06lee/bangboo/tools"
	"github.com/justin06lee/hollow/api"
	"github.com/justin06lee/hollow/client"
)

func (s *Server) routes() {
	m := http.NewServeMux()
	m.HandleFunc("GET /{$}", s.handleIndex)
	m.HandleFunc("GET /v1/tools", s.handleTools)
	m.HandleFunc("POST /v1/call/{tool}", s.handleCall)
	m.HandleFunc("GET /v1/desks", s.handleDesks)
	// A handle is host/id, which is two path segments, and what follows is
	// the action: the pattern cannot say that, so the handler splits it.
	m.HandleFunc("GET /v1/desks/{path...}", s.handleDeskGET)
	m.HandleFunc("POST /v1/desks/{path...}", s.handleDeskPOST)
	m.HandleFunc("POST /v1/embed", s.handleEmbed)
	m.HandleFunc("GET /v1/version", s.handleVersion)
	m.HandleFunc("GET /v1/hosts", s.handleHosts)
	m.HandleFunc("POST /v1/hosts", s.handleHostAdd)
	m.HandleFunc("DELETE /v1/hosts/{name}", s.handleHostRemove)
	m.HandleFunc("POST /v1/hosts/setup", s.handleHostSetup)
	m.HandleFunc("POST /v1/hosts/check", s.handleHostCheck)
	m.HandleFunc("POST /v1/hosts/{name}/uninstall", s.handleHostUninstall)
	m.HandleFunc("GET /v1/local", s.handleLocal)
	m.HandleFunc("PUT /v1/local/share", s.handleShare)
	m.HandleFunc("DELETE /v1/local/share", s.handleUnshare)
	m.HandleFunc("GET /embed/phaethon-desk.js", s.handleComponent)
	m.HandleFunc("GET /embed/desk", s.handleEmbedPage)
	m.HandleFunc("GET /embed/player.js", s.handleAsset("web/player.js", "text/javascript; charset=utf-8"))
	m.HandleFunc("GET /embed/player.css", s.handleAsset("web/player.css", "text/css; charset=utf-8"))
	s.mux = m
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintln(w, "bangboo gateway. The API is under /v1, the <phaethon-desk> component at /embed/phaethon-desk.js.")
}

// ---- tools ------------------------------------------------------------------

func (s *Server) handleTools(w http.ResponseWriter, r *http.Request) {
	if !s.master(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, s.toolList)
}

const maxCallBody = 8 << 20

func (s *Server) handleCall(w http.ResponseWriter, r *http.Request) {
	if !s.master(w, r) {
		return
	}
	name := r.PathValue("tool")
	if !s.toolName[name] {
		writeErr(w, http.StatusNotFound, fmt.Sprintf("no tool called %q; GET /v1/tools lists them", name))
		return
	}
	key := strings.TrimSpace(r.Header.Get("X-Bangboo-Session"))
	if key == "" {
		key = "default"
	}
	if len(key) > 128 {
		writeErr(w, http.StatusBadRequest, "X-Bangboo-Session is too long (128 bytes at most)")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxCallBody))
	if err != nil {
		writeErr(w, http.StatusRequestEntityTooLarge, "the request body is too large")
		return
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		body = []byte("{}")
	}
	if !json.Valid(body) {
		writeErr(w, http.StatusBadRequest, "the body has to be the tool's arguments as one JSON object")
		return
	}
	res := s.sessions.get(key).Call(r.Context(), name, body)
	if res.Content == nil {
		res.Content = []tools.Content{}
	}
	w.Header().Set("X-Bangboo-Session", key)
	writeJSON(w, http.StatusOK, res)
}

// sessions keeps a tools session for each X-Bangboo-Session, in memory only.
// A session is where "the current desk" lives, so two apps that name their
// sessions differently never act on each other's desk.
type sessions struct {
	mk func() Caller
	mu sync.Mutex
	m  map[string]*sessionEntry
}

type sessionEntry struct {
	c    Caller
	used time.Time
}

const maxSessions = 256

func newSessions(mk func() Caller) *sessions {
	return &sessions{mk: mk, m: map[string]*sessionEntry{}}
}

func (ss *sessions) get(key string) Caller {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if e, ok := ss.m[key]; ok {
		e.used = time.Now()
		return e.c
	}
	if len(ss.m) >= maxSessions {
		// The one unused longest goes: a session forgotten only costs its
		// app the current desk, and asking again names it.
		var oldest string
		var at time.Time
		for k, e := range ss.m {
			if oldest == "" || e.used.Before(at) {
				oldest, at = k, e.used
			}
		}
		delete(ss.m, oldest)
	}
	e := &sessionEntry{c: ss.mk(), used: time.Now()}
	ss.m[key] = e
	return e.c
}

// ---- desks ------------------------------------------------------------------

// DeskRow is one desk in the gateway's list.
type DeskRow struct {
	Handle    string `json:"handle"`
	Host      string `json:"host"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	State     string `json:"state"`
	OS        string `json:"os"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Paused    bool   `json:"paused"`
	Watchers  int    `json:"watchers"`
	Available bool   `json:"available"`
	Error     string `json:"error,omitempty"`
}

func rowOf(host string, d api.Desk) DeskRow {
	return DeskRow{
		Handle: host + "/" + d.ID, Host: host, ID: d.ID, Name: d.Name, State: d.State, OS: d.OS,
		Width: d.Width, Height: d.Height, Paused: d.Paused, Watchers: d.Watchers,
		Available: d.State == api.DeskReady, Error: d.Error,
	}
}

// localRow is the machine's own desk: always listed, and says whether it can
// be driven from here and, if not, why.
func (s *Server) localRow() DeskRow {
	row := DeskRow{
		Handle: local.Host + "/" + local.ID, Host: local.Host, ID: local.ID, Name: local.ID,
		State: "unavailable", OS: runtime.GOOS, Paused: local.PersonHasIt(),
	}
	d, err := s.cfg.OpenLocal()
	if err == nil {
		var info api.Desk
		if info, err = d.Info(context.Background()); err == nil {
			row.State, row.Width, row.Height, row.Available = info.State, info.Width, info.Height, true
			row.Paused = info.Paused
		}
	}
	if err != nil {
		row.Error = err.Error()
	}
	return row
}

func (s *Server) handleDesks(w http.ResponseWriter, r *http.Request) {
	if !s.master(w, r) {
		return
	}
	list := s.reg.List()
	type answer struct {
		rows []DeskRow
		err  error
	}
	answers := make([]answer, len(list))
	var wg sync.WaitGroup
	for i, h := range list {
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			c, err := s.reg.Client(name)
			if err != nil {
				answers[i].err = err
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
			defer cancel()
			ds, err := c.Desks(ctx)
			if err != nil {
				answers[i].err = err
				return
			}
			for _, d := range ds {
				answers[i].rows = append(answers[i].rows, rowOf(name, d))
			}
		}(i, h.Name)
	}
	rows := []DeskRow{s.localRow()}
	wg.Wait()
	errs := map[string]string{}
	for i, h := range list {
		rows = append(rows, answers[i].rows...)
		if answers[i].err != nil {
			errs[h.Name] = answers[i].err.Error()
		}
	}
	out := map[string]any{"desks": rows}
	if len(errs) > 0 {
		out["errors"] = errs
	}
	writeJSON(w, http.StatusOK, out)
}

// splitDeskPath cuts "tenet/ab12/stream" into the handle and what is asked of
// it. Handles are host/id, or local/desktop.
func splitDeskPath(p string) (handle, action string) {
	p = strings.Trim(p, "/")
	for _, a := range []string{"stream", "pause", "screenshot"} {
		if h, ok := strings.CutSuffix(p, "/"+a); ok {
			return h, a
		}
	}
	return p, ""
}

// parseHandle checks a handle and splits it.
func parseHandle(h string) (host, id string, err error) {
	host, id, ok := strings.Cut(h, "/")
	if !ok || host == "" || id == "" || strings.Contains(id, "/") || strings.ContainsAny(h, "\x00\r\n") {
		return "", "", fmt.Errorf("%q is not a desk handle: host/id as GET /v1/desks shows it, or local/desktop", h)
	}
	if host == local.Host && id != local.ID {
		return "", "", errors.New("the machine's own desk is local/desktop")
	}
	return host, id, nil
}

// normalizeHandle is the one spelling a token is scoped by.
func normalizeHandle(h string) string {
	if h == local.Host {
		return local.Host + "/" + local.ID
	}
	return h
}

// deskFor is a desk to act on as a person: the token holder is the user's own
// app, so the local desk is opened as the user, not as an agent.
func (s *Server) deskFor(host, id string) (desk.Desk, error) {
	if host == local.Host {
		return s.cfg.OpenLocal()
	}
	c, err := s.reg.Client(host)
	if err != nil {
		return nil, err
	}
	return &desk.Hollow{C: c, Host: host, ID: id}, nil
}

func statusOf(err error) int {
	var he *httpError
	if errors.As(err, &he) {
		return he.status
	}
	var ce *client.Error
	if errors.As(err, &ce) && ce.Status >= 400 {
		if ce.Status == http.StatusNotFound {
			return http.StatusNotFound
		}
		return http.StatusBadGateway
	}
	return http.StatusBadGateway
}

// httpError is a failure with the status it should be answered with.
type httpError struct {
	status int
	msg    string
}

func (e *httpError) Error() string { return e.msg }

func errStatus(status int, format string, a ...any) error {
	return &httpError{status: status, msg: fmt.Sprintf(format, a...)}
}

func (s *Server) handleDeskGET(w http.ResponseWriter, r *http.Request) {
	handle, action := splitDeskPath(r.PathValue("path"))
	host, id, err := parseHandle(handle)
	if err != nil {
		// Unauthenticated callers learn nothing about handles.
		if _, aerr := s.who(r); aerr != nil {
			s.denyAuth(w, aerr)
			return
		}
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	handle = host + "/" + id
	switch action {
	case "stream":
		p, ok := s.forDesk(w, r, handle)
		if !ok {
			return
		}
		s.handleStream(w, r, p, host, id)
	case "screenshot":
		if !s.master(w, r) {
			return
		}
		s.handleScreenshot(w, r, host, id)
	case "":
		if !s.master(w, r) {
			return
		}
		s.handleDeskInfo(w, r, host, id)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "use POST for "+action)
	}
}

func (s *Server) handleDeskPOST(w http.ResponseWriter, r *http.Request) {
	handle, action := splitDeskPath(r.PathValue("path"))
	host, id, err := parseHandle(handle)
	if err != nil {
		if _, aerr := s.who(r); aerr != nil {
			s.denyAuth(w, aerr)
			return
		}
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	if action != "pause" {
		writeErr(w, http.StatusNotFound, "no such route")
		return
	}
	p, ok := s.forDesk(w, r, host+"/"+id)
	if !ok {
		return
	}
	if !p.master && p.emb.viewOnly {
		writeErr(w, http.StatusForbidden, "this token is view-only: it cannot take the desk over")
		return
	}
	var req struct {
		Paused *bool `json:"paused"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil || req.Paused == nil {
		writeErr(w, http.StatusBadRequest, `the body is {"paused": true} to take the desk over, false to hand it back`)
		return
	}
	row, err := s.setPaused(r.Context(), host, id, *req.Paused)
	if err != nil {
		writeErr(w, statusOf(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, row)
}

// setPaused takes a desk from agents, or gives it back, and says how it is
// now. On the local desk a person's hold is what local.Claim records, and it
// lapses a minute after the last claim.
func (s *Server) setPaused(ctx context.Context, host, id string, paused bool) (DeskRow, error) {
	if host == local.Host {
		if _, err := s.cfg.OpenLocal(); err != nil {
			return DeskRow{}, errStatus(http.StatusServiceUnavailable, "the local desk is not available: %v", err)
		}
		var err error
		if paused {
			err = local.Claim()
		} else {
			err = local.Release()
		}
		if err != nil {
			return DeskRow{}, err
		}
		return s.localRow(), nil
	}
	c, err := s.reg.Client(host)
	if err != nil {
		return DeskRow{}, errStatus(http.StatusNotFound, "%v", err)
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	d, err := c.Pause(cctx, id, paused)
	if err != nil {
		return DeskRow{}, err
	}
	return rowOf(host, d), nil
}

func (s *Server) handleDeskInfo(w http.ResponseWriter, r *http.Request, host, id string) {
	if host == local.Host {
		writeJSON(w, http.StatusOK, s.localRow())
		return
	}
	c, err := s.reg.Client(host)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	d, err := c.Desk(ctx, id)
	if err != nil {
		writeErr(w, statusOf(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rowOf(host, d))
}

// handleScreenshot is one picture of a desk: png by default, or ?format=jpeg
// (with ?quality=), scaled down to ?max_w= wide.
func (s *Server) handleScreenshot(w http.ResponseWriter, r *http.Request, host, id string) {
	d, err := s.deskFor(host, id)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	q := r.URL.Query()
	o := client.ShotOptions{Format: strings.ToLower(q.Get("format")), Quality: queryInt(r, "quality", 80, 1, 100)}
	switch o.Format {
	case "", "png":
		o.Format = "png"
	case "jpeg", "jpg":
		o.Format = "jpeg"
	default:
		writeErr(w, http.StatusBadRequest, "format is png or jpeg")
		return
	}
	if mw := queryInt(r, "max_w", 0, 0, 7680); mw > 0 {
		o.FitW, o.FitH = mw, 1<<14
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	sh, err := d.Shoot(ctx, o)
	if err != nil {
		writeErr(w, statusOf(err), err.Error())
		return
	}
	h := w.Header()
	h.Set("Content-Type", sh.MIME)
	h.Set("Cache-Control", "no-store")
	h.Set("X-Screen-Width", strconv.Itoa(sh.ScreenW))
	h.Set("X-Screen-Height", strconv.Itoa(sh.ScreenH))
	_, _ = w.Write(sh.Data)
}

// ---- embed tokens -----------------------------------------------------------

type embedRequest struct {
	Desk     string `json:"desk"`
	TTL      *int   `json:"ttl_s"`
	ViewOnly bool   `json:"view_only"`
}

// resolveDesk turns what a backend calls a desk (host/id, local, or a bare id
// or name) into the one handle a token is scoped by. A VM desk has to exist:
// a token for a typo helps nobody.
func (s *Server) resolveDesk(ctx context.Context, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", errStatus(http.StatusBadRequest, `"desk" is needed: host/id from GET /v1/desks, or local/desktop`)
	}
	if ref == local.Host || ref == local.Host+"/"+local.ID {
		return local.Host + "/" + local.ID, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if host, id, ok := strings.Cut(ref, "/"); ok {
		c, err := s.reg.Client(host)
		if err != nil {
			return "", errStatus(http.StatusNotFound, "%v", err)
		}
		d, err := c.Desk(ctx, id)
		if err != nil {
			return "", errStatus(statusOf(err), "%s: %v", ref, err)
		}
		return host + "/" + d.ID, nil
	}
	type hit struct {
		handle string
		ok     bool
	}
	list := s.reg.List()
	hits := make([]hit, len(list))
	var wg sync.WaitGroup
	for i, h := range list {
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			c, err := s.reg.Client(name)
			if err != nil {
				return
			}
			if d, err := c.Desk(ctx, ref); err == nil {
				hits[i] = hit{name + "/" + d.ID, true}
			}
		}(i, h.Name)
	}
	wg.Wait()
	var found []string
	for _, h := range hits {
		if h.ok {
			found = append(found, h.handle)
		}
	}
	sort.Strings(found)
	switch len(found) {
	case 0:
		return "", errStatus(http.StatusNotFound, "no desk %q on any host", ref)
	case 1:
		return found[0], nil
	}
	return "", errStatus(http.StatusConflict, "%q is on more than one host (%s); say which, as host/id", ref, strings.Join(found, ", "))
}

func (s *Server) handleEmbed(w http.ResponseWriter, r *http.Request) {
	if !s.master(w, r) {
		return
	}
	var req embedRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, `the body is {"desk": "host/id", "ttl_s": 900, "view_only": false}`)
		return
	}
	ttl := defaultTTL
	if req.TTL != nil {
		if *req.TTL < 1 {
			writeErr(w, http.StatusBadRequest, "ttl_s is at least 1 second")
			return
		}
		ttl = time.Duration(*req.TTL) * time.Second
		if ttl > maxTTL {
			ttl = maxTTL // a token is for a session, not for good
		}
	}
	handle, err := s.resolveDesk(r.Context(), req.Desk)
	if err != nil {
		writeErr(w, statusOf(err), err.Error())
		return
	}
	tok, exp, err := s.embeds.mint(handle, ttl, req.ViewOnly)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, errTooManyEmbeds) {
			status = http.StatusTooManyRequests
		}
		writeErr(w, status, err.Error())
		return
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	e := Embed{Token: tok, Desk: handle, Expires: exp, ViewOnly: req.ViewOnly}
	u := url.URL{Scheme: scheme, Host: r.Host, Path: "/embed/desk", RawQuery: e.Query()}
	writeJSON(w, http.StatusOK, map[string]any{
		"url": u.String(), "token": tok, "expires": exp.UTC().Format(time.RFC3339),
		"desk": handle, "ttl_s": int(ttl / time.Second), "view_only": req.ViewOnly,
	})
}

// Embed is an embed token, minted from Go by a program that runs the
// gateway itself (Server.Embed): what a page needs to show one desk.
type Embed struct {
	Token    string
	Desk     string // the handle it is scoped to: host/id, or local/desktop
	Expires  time.Time
	ViewOnly bool
}

// Query is the player page's query for this token: the gateway serves the
// page at /embed/desk?<Query>, which is what a plain iframe opens.
func (e Embed) Query() string { return url.Values{"desk": {e.Desk}, "t": {e.Token}}.Encode() }

// Embed mints an embed token for one desk — host/id, local, or a desk's id
// or name — good for ttl (15 minutes for 0, at most 12 hours). It is what
// POST /v1/embed does, for a program that holds the gateway in-process.
func (s *Server) Embed(ctx context.Context, deskRef string, ttl time.Duration, viewOnly bool) (Embed, error) {
	switch {
	case ttl <= 0:
		ttl = defaultTTL
	case ttl > maxTTL:
		ttl = maxTTL
	}
	handle, err := s.resolveDesk(ctx, deskRef)
	if err != nil {
		return Embed{}, err
	}
	tok, exp, err := s.embeds.mint(handle, ttl, viewOnly)
	if err != nil {
		return Embed{}, err
	}
	return Embed{Token: tok, Desk: handle, Expires: exp, ViewOnly: viewOnly}, nil
}

// queryInt reads a number from the query, clamped.
func queryInt(r *http.Request, key string, def, lo, hi int) int {
	n, err := strconv.Atoi(r.URL.Query().Get(key))
	if err != nil {
		return def
	}
	return min(max(n, lo), hi)
}
