package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/justin06lee/bangboo/tools"
)

func TestTokenFile(t *testing.T) {
	t.Setenv("BANGBOO_HOME", t.TempDir())
	tok, err := LoadToken()
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(tok) {
		t.Fatalf("token %q is not 32 bytes of hex", tok)
	}
	st, err := os.Stat(TokenPath())
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("token file mode %v, want 0600", st.Mode().Perm())
	}
	again, err := LoadToken()
	if err != nil || again != tok {
		t.Fatalf("second run got %q, %v; want the same token", again, err)
	}
	// A token somebody else could read is tightened, not trusted as it was.
	if err := os.Chmod(TokenPath(), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadToken(); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(TokenPath()); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode after load %v, want 0600", st.Mode().Perm())
	}
	// A file that is not a token is never overwritten.
	if err := os.WriteFile(TokenPath(), []byte("nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadToken(); err == nil {
		t.Fatal("a file holding no token was accepted")
	}
	if b, _ := os.ReadFile(TokenPath()); string(b) != "nope" {
		t.Fatal("a file that is not a token was overwritten")
	}
}

func TestCheckBind(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1:7077": true, "[::1]:7077": true, "localhost:7077": true, "127.0.0.2:1": true,
		"0.0.0.0:7077": false, ":7077": false, "192.168.1.5:7077": false, "[::]:7077": false,
	} {
		got, err := CheckBind(addr)
		if err != nil || got != want {
			t.Errorf("CheckBind(%q) = %v, %v; want %v", addr, got, err, want)
		}
	}
	if _, err := CheckBind("nonsense"); err == nil {
		t.Error("an address with no port was accepted")
	}
}

