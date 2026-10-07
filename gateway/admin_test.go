package gateway

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/justin06lee/bangboo/local"
)

func TestAdminHosts(t *testing.T) {
	e := newEnv(t, envOpts{})
	// Named as this machine: a code whose only address is loopback is taken
	// only from the machine it names.
	s := newServed(t, HostConfig{Name: shortHostname()})

	// Embed tokens are for watching; managing hosts is the backend's.
	emb := e.mint("local/desktop", false, 0).Token
	if res := e.do("GET", "/v1/hosts", emb, nil); res.StatusCode != 403 {
		t.Errorf("an embed token listed hosts: %d", res.StatusCode)
	}

	// A host by its parts, kept in memory only.
	res := e.do("POST", "/v1/hosts", e.token, map[string]any{"name": "peer", "urls": []string{s.srv.URL}, "token": serveToken, "temporary": true})
	if res.StatusCode != 200 {
		t.Fatalf("add temporary: %d", res.StatusCode)
	}
	var rows []HostRow
	readJSON(t, e.do("GET", "/v1/hosts", e.token, nil), &rows)
	if len(rows) != 1 || rows[0].Name != "peer" || !rows[0].Temporary {
		t.Fatalf("hosts: %+v", rows)
	}
	if b, err := os.ReadFile(filepath.Join(os.Getenv("BANGBOO_HOME"), "hosts.json")); err == nil && strings.Contains(string(b), "peer") {
		t.Errorf("a temporary host was written down: %s", b)
	}
	// And at once a desk to show.
	var list struct {
		Desks []DeskRow `json:"desks"`
	}
	readJSON(t, e.do("GET", "/v1/desks", e.token, nil), &list)
	if !strings.Contains(func() string {
		var hs []string
		for _, d := range list.Desks {
			hs = append(hs, d.Handle)
		}
		return strings.Join(hs, " ")
	}(), "peer/desktop") {
		t.Errorf("the temporary host's desk is not listed: %+v", list.Desks)
	}

	// A host by its connect code, kept.
	code := s.host.Connect([]string{s.srv.URL})
	res = e.do("POST", "/v1/hosts", e.token, map[string]any{"code": code, "name": "studio"})
	if res.StatusCode != 200 {
		t.Fatalf("add by code: %d", res.StatusCode)
	}
	b, err := os.ReadFile(filepath.Join(os.Getenv("BANGBOO_HOME"), "hosts.json"))
	if err != nil || !strings.Contains(string(b), "studio") {
		t.Errorf("a host added by code was not kept: %s %v", b, err)
	}
	if res := e.do("POST", "/v1/hosts", e.token, map[string]any{"name": "local", "urls": []string{s.srv.URL}}); res.StatusCode != 400 {
		t.Errorf("a host called local: %d", res.StatusCode)
	}
	if res := e.do("DELETE", "/v1/hosts/studio", e.token, nil); res.StatusCode != 204 {
		t.Errorf("remove: %d", res.StatusCode)
	}
	if res := e.do("DELETE", "/v1/hosts/studio", e.token, nil); res.StatusCode != 404 {
		t.Errorf("remove twice: %d", res.StatusCode)
	}
}

func TestAdminShare(t *testing.T) {
	e := newEnv(t, envOpts{})
	var st LocalState
	readJSON(t, e.do("GET", "/v1/local", e.token, nil), &st)
	if st.Share != nil || !st.Desk.Available || st.Desk.Handle != "local/desktop" {
		t.Fatalf("local before a share: %+v", st)
	}
	if res := e.do("PUT", "/v1/local/share", e.token, map[string]any{"for_s": 48 * 3600}); res.StatusCode != 400 {
		t.Errorf("a two-day share: %d", res.StatusCode)
	}
	if res := e.do("PUT", "/v1/local/share", e.token, map[string]any{}); res.StatusCode != 400 {
		t.Errorf("a share with no end: %d", res.StatusCode)
	}
	readJSON(t, e.do("PUT", "/v1/local/share", e.token, map[string]any{"for_s": 600, "shell": true}), &st)
	if st.Share == nil || !st.Share.Shell || st.Share.Files || time.Until(st.Share.Until) > 11*time.Minute {
		t.Fatalf("the share: %+v", st.Share)
	}
	if sh, ok := local.LoadShare(); !ok || !sh.Shell {
		t.Error("the share was not recorded where agents read it")
	}
	readJSON(t, e.do("DELETE", "/v1/local/share", e.token, nil), &st)
	if st.Share != nil {
		t.Errorf("still shared: %+v", st.Share)
	}
	if _, ok := local.LoadShare(); ok {
		t.Error("still shared, says the file")
	}
}

func TestEmbedFromGo(t *testing.T) {
	e := newEnv(t, envOpts{})
	emb, err := e.srv.Embed(context.Background(), "local", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if emb.Desk != "local/desktop" || !emb.ViewOnly || time.Until(emb.Expires) < 14*time.Minute || !strings.HasPrefix(emb.Token, "bbe_") {
		t.Errorf("embed: %+v", emb)
	}
	if !strings.Contains(emb.Query(), "desk=local%2Fdesktop") {
		t.Errorf("query: %s", emb.Query())
	}
	// It works like one minted over HTTP.
	v := e.dial("/v1/desks/local/desktop/stream?t="+emb.Token, nil)
	m, ok := v.next(3*time.Second, isType("hello"))
	if !ok || m.json()["input"] != false {
		t.Errorf("a view-only token's stream: %v", m.json())
	}
	if _, err := e.srv.Embed(context.Background(), "nowhere/desk", 0, false); err == nil {
		t.Error("a token for a desk that is not there")
	}
}

func TestVersion(t *testing.T) {
	e := newEnv(t, envOpts{})
	var v map[string]string
	readJSON(t, e.do("GET", "/v1/version", e.token, nil), &v)
	if v["bangboo"] == "" || v["os"] == "" {
		t.Errorf("version: %v", v)
	}
	if res := e.do("GET", "/v1/version", "", nil); res.StatusCode != 401 {
		t.Errorf("version without a token: %d", res.StatusCode)
	}
}
