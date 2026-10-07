// Package gateway lets other programs use bangboo over HTTP and WebSocket:
// an Electron app, a website, anything in any language. It serves the tools
// (the same ones MCP and `bangboo call` serve), a list of desks, and a live
// view of any desk a page can embed with one element, <phaethon-desk>.
//
// The gateway holds the keys to every desk bangboo knows, and the desktop it
// runs on is one of them, so it is built to be reached only by what the user
// meant to let reach it: it listens on loopback, checks the Host header
// against DNS rebinding, answers only same-origin pages and the origins the
// user named, wants a master token in a file for anything that acts on its
// own, and gives pages an embed token instead: one desk, for a while.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/justin06lee/bangboo/hosts"
	"github.com/justin06lee/bangboo/local"
	"github.com/justin06lee/bangboo/tools"
)

// Caller is what the gateway needs of a tools session. *tools.Session is one.
type Caller interface {
	Call(ctx context.Context, name string, args json.RawMessage) tools.Result
}

// Config is what a gateway is made from.
type Config struct {
	// Addr is where it listens, host:port. Serve replaces it with the
	// address it really got when the port was 0.
	Addr string
	// UnsafeBind says a non-loopback Addr was asked for on purpose. It only
	// widens which Host headers are believed; refusing the bind is the
	// caller's to do (see CheckBind).
	UnsafeBind bool

	Registry *hosts.Registry
	// Token is the master token.
	Token string
	// AllowOrigins are the pages, besides the gateway's own, that may call
	// the API and embed the player: scheme://host[:port], exactly.
	AllowOrigins []string

	// OpenLocal opens the machine's own desk as a person. It is
	// local.Open(local.Person) unless a test brings a display of its own.
	OpenLocal func() (*local.Desk, error)
	// NewSession makes the tools session behind one X-Bangboo-Session.
	// Sessions live in memory only, so no two apps share a current desk.
	NewSession func() Caller

	// Version is what GET /v1/version says the gateway is.
	Version string

	// Logf, when set, hears what happened: streams opening, desks taken over.
	Logf func(format string, args ...any)
}

// Server is the gateway.
type Server struct {
	cfg     Config
	reg     *hosts.Registry
	token   string
	origins []string // normalized

	embeds   *embeds
	running  setups
	sessions *sessions
	holds    *holds
	views    *viewSessions
	toolList []tools.Tool
	toolName map[string]bool

	streams sync.WaitGroup
	mux     *http.ServeMux

	mu      sync.Mutex
	host    string // where it listens: the host part, lower case
	port    string
	baseCtx context.Context
}

// New makes a gateway. It does not listen: give Serve a listener.
func New(cfg Config) (*Server, error) {
	if cfg.Token == "" {
		return nil, errors.New("gateway: no token")
	}
	if cfg.Registry == nil {
		reg, err := hosts.Load()
		if err != nil {
			return nil, err
		}
		cfg.Registry = reg
	}
	if cfg.OpenLocal == nil {
		cfg.OpenLocal = func() (*local.Desk, error) { return local.Open(local.Person) }
	}
	if cfg.NewSession == nil {
		reg := cfg.Registry
		cfg.NewSession = func() Caller { return tools.NewSession(reg, "") }
	}
	s := &Server{
		cfg:      cfg,
		reg:      cfg.Registry,
		token:    cfg.Token,
		embeds:   newEmbeds(),
		sessions: newSessions(cfg.NewSession),
		holds:    newHolds(),
		views:    newViewSessions(),
		toolName: map[string]bool{},
		baseCtx:  context.Background(),
	}
	for _, o := range cfg.AllowOrigins {
		n, err := NormalizeOrigin(o)
		if err != nil {
			return nil, err
		}
		s.origins = append(s.origins, n)
	}
	// Tools do not depend on a session; ask one for the list.
	s.toolList = tools.NewSession(cfg.Registry, "").Tools()
	for _, t := range s.toolList {
		s.toolName[t.Name] = true
	}
	if cfg.Addr != "" {
		s.setAddr(cfg.Addr)
	}
	s.routes()
	return s, nil
}