func TestNormalizeOrigin(t *testing.T) {
	for in, want := range map[string]string{
		"http://localhost:3000":        "http://localhost:3000",
		"HTTPS://App.Example.com":      "https://app.example.com",
		"https://app.example.com:443/": "https://app.example.com",
		"http://a.b:80":                "http://a.b",
		"app://main":                   "app://main",
	} {
		got, err := NormalizeOrigin(in)
		if err != nil || got != want {
			t.Errorf("NormalizeOrigin(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"*", "https://*.example.com", "null", "example.com", "https://a.b/path", "https://a.b?x=1", ""} {
		if _, err := NormalizeOrigin(bad); err == nil {
			t.Errorf("NormalizeOrigin(%q) was accepted", bad)
		}
	}
}

func TestAuth(t *testing.T) {
	e := newEnv(t, envOpts{})
	for _, r := range []struct{ method, path string }{
		{"GET", "/v1/tools"}, {"GET", "/v1/desks"}, {"POST", "/v1/call/hosts"}, {"POST", "/v1/embed"},
		{"GET", "/v1/desks/local/desktop"}, {"GET", "/v1/desks/local/desktop/screenshot"}, {"POST", "/v1/desks/local/desktop/pause"},
	} {
		if res := e.do(r.method, r.path, "", nil); res.StatusCode != 401 {
			t.Errorf("%s %s without a token: %d, want 401", r.method, r.path, res.StatusCode)
		}
		if res := e.do(r.method, r.path, "wrong", nil); res.StatusCode != 401 {
			t.Errorf("%s %s with a wrong token: %d, want 401", r.method, r.path, res.StatusCode)
		}
		if res := e.do(r.method, r.path, e.token[:len(e.token)-1], nil); res.StatusCode != 401 {
			t.Errorf("%s %s with a truncated token: %d, want 401", r.method, r.path, res.StatusCode)
		}
	}
	if res := e.do("GET", "/v1/tools", e.token, nil); res.StatusCode != 200 {
		t.Errorf("master token on /v1/tools: %d", res.StatusCode)
	}
	// The master token is refused in a URL, even where an embed token works there.
	res := e.do("GET", "/v1/desks/local/desktop/stream?t="+e.token, "", nil)
	if res.StatusCode != 401 {
		t.Errorf("master token in ?t=: %d, want 401", res.StatusCode)
	}
	if b, _ := io.ReadAll(res.Body); !strings.Contains(string(b), "never accepted in a URL") {
		t.Errorf("the refusal did not say why: %s", b)
	}
	res = e.do("GET", "/embed/desk?desk=local/desktop&t="+e.token, "", nil)
	if res.StatusCode != 401 {
		t.Errorf("master token on the player page: %d, want 401", res.StatusCode)
	}
	// The component itself is public.
	if res := e.do("GET", "/embed/phaethon-desk.js", "", nil); res.StatusCode != 200 {
		t.Errorf("component without a token: %d", res.StatusCode)
	}
}

func TestHostHeader(t *testing.T) {
	e := newEnv(t, envOpts{})
	port := e.host()[strings.LastIndex(e.host(), ":"):]
	for _, host := range []string{"127.0.0.1" + port, "localhost" + port, "[::1]" + port, "LOCALHOST" + port} {
		if res := e.do("GET", "/v1/tools", e.token, nil, "Host", host); res.StatusCode != 200 {
			t.Errorf("Host %s: %d, want 200", host, res.StatusCode)
		}
	}
	for _, host := range []string{"evil.example" + port, "evil.example", "127.0.0.1:1", "localhost", "192.168.1.5" + port, "evil.example:80"} {
		res := e.do("GET", "/v1/tools", e.token, nil, "Host", host)
		if res.StatusCode != 403 {
			t.Errorf("Host %s: %d, want 403 (DNS rebinding)", host, res.StatusCode)
		}
	}
	// Even the public component is behind it: a rebound page gets nothing.
	if res := e.do("GET", "/embed/phaethon-desk.js", "", nil, "Host", "evil.example"+port); res.StatusCode != 403 {
		t.Errorf("component to a rebound host: %d, want 403", res.StatusCode)
	}
}

func TestHostHeaderUnsafeBind(t *testing.T) {
	s, err := New(Config{Addr: "0.0.0.0:7077", UnsafeBind: true, Token: "t", Registry: newEnv(t, envOpts{}).srv.reg})
	if err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]bool{
		"192.168.1.5:7077": true, "127.0.0.1:7077": true, "localhost:7077": true,
		"evil.example:7077": false, "192.168.1.5:9999": false,
	} {
		if got := s.hostAllowed(host); got != want {
			t.Errorf("unsafe bind, Host %s: %v, want %v", host, got, want)
		}
	}
	safe, _ := New(Config{Addr: "0.0.0.0:7077", Token: "t", Registry: s.reg})
	if safe.hostAllowed("192.168.1.5:7077") {
		t.Error("without --unsafe-bind an arbitrary address was believed as a Host")
	}
}

func TestOriginAndCORS(t *testing.T) {
	e := newEnv(t, envOpts{origins: []string{"http://localhost:3000", "https://app.example.com:443"}})
	self := e.base

	cases := []struct {
		origin  string
		allowed bool
	}{
		{"http://localhost:3000", true},
		{"https://app.example.com", true}, // the port written out and the port a browser sends are one
		{self, true},                      // the gateway's own pages
		{"http://localhost:3001", false},  // port is part of the origin
		{"https://localhost:3000", false}, // so is the scheme
		{"http://evil.example", false},
		{"null", false},
	}
	for _, c := range cases {
		res := e.do("GET", "/v1/tools", e.token, nil, "Origin", c.origin)
		got := res.Header.Get("Access-Control-Allow-Origin")
		switch {
		case c.allowed && (res.StatusCode != 200 || got != c.origin):
			t.Errorf("origin %s: status %d, ACAO %q; want 200 and the origin echoed", c.origin, res.StatusCode, got)
		case !c.allowed && (res.StatusCode != 403 || got != ""):
			t.Errorf("origin %s: status %d, ACAO %q; want 403 and no CORS headers", c.origin, res.StatusCode, got)
		}
	}
	// No Origin at all is a program, not a page; the token is what guards it.
	res := e.do("GET", "/v1/tools", e.token, nil)
	if res.StatusCode != 200 || res.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("no origin: %d, ACAO %q", res.StatusCode, res.Header.Get("Access-Control-Allow-Origin"))
	}

	// Preflight, answered without credentials, for an allowed origin only.
	res = e.do("OPTIONS", "/v1/call/hosts", "", nil,
		"Origin", "http://localhost:3000", "Access-Control-Request-Method", "POST", "Access-Control-Request-Headers", "authorization, content-type")
	if res.StatusCode != 204 {
		t.Fatalf("preflight: %d, want 204", res.StatusCode)
	}
	h := res.Header
	if h.Get("Access-Control-Allow-Origin") != "http://localhost:3000" || !strings.Contains(h.Get("Access-Control-Allow-Headers"), "Authorization") ||
		!strings.Contains(h.Get("Access-Control-Allow-Methods"), "POST") || h.Get("Vary") != "Origin" {
		t.Errorf("preflight headers wrong: %v", h)
	}
	res = e.do("OPTIONS", "/v1/call/hosts", "", nil, "Origin", "http://evil.example", "Access-Control-Request-Method", "POST")
	if res.StatusCode != 403 || res.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("preflight from a stranger: %d, ACAO %q", res.StatusCode, res.Header.Get("Access-Control-Allow-Origin"))
	}
	// The component loads cross-origin as a module only for allowed pages.
	res = e.do("GET", "/embed/phaethon-desk.js", "", nil, "Origin", "http://localhost:3000")
	if res.Header.Get("Access-Control-Allow-Origin") != "http://localhost:3000" {
		t.Error("the component was not readable by an allowed origin")
	}
	res = e.do("GET", "/embed/phaethon-desk.js", "", nil, "Origin", "http://evil.example")
	if res.StatusCode != 403 {
		t.Errorf("the component to a stranger's module import: %d, want 403", res.StatusCode)
	}
}

