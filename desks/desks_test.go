package desks_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/justin06lee/bangboo/desks"
	"github.com/justin06lee/hollow/api"
	"github.com/justin06lee/hollow/client"
)

// thisMachine is the name a hollow on this machine gives itself. The test
// hosts use it: a code naming another machine has its loopback addresses
// dropped, and loopback is where test servers listen.
func thisMachine(t *testing.T) string {
	t.Helper()
	name, err := os.Hostname()
	if err != nil {
		t.Skip("no hostname:", err)
	}
	if i := strings.IndexByte(name, '.'); i > 0 {
		name = name[:i]
	}
	return name
}

// hollow is a host that answers enough to be listed: who it is, how it is,
// and one desk. The tests file it under another name, "box".
func hollow(t *testing.T) *httptest.Server {
	t.Helper()
	self := thisMachine(t)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/hello", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(api.Hello{Hollow: "9.9.9", Name: self})
	})
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sesame" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		json.NewEncoder(w).Encode(api.Status{Version: "9.9.9", Name: self, Ready: true, CPUs: 8, MemMB: 16384, FreeMB: 8192, Desks: 1})
	})
	mux.HandleFunc("GET /v1/desks", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]api.Desk{{ID: "d1", Name: "research", OS: "linux", State: api.DeskReady, Width: 1280, Height: 800, MemMB: 768}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// code is a connect code for a test host, as the hollow itself would print
// it: under its own name, with every address it answers at.
func code(t *testing.T, urls ...string) string {
	t.Helper()
	return client.Connect{URLs: urls, Token: "sesame", Name: thisMachine(t)}.Encode()
}

// elsewhere points everything the bangboo command would read at a directory
// that is not the library's, and returns it: it has to stay empty.
func elsewhere(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("BANGBOO_HOME", dir)
	t.Setenv("BANGBOO_DESK", "ghost/d9")
	return dir
}

func text(res desks.Result) string {
	var b strings.Builder
	for _, c := range res.Content {
		if c.Type == "text" {
			b.WriteString(c.Text + "\n")
		}
	}
	return b.String()
}

func empty(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		t.Errorf("%s was written in the bangboo command's directory", e.Name())
	}
}

