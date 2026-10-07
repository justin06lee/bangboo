package gateway

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/justin06lee/bangboo/desk"
	"github.com/justin06lee/bangboo/hosts"
	"github.com/justin06lee/bangboo/local"
	"github.com/justin06lee/bangboo/tools"
	"github.com/justin06lee/hollow/api"
	"github.com/justin06lee/hollow/client"
)

const serveToken = "0123456789abcdef0123456789abcdef-desktop"

// served is a desktop served to other machines, on a fake display.
type served struct {
	t    *testing.T
	disp *fakeDisplay
	host *Host
	srv  *httptest.Server
}

func newServed(t *testing.T, cfg HostConfig) *served {
	t.Helper()
	if os.Getenv("BANGBOO_HOME") == "" || !strings.HasPrefix(os.Getenv("BANGBOO_HOME"), os.TempDir()) {
		t.Setenv("BANGBOO_HOME", t.TempDir())
	}
	s := &served{t: t, disp: newFakeDisplay(64, 40)}
	if cfg.Token == "" && cfg.Trust == nil {
		cfg.Token = serveToken
	}
	if cfg.Name == "" {
		cfg.Name = "studio"
	}
	cfg.OpenLocal = func(r local.Role) (*local.Desk, error) { return local.With(s.disp, r), nil }
	var err error
	if s.host, err = NewHost(cfg); err != nil {
		t.Fatal(err)
	}
	s.srv = httptest.NewServer(s.host)
	t.Cleanup(s.srv.Close)
	return s
}

func (s *served) client() *client.Client {
	c := client.New(s.srv.URL, serveToken)
	c.Name = "studio"
	return c
}

// agentClient is a client whose every request says it is for an agent, as
// the tools' requests do.
func agentCtx() context.Context { return desk.AsAgent(context.Background()) }

func (s *served) agentClient() *client.Client {
	reg, err := hosts.Open("")
	if err != nil {
		s.t.Fatal(err)
	}
	if err := reg.Put(hosts.Host{Name: "studio", URLs: []string{s.srv.URL}, Token: serveToken, Temporary: true}); err != nil {
		s.t.Fatal(err)
	}
	c, err := reg.Client("studio")
	if err != nil {
		s.t.Fatal(err)
	}
	return c
}

func status(err error) int {
	var ce *client.Error
	if errors.As(err, &ce) {
		return ce.Status
	}
	return 0
}