func TestWebSocketOrigin(t *testing.T) {
	e := newEnv(t, envOpts{origins: []string{"http://localhost:3000"}})
	tok := e.mint("local/desktop", true, 0).Token
	path := "/v1/desks/local/desktop/stream?t=" + tok
	if st, err := e.dialErr(path, http.Header{"Origin": {"http://evil.example"}}); st != 403 {
		t.Errorf("websocket from a stranger's page: %d (%v), want 403", st, err)
	}
	if st, err := e.dialErr(path, http.Header{"Origin": {"http://localhost:3000"}}); st != 101 {
		t.Errorf("websocket from an allowed page: %d (%v), want 101", st, err)
	}
	if st, err := e.dialErr(path, http.Header{"Origin": {e.base}}); st != 101 {
		t.Errorf("websocket from the gateway's own page: %d (%v), want 101", st, err)
	}
	if st, err := e.dialErr(path, nil); st != 101 {
		t.Errorf("websocket from a program: %d (%v), want 101", st, err)
	}
}

func TestEmbedScoping(t *testing.T) {
	e := newEnv(t, envOpts{hollow: true})
	m := e.mint("local/desktop", false, 0)
	if !strings.HasPrefix(m.Token, "bbe_") || m.TTL != 900 {
		t.Errorf("minted %+v: want a bbe_ token and the default 900 s", m)
	}
	if exp, err := time.Parse(time.RFC3339, m.Expires); err != nil || time.Until(exp) < 14*time.Minute || time.Until(exp) > 16*time.Minute {
		t.Errorf("expires %q is not about 15 minutes away", m.Expires)
	}
	if !strings.HasPrefix(m.URL, e.base+"/embed/desk?") || !strings.Contains(m.URL, "t="+m.Token) || !strings.Contains(m.URL, "desk=local%2Fdesktop") {
		t.Errorf("url %q is not the player for the desk", m.URL)
	}

	// The token is for the local desk: nothing else.
	for _, r := range []struct{ method, path string }{
		{"GET", "/v1/tools"}, {"GET", "/v1/desks"}, {"POST", "/v1/call/hosts"}, {"POST", "/v1/embed"},
		{"GET", "/v1/desks/local/desktop"}, {"GET", "/v1/desks/local/desktop/screenshot"},
	} {
		res := e.do(r.method, r.path, m.Token, nil)
		if res.StatusCode != 403 {
			t.Errorf("embed token on %s %s: %d, want 403", r.method, r.path, res.StatusCode)
		}
	}
	// ...nor another desk's stream or pause, by header or by ?t=.
	for _, path := range []string{"/v1/desks/tenet/d1/stream", "/v1/desks/tenet/d1/stream?t=" + m.Token} {
		auth := ""
		if !strings.Contains(path, "?t=") {
			auth = m.Token
		}
		if res := e.do("GET", path, auth, nil); res.StatusCode != 403 {
			t.Errorf("embed token for the local desk on %s: %d, want 403", path, res.StatusCode)
		}
	}
	if res := e.do("POST", "/v1/desks/tenet/d1/pause", m.Token, map[string]bool{"paused": true}); res.StatusCode != 403 {
		t.Errorf("pause on another desk: %d, want 403", res.StatusCode)
	}
	if e.hollow.pauseLog() != nil {
		t.Error("the other desk was paused")
	}

	// Its own desk: the stream (checked by a plain GET, which says 426 when all is well), pause, and the player.
	if res := e.do("GET", "/v1/desks/local/desktop/stream?t="+m.Token, "", nil); res.StatusCode != 426 {
		t.Errorf("its own stream by ?t=: %d, want 426 (upgrade required)", res.StatusCode)
	}
	if res := e.do("GET", "/v1/desks/local/desktop/stream", m.Token, nil); res.StatusCode != 426 {
		t.Errorf("its own stream by header: %d, want 426", res.StatusCode)
	}
	if res := e.do("POST", "/v1/desks/local/desktop/pause", m.Token, map[string]bool{"paused": true}); res.StatusCode != 200 {
		t.Errorf("its own pause: %d, want 200", res.StatusCode)
	}
	if res := e.do("POST", "/v1/desks/local/desktop/pause", m.Token, map[string]bool{"paused": false}); res.StatusCode != 200 {
		t.Errorf("its own unpause: %d, want 200", res.StatusCode)
	}
	res := e.do("GET", "/embed/desk?desk=local/desktop&t="+m.Token, "", nil)
	if res.StatusCode != 200 {
		t.Fatalf("player: %d", res.StatusCode)
	}
	if res := e.do("GET", "/embed/desk?desk=tenet/d1&t="+m.Token, "", nil); res.StatusCode != 403 {
		t.Errorf("player for another desk with this token: %d, want 403", res.StatusCode)
	}
	if res := e.do("GET", "/embed/desk?desk=local/desktop&t=bbe_nope", "", nil); res.StatusCode != 401 {
		t.Errorf("player with a made-up token: %d, want 401", res.StatusCode)
	}
	if res := e.do("GET", "/embed/desk?desk=local/desktop", "", nil); res.StatusCode != 401 {
		t.Errorf("player with no token: %d, want 401", res.StatusCode)
	}

	// A view-only token cannot pause, and its stream carries no input (see the stream tests).
	vo := e.mint("tenet/d1", true, 0)
	if res := e.do("POST", "/v1/desks/tenet/d1/pause", vo.Token, map[string]bool{"paused": true}); res.StatusCode != 403 {
		t.Errorf("view-only token paused a desk: %d, want 403", res.StatusCode)
	}
	if e.hollow.pauseLog() != nil {
		t.Error("a view-only token paused a desk")
	}

	// A token for a desk that does not exist is not made.
	if res := e.do("POST", "/v1/embed", e.token, map[string]string{"desk": "tenet/nope"}); res.StatusCode != 404 {
		t.Errorf("minting for a missing desk: %d, want 404", res.StatusCode)
	}
	if res := e.do("POST", "/v1/embed", e.token, map[string]string{"desk": "nohost/x"}); res.StatusCode != 404 {
		t.Errorf("minting for an unknown host: %d, want 404", res.StatusCode)
	}
	// A name is resolved to the handle the token is scoped by.
	if m := e.mint("one", false, 0); m.Desk != "tenet/d1" {
		t.Errorf("a desk given by name was scoped as %q", m.Desk)
	}
	if m := e.mint("local", false, 0); m.Desk != "local/desktop" {
		t.Errorf("\"local\" was scoped as %q", m.Desk)
	}
	// ttl is clamped, and must be positive.
	if m := e.mint("local/desktop", false, 10*24*3600); m.TTL != 43200 {
		t.Errorf("a ten day ttl was given as %d s, want 43200", m.TTL)
	}
	if res := e.do("POST", "/v1/embed", e.token, map[string]any{"desk": "local/desktop", "ttl_s": 0}); res.StatusCode != 400 {
		t.Errorf("ttl_s 0: %d, want 400", res.StatusCode)
	}
}