func (s *Server) logf(format string, args ...any) {
	if s.cfg.Logf != nil {
		s.cfg.Logf(format, args...)
	}
}

func (s *Server) setAddr(addr string) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return
	}
	s.mu.Lock()
	s.host, s.port = strings.ToLower(host), port
	s.mu.Unlock()
}

// Handler is the whole gateway, checks included.
func (s *Server) Handler() http.Handler { return http.HandlerFunc(s.serve) }

// Serve answers on ln until ctx ends, then stops taking requests, closes the
// live streams (handing back any desk a person had taken over) and returns.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	s.setAddr(ln.Addr().String())
	base, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.mu.Lock()
	s.baseCtx = base
	s.mu.Unlock()

	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		// Every request context, and so every stream, ends with the base.
		BaseContext: func(net.Listener) context.Context { return base },
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	_ = srv.Shutdown(sctx)
	cancel()
	// Streams undo their take-overs as they end; give them the moment it takes.
	wait := make(chan struct{})
	go func() { s.streams.Wait(); close(wait) }()
	select {
	case <-wait:
	case <-time.After(6 * time.Second):
	}
	_ = srv.Close()
	if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// ---- who may reach it -------------------------------------------------------

// CheckBind says whether an address is on loopback only. A gateway is
// started on anything else only when the user says so.
func CheckBind(addr string) (loopback bool, err error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false, fmt.Errorf("--addr %q: %w", addr, err)
	}
	if host == "" {
		return false, nil // every interface
	}
	if strings.EqualFold(host, "localhost") {
		return true, nil
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback(), nil
	}
	ips, err := net.LookupIP(host)
	if err != nil || len(ips) == 0 {
		return false, nil
	}
	for _, ip := range ips {
		if !ip.IsLoopback() {
			return false, nil
		}
	}
	return true, nil
}

// hostAllowed is the DNS-rebinding check. A page on evil.example whose name
// has been pointed at 127.0.0.1 reaches this gateway with its own name in the
// Host header, and that is what gives it away: only the names this gateway
// is reached by are believed.
func (s *Server) hostAllowed(hostHeader string) bool {
	s.mu.Lock()
	lhost, lport := s.host, s.port
	s.mu.Unlock()

	h, p, err := net.SplitHostPort(hostHeader)
	if err != nil {
		h, p = strings.Trim(hostHeader, "[]"), "80" // no port: the default one
	}
	if p != lport {
		return false
	}
	h = strings.TrimSuffix(strings.ToLower(h), ".")
	switch h {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	if h == lhost && lhost != "" && lhost != "0.0.0.0" && lhost != "::" {
		return true
	}
	if s.cfg.UnsafeBind {
		// On purpose reachable from elsewhere: an IP address in the Host
		// header cannot have been rebound (a page's origin would be that
		// address), and neither can this machine's own name.
		if net.ParseIP(h) != nil {
			return true
		}
		if name, err := os.Hostname(); err == nil && strings.EqualFold(strings.SplitN(name, ".", 2)[0], strings.SplitN(h, ".", 2)[0]) {
			return true
		}
	}
	return false
}

// NormalizeOrigin turns what a user typed into an origin as a browser writes
// it in an Origin header: lower case, no default port, nothing after the
// host. There is no wildcard and no "null": a page allowed by either would be
// any page.
func NormalizeOrigin(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" || u.Hostname() == "" ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.User != nil || strings.Contains(raw, "*") {
		return "", fmt.Errorf("origin %q: want scheme://host or scheme://host:port, exactly as a browser sends it (no path, no wildcard)", raw)
	}
	scheme, host := strings.ToLower(u.Scheme), strings.ToLower(u.Hostname())
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	return scheme + "://" + host, nil
}

