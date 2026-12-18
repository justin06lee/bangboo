package hosts

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/justin06lee/hollow/api"
	"github.com/justin06lee/hollow/client"
)

// thisMachine is the name a hollow on this machine would give itself. The
// test hosts use it, because a code that names another machine has its
// loopback addresses dropped, and loopback is where test servers listen.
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

// hollow is a host that says who it is and how it is, to whoever has its
// token.
func hollow(t *testing.T, name string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/hello", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(api.Hello{Hollow: "9.9.9", Name: name})
	})
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sesame" {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(api.Error{Error: "bad token"})
			return
		}
		json.NewEncoder(w).Encode(api.Status{Version: "9.9.9", Name: name, Ready: true})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// dead is an address nothing answers at.
func dead(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	return url
}

func open(t *testing.T) *Registry {
	t.Helper()
	reg, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func connect(name, token string, urls ...string) string {
	return client.Connect{URLs: urls, Token: token, Name: name}.Encode()
}

// A host may be filed under any name. Its addresses are still checked
// against what the hollow calls itself, not against the name it was given:
// with two addresses the client asks each who it is.
func TestRenamedHostWithTwoAddressesIsReached(t *testing.T) {
	self := thisMachine(t)
	a, b := hollow(t, self), hollow(t, self)
	reg := open(t)

	h, err := reg.Add(connect(self, "sesame", a.URL, b.URL), "box")
	if err != nil {
		t.Fatal(err)
	}
	if h.Name != "box" || h.Hostname != self {
		t.Fatalf("added as %q, a hollow called %q; want box, %s", h.Name, h.Hostname, self)
	}
	ctx := context.Background()
	c, err := reg.Client("box")
	if err != nil {
		t.Fatal(err)
	}
	if st, err := c.Status(ctx); err != nil || st.Name != self {
		t.Fatalf("status of a renamed host: %+v, %v", st, err)
	}
	if at, err := reg.Reach(ctx, "box"); err != nil || at != a.URL {
		t.Errorf("Reach = %q, %v; want its first address %s", at, err, a.URL)
	}

	// It is remembered: a registry opened again reaches it too.
	again, err := Open(reg.Dir())
	if err != nil {
		t.Fatal(err)
	}
	if at, err := again.Reach(ctx, "box"); err != nil || at != a.URL {
		t.Errorf("reopened, Reach = %q, %v", at, err)
	}
}

// The check a new name must not break: an address where some other hollow
// answers is not this host's.
func TestAnotherHollowAtAnAddressIsNotTheHost(t *testing.T) {
	self := thisMachine(t)
	stranger, mine := hollow(t, "stranger"), hollow(t, self)
	reg := open(t)
	if _, err := reg.Add(connect(self, "sesame", stranger.URL, mine.URL), "box"); err != nil {
		t.Fatal(err)
	}
	if at, err := reg.Reach(context.Background(), "box"); err != nil || at != mine.URL {
		t.Errorf("Reach = %q, %v; want %s, past the stranger", at, err, mine.URL)
	}
}

func TestReachAsksTheHost(t *testing.T) {
	self := thisMachine(t)
	ctx := context.Background()

	// One address, and nothing there: it is not taken on trust.
	reg := open(t)
	gone := dead(t)
	if _, err := reg.Add(connect(self, "sesame", gone), "gone"); err != nil {
		t.Fatal(err)
	}
	if at, err := reg.Reach(ctx, "gone"); err == nil {
		t.Errorf("a host nothing answers for is reached at %q", at)
	}

	// One address that answers.
	up := hollow(t, self)
	if _, err := reg.Add(connect(self, "sesame", up.URL), "up"); err != nil {
		t.Fatal(err)
	}
	if at, err := reg.Reach(ctx, "up"); err != nil || at != up.URL {
		t.Errorf("Reach = %q, %v", at, err)
	}

	// It answers, but not to this token: reached is not the word for it.
	if _, err := reg.Add(connect(self, "wrong", up.URL), "locked"); err != nil {
		t.Fatal(err)
	}
	if at, err := reg.Reach(ctx, "locked"); err == nil || !client.IsStatus(err, http.StatusUnauthorized) {
		t.Errorf("a host that refuses the token: %q, %v", at, err)
	}

	// Two addresses, the first dead: the one that answers.
	if _, err := reg.Add(connect(self, "sesame", gone, up.URL), "half"); err != nil {
		t.Fatal(err)
	}
	if at, err := reg.Reach(ctx, "half"); err != nil || at != up.URL {
		t.Errorf("Reach = %q, %v; want %s", at, err, up.URL)
	}

	// An address that answered and then stopped is not remembered as up.
	flaky := hollow(t, self)
	if _, err := reg.Add(connect(self, "sesame", flaky.URL), "flaky"); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Reach(ctx, "flaky"); err != nil {
		t.Fatal(err)
	}
	flaky.Close()
	if at, err := reg.Reach(ctx, "flaky"); err == nil {
		t.Errorf("a host that went away is still reached at %q", at)
	}

	if _, err := reg.Reach(ctx, "nobody"); err == nil {
		t.Error("a host that is not in the registry was reached")
	}
}

// A host's code is the hollow's, not the registry's: added again under any
// name, here or elsewhere, it is the same host.
func TestCodeCarriesTheHollowsOwnName(t *testing.T) {
	self := thisMachine(t)
	a, b := hollow(t, self), hollow(t, self)
	reg := open(t)
	if _, err := reg.Add(connect(self, "sesame", a.URL, b.URL), "box"); err != nil {
		t.Fatal(err)
	}
	code, err := reg.Code("box")
	if err != nil {
		t.Fatal(err)
	}
	c, err := client.ParseConnect(code)
	if err != nil {
		t.Fatal(err)
	}
	if c.Name != self || c.Token != "sesame" || len(c.Addresses()) != 2 {
		t.Fatalf("code holds %+v", c)
	}

	other := open(t)
	h, err := other.Add(code, "")
	if err != nil {
		t.Fatal(err)
	}
	if h.Name != self || len(h.URLs) != 2 {
		t.Errorf("added from its code with no name: %+v", h)
	}
	if _, err := other.Add(code, "desk-host"); err != nil {
		t.Fatal(err)
	}
	if at, err := other.Reach(context.Background(), "desk-host"); err != nil || at != a.URL {
		t.Errorf("carried to another registry and renamed, Reach = %q, %v", at, err)
	}
	if _, err := reg.Code("nobody"); err == nil {
		t.Error("a code for a host that is not there")
	}
}

// A registry written before the hollow's own name was kept has only the one
// name, which is the hollow's unless the host was renamed when added.
func TestRegistryWithoutHostnamesStillWorks(t *testing.T) {
	self := thisMachine(t)
	a, b := hollow(t, self), hollow(t, self)
	dir := t.TempDir()
	old, _ := json.Marshal(map[string]any{"hosts": []map[string]any{
		{"name": self, "urls": []string{a.URL, b.URL}, "token": "sesame", "added": "2026-01-01T00:00:00Z"},
	}})
	if err := os.WriteFile(filepath.Join(dir, "hosts.json"), old, 0o600); err != nil {
		t.Fatal(err)
	}
	reg, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if h, ok := reg.Get(self); !ok || h.Hostname != "" {
		t.Fatalf("read %+v %v", h, ok)
	}
	if at, err := reg.Reach(context.Background(), self); err != nil || at != a.URL {
		t.Errorf("Reach = %q, %v", at, err)
	}
	code, err := reg.Code(self)
	if err != nil {
		t.Fatal(err)
	}
	if c, err := client.ParseConnect(code); err != nil || c.Name != self {
		t.Errorf("its code: %+v, %v", c, err)
	}
}