func TestEmbedExpiry(t *testing.T) {
	e := newEnv(t, envOpts{})
	m := e.mint("local/desktop", false, 1)
	path := "/v1/desks/local/desktop/stream?t=" + m.Token
	if res := e.do("GET", path, "", nil); res.StatusCode != 426 {
		t.Fatalf("fresh token: %d, want 426", res.StatusCode)
	}
	// Not one-shot: the same token works again, for a page that reloads.
	if res := e.do("GET", "/embed/desk?desk=local/desktop&t="+m.Token, "", nil); res.StatusCode != 200 {
		t.Fatalf("player: %d", res.StatusCode)
	}
	if res := e.do("GET", "/embed/desk?desk=local/desktop&t="+m.Token, "", nil); res.StatusCode != 200 {
		t.Fatalf("player on a reload: %d", res.StatusCode)
	}
	time.Sleep(1100 * time.Millisecond)
	for _, p := range []string{path, "/embed/desk?desk=local/desktop&t=" + m.Token} {
		if res := e.do("GET", p, "", nil); res.StatusCode != 401 {
			t.Errorf("expired token on %s: %d, want 401", p, res.StatusCode)
		}
	}
	if st, _ := e.dialErr(path, nil); st != 401 {
		t.Errorf("websocket with an expired token: %d, want 401", st)
	}
}