func TestHostAnswersAsHollow(t *testing.T) {
	s := newServed(t, HostConfig{Version: "v9"})
	c := s.client()
	ctx := context.Background()

	h, err := client.Hello(ctx, s.srv.URL)
	if err != nil || h.Name != "studio" || !strings.Contains(h.Hollow, "v9") {
		t.Fatalf("hello: %+v %v", h, err)
	}
	st, err := c.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Backend != desk.DesktopBackend || st.Ready || st.Desks != 1 || len(st.Images) != 0 || st.Problem == "" {
		t.Errorf("status: %+v", st)
	}
	ds, err := c.Desks(ctx)
	if err != nil || len(ds) != 1 || ds[0].ID != local.ID || ds[0].State != api.DeskReady || ds[0].Width != 64 {
		t.Fatalf("desks: %+v %v", ds, err)
	}
	if _, err := c.Desk(ctx, "nope"); status(err) != http.StatusNotFound {
		t.Errorf("another desk: %v", err)
	}
	if _, err := c.Create(ctx, api.DeskSpec{OS: "linux"}); status(err) != http.StatusNotImplemented {
		t.Errorf("a VM on a desktop: %v", err)
	}

	sh, err := c.Shoot(ctx, local.ID, client.ShotOptions{Format: "jpeg", FitW: 32, FitH: 32})
	if err != nil {
		t.Fatal(err)
	}
	if sh.ScreenW != 64 || sh.ScreenH != 40 || sh.ImageW != 32 || sh.MIME != "image/jpeg" || len(sh.Data) == 0 {
		t.Errorf("shot: %dx%d of %dx%d, %s", sh.ImageW, sh.ImageH, sh.ScreenW, sh.ScreenH, sh.MIME)
	}
	x, y := 10, 12
	if err := c.Input(ctx, local.ID, api.Input{Action: api.InputClick, X: &x, Y: &y}); err != nil {
		t.Fatal(err)
	}
	if !s.disp.has("button 1 true") {
		t.Errorf("the click did not reach the display: %v", s.disp.log())
	}
	if err := c.SetClipboard(ctx, local.ID, "hello"); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Clipboard(ctx, local.ID); err != nil || got != "hello" {
		t.Errorf("clipboard: %q %v", got, err)
	}
	if _, err := c.Windows(ctx, local.ID); err != nil {
		t.Errorf("windows: %v", err)
	}
	if _, err := c.BrowserOpen(ctx, local.ID, api.BrowserOpen{URL: "https://example.com"}); status(err) != http.StatusNotImplemented {
		t.Errorf("the browser tools: %v", err)
	}

	// A person has the desktop's commands and files.
	res, err := c.Exec(ctx, local.ID, api.Exec{Cmd: "echo served", Shell: true})
	if err != nil || strings.TrimSpace(res.Stdout) != "served" {
		t.Errorf("exec: %+v %v", res, err)
	}
	path := filepath.Join(t.TempDir(), "note.txt")
	if err := c.PutFile(ctx, local.ID, path, strings.NewReader("on the desk")); err != nil {
		t.Fatal(err)
	}
	rc, err := c.GetFile(ctx, local.ID, path)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != "on the desk" {
		t.Errorf("file came back as %q", b)
	}

	// Pausing is a person's hold, as at a gateway.
	if d, err := c.Pause(ctx, local.ID, true); err != nil || !d.Paused || !local.PersonHasIt() {
		t.Errorf("pause: %+v %v", d, err)
	}
	if d, err := c.Pause(ctx, local.ID, false); err != nil || d.Paused || local.PersonHasIt() {
		t.Errorf("unpause: %+v %v", d, err)
	}
}

