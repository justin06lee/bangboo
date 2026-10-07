package hosts

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/justin06lee/bangboo/desk"
)

func TestTemporaryHostsStayInMemory(t *testing.T) {
	dir := t.TempDir()
	r, err := Open(filepath.Join(dir, "hosts.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Put(Host{Name: "kept", URLs: []string{"http://10.0.0.1:7070/"}, Token: "a"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Put(Host{Name: "peer", URLs: []string{"http://10.77.0.9:7078"}, Temporary: true}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "hosts.json"))
	if !strings.Contains(string(b), "kept") || strings.Contains(string(b), "peer") {
		t.Errorf("hosts.json: %s", b)
	}
	if h, _ := r.Get("kept"); h.URLs[0] != "http://10.0.0.1:7070" {
		t.Errorf("the address was not tidied: %v", h.URLs)
	}
	if got := len(r.List()); got != 2 {
		t.Errorf("list has %d", got)
	}

	// Making a kept host temporary takes it out of the file.
	if err := r.Put(Host{Name: "kept", URLs: []string{"http://10.0.0.1:7070"}, Temporary: true}); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "hosts.json"))
	if strings.Contains(string(b), "kept") {
		t.Errorf("a host made temporary is still written down: %s", b)
	}
	again, _ := Open(filepath.Join(dir, "hosts.json"))
	if len(again.List()) != 0 {
		t.Errorf("another process sees temporary hosts: %v", again.List())
	}
	if err := r.Remove("peer"); err != nil {
		t.Fatal(err)
	}
	if err := r.Remove("peer"); err == nil {
		t.Error("removed twice")
	}

	mem, _ := Open("")
	if err := mem.Put(Host{Name: "x", URLs: []string{"http://x"}}); err == nil {
		t.Error("a registry with no file kept a host")
	}
}

func TestCheckName(t *testing.T) {
	for _, bad := range []string{"", "local", "a/b", "a b", "a\tb"} {
		if CheckName(bad) == nil {
			t.Errorf("%q passed", bad)
		}
	}
	if err := CheckName("studio"); err != nil {
		t.Error(err)
	}
}

func TestAgentRequestsSaySo(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get(desk.RoleHeader))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	r, _ := Open("")
	_ = r.Put(Host{Name: "h", URLs: []string{srv.URL}, Token: "t", Temporary: true})
	c, err := r.Client("h")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Desks(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Desks(desk.AsAgent(context.Background())); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "" || got[1] != "agent" {
		t.Errorf("role headers: %q", got)
	}
}

func TestSetDir(t *testing.T) {
	t.Setenv("BANGBOO_HOME", "/from/env")
	SetDir("/from/app")
	defer SetDir("")
	if Dir() != "/from/app" {
		t.Errorf("Dir() = %s", Dir())
	}
	SetDir("")
	if Dir() != "/from/env" {
		t.Errorf("Dir() after reset = %s", Dir())
	}
}