func TestPlayerPage(t *testing.T) {
	e := newEnv(t, envOpts{origins: []string{"http://localhost:3000", "https://app.example.com"}})
	m := e.mint("local/desktop", false, 0)
	res := e.do("GET", "/embed/desk?desk=local/desktop&t="+m.Token, "", nil)
	csp := res.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "frame-ancestors 'self' http://localhost:3000 https://app.example.com") {
		t.Errorf("frame-ancestors is not self plus the allowed origins: %s", csp)
	}
	if !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe-eval") || !strings.Contains(csp, "connect-src 'self' ws://"+e.host()) {
		t.Errorf("csp is not the strict one: %s", csp)
	}
	if res.Header.Get("X-Frame-Options") != "" {
		t.Errorf("X-Frame-Options would forbid the embedding CSP allows: %q", res.Header.Get("X-Frame-Options"))
	}
	if res.Header.Get("Referrer-Policy") != "no-referrer" || !strings.Contains(res.Header.Get("Content-Type"), "text/html") {
		t.Errorf("headers: %v", res.Header)
	}
	body, _ := io.ReadAll(res.Body)
	if !strings.Contains(string(body), `src="phaethon-desk.js"`) || strings.Contains(string(body), m.Token) {
		t.Errorf("the page should load the component and hold no token: %s", body)
	}
	// Relative, so the page works behind an app's proxy path as well as here.
	if strings.Contains(string(body), `"/embed/`) {
		t.Errorf("the page loads its files from the origin's root, which a proxy path breaks: %s", body)
	}
	// With nobody named, only the gateway's own pages may frame it.
	plain := newEnv(t, envOpts{})
	m2 := plain.mint("local/desktop", false, 0)
	res = plain.do("GET", "/embed/desk?desk=local/desktop&t="+m2.Token, "", nil)
	if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'self';") {
		t.Errorf("frame-ancestors with no origins: %s", csp)
	}
	// The assets the page loads work with nothing but the page's own origin.
	for _, p := range []string{"/embed/phaethon-desk.js", "/embed/player.js", "/embed/player.css"} {
		if res := e.do("GET", p, "", nil); res.StatusCode != 200 {
			t.Errorf("%s: %d", p, res.StatusCode)
		}
	}
}