// originAllowed is whether a page at origin may talk to the gateway: the
// gateway's own pages always, and the ones the user named.
func (s *Server) originAllowed(origin string, r *http.Request) bool {
	n, err := NormalizeOrigin(origin)
	if err != nil {
		return false
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if self, err := NormalizeOrigin(scheme + "://" + r.Host); err == nil && n == self {
		return true
	}
	for _, o := range s.origins {
		if n == o {
			return true
		}
	}
	return false
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	if !s.hostAllowed(r.Host) {
		writeErr(w, http.StatusForbidden, "unexpected Host header: this gateway answers to its own address, localhost, 127.0.0.1 and [::1]")
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		if !s.originAllowed(origin, r) {
			writeErr(w, http.StatusForbidden, "this page's origin is not allowed; start the gateway with --allow-origin "+origin+" to allow it")
			return
		}
		// CORS headers only for the origins let in, and only because they
		// were asked for.
		h.Add("Vary", "Origin")
		h.Set("Access-Control-Allow-Origin", origin)
		h.Set("Access-Control-Expose-Headers", "X-Bangboo-Session")
		if r.Method == http.MethodOptions {
			h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Bangboo-Session")
			h.Set("Access-Control-Max-Age", "600")
			if r.Header.Get("Access-Control-Request-Private-Network") == "true" {
				h.Set("Access-Control-Allow-Private-Network", "true")
			}
		}
	}
	if r.Method == http.MethodOptions {
		// A preflight carries no credentials, so it is answered before
		// any are asked for.
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.mux.ServeHTTP(w, r)
}

// ---- who they are -----------------------------------------------------------

type principal struct {
	master bool
	emb    grant
}

var (
	errNoAuth      = errors.New("this needs a token: Authorization: Bearer <the master token in gateway.token>, or an embed token")
	errMasterInURL = errors.New("the master token is never accepted in a URL; send it in an Authorization header, or mint an embed token (POST /v1/embed) for a page")
)

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

// who reads the credentials on a request: a Bearer header (the master token
// or an embed token), or an embed token in ?t=, which is the only way a page
// can authorize a WebSocket.
func (s *Server) who(r *http.Request) (principal, error) {
	if tok := bearer(r); tok != "" {
		if isMaster(s.token, tok) {
			return principal{master: true}, nil
		}
		if e, ok := s.embeds.lookup(tok); ok {
			return principal{emb: e}, nil
		}
		return principal{}, errors.New("that token is wrong or has expired")
	}
	if tok := r.URL.Query().Get("t"); tok != "" {
		if isMaster(s.token, tok) {
			return principal{}, errMasterInURL
		}
		if e, ok := s.embeds.lookup(tok); ok {
			return principal{emb: e}, nil
		}
		return principal{}, errors.New("that token is wrong or has expired")
	}
	return principal{}, errNoAuth
}

func (s *Server) denyAuth(w http.ResponseWriter, err error) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="bangboo gateway"`)
	writeErr(w, http.StatusUnauthorized, err.Error())
}

// master is for everything an embed token may not do.
func (s *Server) master(w http.ResponseWriter, r *http.Request) bool {
	p, err := s.who(r)
	if err != nil {
		s.denyAuth(w, err)
		return false
	}
	if !p.master {
		writeErr(w, http.StatusForbidden, "an embed token is for watching one desk; this needs the master token")
		return false
	}
	return true
}

// forDesk is for what a token scoped to a desk may do to that desk.
func (s *Server) forDesk(w http.ResponseWriter, r *http.Request, handle string) (principal, bool) {
	p, err := s.who(r)
	if err != nil {
		s.denyAuth(w, err)
		return p, false
	}
	if !p.master && p.emb.desk != handle {
		writeErr(w, http.StatusForbidden, "this token is for another desk")
		return p, false
	}
	return p, true
}

// ---- answers ----------------------------------------------------------------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
