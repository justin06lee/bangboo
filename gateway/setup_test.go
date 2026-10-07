package gateway

import (
	"bufio"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// Setting machines up end to end is provision's to test, against a fake
// machine. Here: the route's door, and its answer as a stream of lines, made
// by the real thing on this machine, which is turned down without anything
// being installed — a Mac is not Linux, and a test build carries no hollow.
func TestHostSetupRoute(t *testing.T) {
	e := newEnv(t, envOpts{})
	emb := e.mint("local/desktop", false, 0).Token
	if res := e.do("POST", "/v1/hosts/setup", emb, map[string]any{"machine": "local"}); res.StatusCode != 403 {
		t.Errorf("an embed token set a machine up: %d", res.StatusCode)
	}
	for _, body := range []any{
		map[string]any{},
		map[string]any{"machine": "local", "image": "later"},
		map[string]any{"machine": "local", "idle_s": -5},
		"not json",
	} {
		if res := e.do("POST", "/v1/hosts/setup", e.token, body); res.StatusCode != 400 {
			t.Errorf("%v: %d", body, res.StatusCode)
		}
	}

	res := e.do("POST", "/v1/hosts/setup", e.token, map[string]any{"machine": "local", "image": "skip"})
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/x-ndjson" {
		t.Fatalf("setup: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	var events []SetupEvent
	sc := bufio.NewScanner(res.Body)
	for sc.Scan() {
		var ev SetupEvent
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Fatalf("a line that is not an event: %q", sc.Text())
		}
		events = append(events, ev)
	}
	if len(events) == 0 {
		t.Fatal("no events")
	}
	last := events[len(events)-1]
	if !last.Done || last.Error == "" || last.Result != nil {
		t.Errorf("the last event should be the refusal: %+v", last)
	}
	if !strings.Contains(last.Error, "Linux") && !strings.Contains(last.Error, "carries no hollow") {
		t.Errorf("refused for the wrong reason: %s", last.Error)
	}
	if len(e.srv.reg.List()) != 0 {
		t.Error("a host was added")
	}
}

func TestHostCheckRoute(t *testing.T) {
	e := newEnv(t, envOpts{})
	if res := e.do("POST", "/v1/hosts/check", e.token, map[string]any{}); res.StatusCode != 400 {
		t.Errorf("no machine: %d", res.StatusCode)
	}
	if res := e.do("POST", "/v1/hosts/check", e.token, map[string]any{"machine": "-oProxyCommand=true"}); res.StatusCode != 502 {
		t.Errorf("an ssh option: %d", res.StatusCode)
	}
	var m struct {
		OS      string `json:"os"`
		Problem string `json:"problem"`
	}
	res := e.do("POST", "/v1/hosts/check", e.token, map[string]any{"machine": "local"})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("check local: %d", res.StatusCode)
	}
	readJSON(t, res, &m)
	if m.OS == "" {
		t.Errorf("check local: %+v", m)
	}
	if res := e.do("POST", "/v1/hosts/nowhere/uninstall", e.token, nil); res.StatusCode != 404 {
		t.Errorf("uninstall a host there is not: %d", res.StatusCode)
	}
}