func TestComponentCaching(t *testing.T) {
	e := newEnv(t, envOpts{})
	res := e.do("GET", "/embed/phaethon-desk.js", "", nil)
	if res.Header.Get("Cache-Control") != "no-cache" || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/javascript") {
		t.Errorf("headers: %v", res.Header)
	}
	tag := res.Header.Get("ETag")
	body, _ := io.ReadAll(res.Body)
	if tag == "" || !strings.Contains(string(body), "customElements.define('phaethon-desk'") {
		t.Fatalf("no etag, or not the component (%d bytes)", len(body))
	}
	res = e.do("GET", "/embed/phaethon-desk.js", "", nil, "If-None-Match", tag)
	if res.StatusCode != 304 {
		t.Errorf("revalidation: %d, want 304", res.StatusCode)
	}
}

func TestToolsAndCall(t *testing.T) {
	e := newEnv(t, envOpts{hollow: true})
	res := e.do("GET", "/v1/tools", e.token, nil)
	var list []tools.Tool
	readJSON(t, res, &list)
	if len(list) == 0 || list[0].Name != "hosts" {
		t.Fatalf("tool list %+v", list)
	}
	names := map[string]bool{}
	for _, tl := range list {
		names[tl.Name] = true
	}
	for _, want := range []string{"desk_new", "computer", "shell", "desk_list"} {
		if !names[want] {
			t.Errorf("tool %s missing from the list", want)
		}
	}

	// A real round trip: the tools session talks to the fake hollow host.
	res = e.do("POST", "/v1/call/desk_list", e.token, "")
	var out tools.Result
	readJSON(t, res, &out)
	if res.StatusCode != 200 || out.IsError || len(out.Content) == 0 || !strings.Contains(out.Content[0].Text, "tenet/d1") {
		t.Errorf("desk_list: %d %+v", res.StatusCode, out)
	}
	if res.Header.Get("X-Bangboo-Session") != "default" {
		t.Errorf("session header %q", res.Header.Get("X-Bangboo-Session"))
	}
	if res := e.do("POST", "/v1/call/no_such_tool", e.token, "{}"); res.StatusCode != 404 {
		t.Errorf("unknown tool: %d, want 404", res.StatusCode)
	}
	if res := e.do("POST", "/v1/call/desk_list", e.token, "{not json"); res.StatusCode != 400 {
		t.Errorf("bad JSON: %d, want 400", res.StatusCode)
	}
	// A tool's own error is a result, as over MCP.
	res = e.do("POST", "/v1/call/desk_use", e.token, map[string]string{"desk": "nothere"})
	readJSON(t, res, &out)
	if res.StatusCode != 200 || !out.IsError {
		t.Errorf("a tool error: %d %+v", res.StatusCode, out)
	}
	// The user's own desktop, asked for by an agent, is behind the share: nothing
	// was shared here, so it is refused (or, where no display is written, unavailable).
	res = e.do("POST", "/v1/call/computer", e.token, map[string]string{"action": "screenshot", "desk": "local/desktop"})
	readJSON(t, res, &out)
	if !out.IsError {
		t.Errorf("an agent reached the local desk with no share: %+v", out)
	}
	if e.disp.has("moveto") || e.disp.has("button") {
		t.Error("the local desk was driven")
	}
}