func TestHostsLiveInTheDirectoryGiven(t *testing.T) {
	other := elsewhere(t)
	srv := hollow(t)
	dir := filepath.Join(t.TempDir(), "not", "made", "yet")

	hosts, err := desks.OpenHosts(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := hosts.List(); len(got) != 0 {
		t.Fatalf("a registry with no file has hosts: %v", got)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("opening a registry made its directory: %v", err)
	}

	h, err := hosts.Add(code(t, srv.URL), "box")
	if err != nil {
		t.Fatal(err)
	}
	if h.Name != "box" || len(h.URLs) != 1 || h.URLs[0] != srv.URL || h.Token != "sesame" {
		t.Fatalf("added %+v", h)
	}
	st, err := os.Stat(filepath.Join(dir, "hosts.json"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("hosts.json is %v: it holds tokens, so 0600", st.Mode().Perm())
	}

	// Another program opening the same directory sees the same host.
	again, err := desks.OpenHosts(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := again.Get("box"); !ok || got.Token != "sesame" {
		t.Fatalf("reopened: %+v %v", got, ok)
	}
	if again.Dir() != dir {
		t.Errorf("Dir() = %q, want %q", again.Dir(), dir)
	}

	// Its code is one Add would take, with everything needed to reach it:
	// the hollow's own name, not the one it was filed under here.
	c, err := hosts.Code("box")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := client.ParseConnect(c)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Name != h.Hostname || parsed.Name == "box" || parsed.Token != "sesame" || len(parsed.Addresses()) != 1 || parsed.Addresses()[0] != srv.URL {
		t.Errorf("code round trip: %+v", parsed)
	}
	if _, err := hosts.Code("nobody"); err == nil {
		t.Error("a code for a host that is not there")
	}

	if at, err := hosts.Reach(context.Background(), "box"); err != nil || at != srv.URL {
		t.Errorf("Reach = %q, %v", at, err)
	}

	if err := hosts.Remove("box"); err != nil {
		t.Fatal(err)
	}
	if len(hosts.List()) != 0 {
		t.Error("the host is still there after Remove")
	}
	if err := hosts.Remove("box"); err == nil {
		t.Error("removing a host twice did not fail")
	}
	empty(t, other)
}

func TestSessionHasEveryToolAnAgentNeeds(t *testing.T) {
	hosts, err := desks.OpenHosts(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	list := desks.NewSession(hosts).Tools()
	byName := map[string]desks.Tool{}
	for _, tool := range list {
		if tool.Description == "" || tool.InputSchema["type"] != "object" {
			t.Errorf("%s: description %q, schema %v", tool.Name, tool.Description, tool.InputSchema)
		}
		byName[tool.Name] = tool
	}
	for _, name := range []string{
		"hosts", "desk_new", "desk_list", "desk_use", "desk_close", "desk_view", "secrets",
		"computer", "browser_open", "browser_read", "browser_click", "browser_type", "browser_eval",
		"shell", "file_read", "file_write", "file_upload", "file_download",
		"windows", "clipboard", "record_start", "record_stop",
	} {
		if _, ok := byName[name]; !ok {
			t.Errorf("no tool called %s", name)
		}
	}
	if byName["desk_close"].Annotations["destructiveHint"] != true || byName["desk_list"].Annotations["readOnlyHint"] != true {
		t.Error("the tools lost their annotations")
	}

	// A tool goes to a model as MCP lists it.
	raw, err := json.Marshal(byName["shell"])
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		InputSchema map[string]any `json:"inputSchema"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil || wire.Name != "shell" || wire.Description == "" || wire.InputSchema["properties"] == nil {
		t.Errorf("shell as JSON: %s (%v)", raw, err)
	}

	// The list is the caller's: changing it does not change the next one.
	list[0].Name = "mine"
	if desks.NewSession(hosts).Tools()[0].Name == "mine" {
		t.Error("one caller's list of tools is another's")
	}
	if !strings.Contains(desks.Instructions, "desk_new") {
		t.Error("Instructions say nothing of desk_new")
	}
}

func TestSessionStartsEmptyAndAnswersErrorsAsResults(t *testing.T) {
	other := elsewhere(t)
	hosts, err := desks.OpenHosts(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := desks.NewSession(hosts)
	ctx := context.Background()

	// BANGBOO_DESK is the command's, not the library's.
	if cur := s.Current(); cur != "" {
		t.Fatalf("a new session is already on %q", cur)
	}
	res := s.Call(ctx, "shell", json.RawMessage(`{"command":"true"}`))
	if !res.IsError || !strings.Contains(text(res), "no desk selected") {
		t.Errorf("shell with no desk: error=%v %q", res.IsError, text(res))
	}
	if res := s.Call(ctx, "no_such_tool", nil); !res.IsError || !strings.Contains(text(res), "no_such_tool") {
		t.Errorf("a tool that is not there: error=%v %q", res.IsError, text(res))
	}
	if res := s.Call(ctx, "desk_use", json.RawMessage(`{"desk":`)); !res.IsError {
		t.Errorf("arguments that do not parse: %q", text(res))
	}
	if res := s.Call(ctx, "hosts", nil); !res.IsError {
		t.Errorf("hosts with none registered: %q", text(res))
	}
	empty(t, other)
}

func TestSessionReachesItsHosts(t *testing.T) {
	other := elsewhere(t)
	srv := hollow(t)
	dir := t.TempDir()
	hosts, err := desks.OpenHosts(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hosts.Add(code(t, srv.URL), "box"); err != nil {
		t.Fatal(err)
	}
	s := desks.NewSession(hosts)
	ctx := context.Background()

	res := s.Call(ctx, "hosts", nil)
	if out := text(res); res.IsError || !strings.Contains(out, "box — hollow 9.9.9") || !strings.Contains(out, "1 desk(s)") {
		t.Errorf("hosts: error=%v %q", res.IsError, out)
	}
	res = s.Call(ctx, "desk_list", json.RawMessage(`{}`))
	if out := text(res); res.IsError || !strings.Contains(out, `box/d1 "research"`) {
		t.Errorf("desk_list: error=%v %q", res.IsError, out)
	}
	if s.Current() != "" {
		t.Errorf("listing desks chose one: %q", s.Current())
	}

	// Nothing but the registry is on disk: the current desk is in memory.
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != "hosts.json" {
		t.Errorf("the directory holds %v, want hosts.json alone", entries)
	}
	empty(t, other)
}

// A host filed under a name of the caller's own, with more than one address,
// is the same host: the tools reach it at the first address that answers.
func TestRenamedHostWithTwoAddressesAnswersTheTools(t *testing.T) {
	a, b := hollow(t), hollow(t)
	hosts, err := desks.OpenHosts(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h, err := hosts.Add(code(t, a.URL, b.URL), "box")
	if err != nil {
		t.Fatal(err)
	}
	if h.Name != "box" || h.Hostname != thisMachine(t) || len(h.URLs) != 2 {
		t.Fatalf("added %+v", h)
	}
	s := desks.NewSession(hosts)
	ctx := context.Background()
	res := s.Call(ctx, "hosts", nil)
	if out := text(res); res.IsError || strings.Contains(out, "unreachable") || !strings.Contains(out, "box — hollow 9.9.9 at "+a.URL) {
		t.Errorf("hosts: error=%v %q", res.IsError, out)
	}
	if out := text(s.Call(ctx, "desk_list", nil)); !strings.Contains(out, `box/d1 "research"`) {
		t.Errorf("desk_list: %q", out)
	}

	// With the first address gone, the second is the host.
	a.Close()
	if at, err := hosts.Reach(ctx, "box"); err != nil || at != b.URL {
		t.Errorf("Reach with the first address gone = %q, %v; want %s", at, err, b.URL)
	}
	b.Close()
	if at, err := hosts.Reach(ctx, "box"); err == nil {
		t.Errorf("Reach with nothing answering = %q", at)
	}
}

func TestDesktopIsSharedInTheDirectoryGiven(t *testing.T) {
	other := elsewhere(t)
	dir := t.TempDir()
	hosts, err := desks.OpenHosts(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := desks.NewSession(hosts)
	ctx := context.Background()

	if _, ok := hosts.DesktopShare(); ok {
		t.Fatal("the desktop is shared before anyone shared it")
	}
	if res := s.Call(ctx, "desk_list", nil); !res.IsError {
		t.Errorf("no hosts and nothing shared, yet desk_list answered: %q", text(res))
	}
	if err := hosts.ShareDesktop(desks.Share{Until: time.Now().Add(-time.Minute)}); err == nil {
		t.Error("a share that has already ended was taken")
	}

	until := time.Now().Add(time.Hour)
	if err := hosts.ShareDesktop(desks.Share{Until: until, Shell: true}); err != nil {
		t.Fatal(err)
	}
	if sh, ok := hosts.DesktopShare(); !ok || !sh.Shell || sh.Files {
		t.Errorf("shared %+v %v", sh, ok)
	}
	res := s.Call(ctx, "desk_list", nil)
	if out := text(res); res.IsError || !strings.Contains(out, "local/desktop") || !strings.Contains(out, "screen, commands") {
		t.Errorf("desk_list with the desktop shared: error=%v %q", res.IsError, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "local.json")); err != nil {
		t.Errorf("the share is not in the directory given: %v", err)
	}

	if err := hosts.UnshareDesktop(); err != nil {
		t.Fatal(err)
	}
	if _, ok := hosts.DesktopShare(); ok {
		t.Error("still shared after UnshareDesktop")
	}
	if err := hosts.UnshareDesktop(); err != nil {
		t.Errorf("taking back what is not shared: %v", err)
	}
	empty(t, other)
}

// A library says what it has to say in what it returns.
func TestNothingIsPrinted(t *testing.T) {
	srv := hollow(t)
	sink, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	var logged bytes.Buffer
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = sink, sink
	log.SetOutput(&logged)
	defer func() {
		os.Stdout, os.Stderr = stdout, stderr
		log.SetOutput(stderr)
	}()

	hosts, err := desks.OpenHosts(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := desks.NewSession(hosts)
	ctx := context.Background()
	s.Call(ctx, "hosts", nil)
	if _, err := hosts.Add(code(t, srv.URL), "box"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"hosts", "desk_list", "secrets", "no_such_tool"} {
		s.Call(ctx, name, nil)
	}
	s.Call(ctx, "desk_use", json.RawMessage(`{"desk":"nowhere/d0"}`))
	hosts.Remove("box")

	st, err := sink.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() != 0 || logged.Len() != 0 {
		b, _ := os.ReadFile(sink.Name())
		t.Errorf("printed %q, logged %q", b, logged.String())
	}
}