func TestHostDoor(t *testing.T) {
	s := newServed(t, HostConfig{})
	get := func(path, tok string, hdr ...string) int {
		req, _ := http.NewRequest("GET", s.srv.URL+path, nil)
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if got := get("/v1/hello", ""); got != 200 {
		t.Errorf("hello wants no token, got %d", got)
	}
	if got := get("/v1/desks", ""); got != 401 {
		t.Errorf("no token: %d", got)
	}
	if got := get("/v1/desks", "wrong-token-wrong-token-wrong-token"); got != 401 {
		t.Errorf("wrong token: %d", got)
	}
	if got := get("/v1/desks", serveToken); got != 200 {
		t.Errorf("the token: %d", got)
	}
	// A page is never answered, token or not.
	if got := get("/v1/desks", serveToken, "Origin", "https://evil.example"); got != 403 {
		t.Errorf("a page's request: %d", got)
	}
	if got := get("/v1/hello", "", "Origin", "https://evil.example"); got != 403 {
		t.Errorf("a page's hello: %d", got)
	}
}

func TestHostTrustedNetwork(t *testing.T) {
	trust, err := TrustNetworks("127.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}
	s := newServed(t, HostConfig{Trust: trust, Names: []string{"studio.makima"}})
	try := func(host string) int {
		req, _ := http.NewRequest("GET", s.srv.URL+"/v1/desks", nil)
		req.Host = host
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if got := try(strings.TrimPrefix(s.srv.URL, "http://")); got != 200 {
		t.Errorf("a trusted address, no token: %d", got)
	}
	if got := try("studio.makima:7078"); got != 200 {
		t.Errorf("a trusted name: %d", got)
	}
	// A page that pointed its own name here (DNS rebinding) is not trusted.
	if got := try("evil.example:7078"); got != 401 {
		t.Errorf("a rebound name: %d", got)
	}

	other, _ := TrustNetworks("10.77.0.0/16")
	s2 := newServed(t, HostConfig{Trust: other})
	res, err := http.Get(s2.srv.URL + "/v1/desks")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Errorf("an untrusted network with no token: %d", res.StatusCode)
	}
	if _, err := TrustNetworks("not-a-network"); err == nil {
		t.Error("a bad CIDR was taken")
	}
	if _, err := NewHost(HostConfig{}); err == nil {
		t.Error("a host with no way in was made")
	}
}

func TestHostAgentsGetWhatIsShared(t *testing.T) {
	s := newServed(t, HostConfig{})
	c := s.agentClient()
	ctx := agentCtx()
	x, y := 5, 5
	click := api.Input{Action: api.InputClick, X: &x, Y: &y}

	// Listing is open, so an agent can see the desktop is there and ask.
	if ds, err := c.Desks(ctx); err != nil || len(ds) != 1 {
		t.Fatalf("an agent's list: %+v %v", ds, err)
	}
	if err := c.Input(ctx, local.ID, click); status(err) != http.StatusForbidden {
		t.Fatalf("an agent before a share: %v", err)
	}
	if _, err := c.Shoot(ctx, local.ID, client.ShotOptions{}); status(err) != http.StatusForbidden {
		t.Errorf("an agent's screenshot before a share: %v", err)
	}
	if err := local.SaveShare(local.Share{Until: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := c.Input(ctx, local.ID, click); err != nil {
		t.Fatalf("an agent during a share: %v", err)
	}
	if _, err := c.Exec(ctx, local.ID, api.Exec{Cmd: "true"}); status(err) != http.StatusForbidden {
		t.Errorf("commands were not shared: %v", err)
	}
	if _, err := c.Pause(ctx, local.ID, true); status(err) != http.StatusForbidden {
		t.Errorf("an agent took the desk over: %v", err)
	}

	// A person using it: agents wait, as hollow says for a paused VM.
	if err := local.Claim(); err != nil {
		t.Fatal(err)
	}
	if err := c.Input(ctx, local.ID, click); status(err) != http.StatusLocked {
		t.Errorf("an agent while a person has it: %v", err)
	}
	// The person, through the same host, still can.
	if err := s.client().Input(context.Background(), local.ID, click); err != nil {
		t.Errorf("the person: %v", err)
	}
	_ = local.Release()

	// An agent closing the desktop ends the share.
	if err := c.Delete(ctx, local.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := local.LoadShare(); ok {
		t.Error("closing the desktop as an agent left it shared")
	}
}

func TestHostViewOnly(t *testing.T) {
	s := newServed(t, HostConfig{ViewOnly: true})
	c := s.client()
	ctx := context.Background()
	if _, err := c.Shoot(ctx, local.ID, client.ShotOptions{}); err != nil {
		t.Errorf("the screen: %v", err)
	}
	x, y := 1, 1
	if err := c.Input(ctx, local.ID, api.Input{Action: api.InputClick, X: &x, Y: &y}); status(err) != http.StatusForbidden {
		t.Errorf("input: %v", err)
	}
	if _, err := c.Exec(ctx, local.ID, api.Exec{Cmd: "true"}); status(err) != http.StatusForbidden {
		t.Errorf("exec: %v", err)
	}
	if _, err := c.Clipboard(ctx, local.ID); status(err) != http.StatusForbidden {
		t.Errorf("clipboard: %v", err)
	}
	if _, err := c.Pause(ctx, local.ID, true); status(err) != http.StatusForbidden {
		t.Errorf("take-over: %v", err)
	}
}

// The whole way: a gateway that has another machine's desktop as a host
// lists it, mints a token for it, streams it to a viewer, and passes the
// viewer's clicks through to that machine's display.
func TestGatewayShowsServedDesktop(t *testing.T) {
	t.Setenv("BANGBOO_HOME", t.TempDir())
	s := newServed(t, HostConfig{})
	e := newEnv(t, envOpts{hosts: []hosts.Host{{Name: "studio", URLs: []string{s.srv.URL}, Token: serveToken}}})

	res := e.do("GET", "/v1/desks", e.token, nil)
	var list struct {
		Desks []DeskRow `json:"desks"`
	}
	readJSON(t, res, &list)
	var found *DeskRow
	for i := range list.Desks {
		if list.Desks[i].Handle == "studio/desktop" {
			found = &list.Desks[i]
		}
	}
	if found == nil || !found.Available || found.Width != 64 {
		t.Fatalf("the served desktop in the gateway's list: %+v", list.Desks)
	}

	tok := e.mint("studio/desktop", false, 0).Token
	v := e.dial("/v1/desks/studio/desktop/stream?fps=30&t="+tok, nil)
	m, ok := v.next(5*time.Second, isType("hello"))
	if !ok {
		t.Fatal("no hello")
	}
	if h := m.json(); h["desk"] != "studio/desktop" || h["screen_w"] != 64.0 || h["input"] != true {
		t.Errorf("hello: %v", h)
	}
	if _, ok := v.next(5*time.Second, isFrame); !ok {
		t.Fatal("no frame")
	}
	if len(s.disp.log()) != 0 {
		t.Fatalf("watching changed the desktop: %v", s.disp.log())
	}

	// A click takes the desktop over there and lands on its display.
	v.send(map[string]any{"t": "down", "b": 1, "x": 10, "y": 12})
	if m, ok := v.next(5*time.Second, isType("takeover")); !ok || m.json()["held"] != true {
		t.Fatalf("no takeover: %v", m.json())
	}
	waitFor(t, "the press on the served desktop", func() bool { return s.disp.has("button 1 true") })
	if !local.PersonHasIt() {
		t.Error("the person's hold was not recorded on the served desktop")
	}
	// While held, the pointer follows.
	v.send(map[string]any{"t": "move", "x": 30, "y": 20})
	waitFor(t, "the move on the served desktop", func() bool { return s.disp.has("moveto 30,20") })
	v.send(map[string]any{"t": "up", "b": 1, "x": 30, "y": 20})
	waitFor(t, "the release", func() bool { return s.disp.has("button 1 false") })

	v.send(map[string]any{"t": "handback"})
	if m, ok := v.next(5*time.Second, isType("takeover")); !ok || m.json()["held"] != false {
		t.Fatalf("no handback: %v", m.json())
	}
	waitFor(t, "the hold to end", func() bool { return !local.PersonHasIt() })
}

// An agent on another machine uses the served desktop through the tools,
// and the desktop's own share is what lets it.
func TestToolsOnServedDesktop(t *testing.T) {
	t.Setenv("BANGBOO_HOME", t.TempDir())
	s := newServed(t, HostConfig{})
	reg, err := hosts.Open("")
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Put(hosts.Host{Name: "studio", URLs: []string{s.srv.URL}, Token: serveToken, Temporary: true}); err != nil {
		t.Fatal(err)
	}
	ss := tools.NewSession(reg, "")
	call := func(name, args string) tools.Result {
		return ss.Call(context.Background(), name, []byte(args))
	}
	textOf := func(r tools.Result) string {
		var b bytes.Buffer
		for _, c := range r.Content {
			b.WriteString(c.Text)
		}
		return b.String()
	}

	if r := call("desk_list", "{}"); r.IsError || !strings.Contains(textOf(r), "studio/desktop") {
		t.Fatalf("desk_list: %s", textOf(r))
	}
	r := call("computer", `{"desk":"studio/desktop","action":"screenshot"}`)
	if !r.IsError || !strings.Contains(textOf(r), "not shared") {
		t.Fatalf("a screenshot before a share should be refused: %v %s", r.IsError, textOf(r))
	}
	if err := local.SaveShare(local.Share{Until: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	r = call("computer", `{"desk":"studio/desktop","action":"left_click","x":7,"y":8}`)
	if r.IsError {
		t.Fatalf("a click during a share: %s", textOf(r))
	}
	waitFor(t, "the agent's click", func() bool { return s.disp.has("button 1 true") })
}