type fakeCaller struct {
	id int
}

func (f *fakeCaller) Call(_ context.Context, name string, args json.RawMessage) tools.Result {
	return tools.Result{Content: []tools.Content{{Type: "text", Text: name + " " + string(args) + " on session #" + string(rune('0'+f.id))}}}
}

func TestCallSessions(t *testing.T) {
	var mu sync.Mutex
	made := 0
	e := newEnv(t, envOpts{newSession: func() Caller {
		mu.Lock()
		defer mu.Unlock()
		made++
		return &fakeCaller{id: made}
	}})
	call := func(session string) string {
		var hdr []string
		if session != "" {
			hdr = []string{"X-Bangboo-Session", session}
		}
		res := e.do("POST", "/v1/call/hosts", e.token, `{"a":1}`, hdr...)
		var out tools.Result
		readJSON(t, res, &out)
		return out.Content[0].Text
	}
	a1, b1, a2, d1, d2 := call("app-a"), call("app-b"), call("app-a"), call(""), call("")
	if a1 != a2 || b1 == a1 || d1 != d2 || d1 == a1 || d1 == b1 {
		t.Errorf("sessions are not one per header: a=%q a'=%q b=%q default=%q default'=%q", a1, a2, b1, d1, d2)
	}
	if !strings.HasPrefix(a1, `hosts {"a":1} on session #`) {
		t.Errorf("args were not passed on: %q", a1)
	}
	if made != 3 {
		t.Errorf("%d sessions made for 3 names", made)
	}
	if res := e.do("POST", "/v1/call/hosts", e.token, "{}", "X-Bangboo-Session", strings.Repeat("x", 200)); res.StatusCode != 400 {
		t.Errorf("an absurd session name: %d, want 400", res.StatusCode)
	}
	// Nothing about a session is kept on disk: the CLI remembers its current desk
	// between calls, and a gateway must not.
	if _, err := os.Stat(filepath.Join(os.Getenv("BANGBOO_HOME"), "current")); err == nil {
		t.Error("a current desk was persisted")
	}
}

func TestDeskList(t *testing.T) {
	e := newEnv(t, envOpts{hollow: true})
	res := e.do("GET", "/v1/desks", e.token, nil)
	var out struct {
		Desks  []DeskRow         `json:"desks"`
		Errors map[string]string `json:"errors"`
	}
	readJSON(t, res, &out)
	if len(out.Desks) != 2 {
		t.Fatalf("desks: %+v", out)
	}
	loc, vm := out.Desks[0], out.Desks[1]
	if loc.Handle != "local/desktop" || !loc.Available || loc.Width != 64 || loc.Height != 40 || loc.State != "ready" {
		t.Errorf("local row: %+v", loc)
	}
	if vm.Handle != "tenet/d1" || vm.Name != "one" || vm.OS != "linux" || vm.State != "ready" || vm.Width != 640 || vm.Height != 400 || vm.Paused || !vm.Available {
		t.Errorf("vm row: %+v", vm)
	}
	e.hollow.setPaused(true)
	res = e.do("GET", "/v1/desks/tenet/d1", e.token, nil)
	var row DeskRow
	readJSON(t, res, &row)
	if !row.Paused || row.Handle != "tenet/d1" {
		t.Errorf("desk info: %+v", row)
	}

	// The local desk is listed even where it cannot be opened, and says why.
	n := newEnv(t, envOpts{noLocal: true})
	res = n.do("GET", "/v1/desks", n.token, nil)
	readJSON(t, res, &out)
	if len(out.Desks) != 1 || out.Desks[0].Available || out.Desks[0].State != "unavailable" || !strings.Contains(out.Desks[0].Error, "no display here") {
		t.Errorf("unavailable local row: %+v", out.Desks)
	}
	if res := n.do("GET", "/v1/desks/local/desktop/stream", n.token, nil); res.StatusCode != 503 {
		t.Errorf("streaming an unavailable desk: %d, want 503", res.StatusCode)
	}
}

func TestHandles(t *testing.T) {
	e := newEnv(t, envOpts{hollow: true})
	for path, want := range map[string]int{
		"/v1/desks/tenet":                 404, // not a handle
		"/v1/desks/tenet/d1/extra/stream": 404, // more than host/id
		"/v1/desks/local/other":           404, // the only local desk is local/desktop
		"/v1/desks/nohost/x/stream":       404, // an unknown host, once the token is fine
	} {
		if res := e.do("GET", path, e.token, nil); res.StatusCode != want {
			t.Errorf("GET %s: %d, want %d", path, res.StatusCode, want)
		}
	}
	// Unauthenticated callers learn nothing about which handles exist.
	if res := e.do("GET", "/v1/desks/tenet", "", nil); res.StatusCode != 401 {
		t.Errorf("a bad handle without a token: %d, want 401", res.StatusCode)
	}
}

func TestScreenshot(t *testing.T) {
	e := newEnv(t, envOpts{})
	res := e.do("GET", "/v1/desks/local/desktop/screenshot", e.token, nil)
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/png" || len(body) < 8 || string(body[1:4]) != "PNG" {
		t.Errorf("png screenshot: %d %s (%d bytes)", res.StatusCode, res.Header.Get("Content-Type"), len(body))
	}
	res = e.do("GET", "/v1/desks/local/desktop/screenshot?format=jpeg&quality=50&max_w=32", e.token, nil)
	body, _ = io.ReadAll(res.Body)
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/jpeg" || len(body) < 2 || body[0] != 0xff || body[1] != 0xd8 {
		t.Errorf("jpeg screenshot: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	if res := e.do("GET", "/v1/desks/local/desktop/screenshot?format=gif", e.token, nil); res.StatusCode != 400 {
		t.Errorf("gif: %d, want 400", res.StatusCode)
	}
}

func TestPauseEndpoint(t *testing.T) {
	e := newEnv(t, envOpts{hollow: true})
	res := e.do("POST", "/v1/desks/tenet/d1/pause", e.token, map[string]bool{"paused": true})
	var row DeskRow
	readJSON(t, res, &row)
	if res.StatusCode != 200 || !row.Paused {
		t.Errorf("pause: %d %+v", res.StatusCode, row)
	}
	res = e.do("POST", "/v1/desks/tenet/d1/pause", e.token, map[string]bool{"paused": false})
	readJSON(t, res, &row)
	if row.Paused {
		t.Errorf("unpause: %+v", row)
	}
	if got := e.hollow.pauseLog(); len(got) != 2 || !got[0] || got[1] {
		t.Errorf("host saw %v", got)
	}
	if res := e.do("POST", "/v1/desks/tenet/d1/pause", e.token, "{}"); res.StatusCode != 400 {
		t.Errorf("a body with no paused: %d, want 400", res.StatusCode)
	}
	// The local desk: a hold is what local.Claim records.
	res = e.do("POST", "/v1/desks/local/desktop/pause", e.token, map[string]bool{"paused": true})
	readJSON(t, res, &row)
	if !row.Paused {
		t.Errorf("local pause: %+v", row)
	}
	res = e.do("POST", "/v1/desks/local/desktop/pause", e.token, map[string]bool{"paused": false})
	readJSON(t, res, &row)
	if row.Paused {
		t.Errorf("local unpause: %+v", row)
	}
}
