package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/justin06lee/bangboo/provision"
)

// Making machines hosts, for an app: what bangboo host setup does, over
// HTTP (package provision). It is the master token's, like everything that
// changes the hosts, and runs over ssh as the user running the gateway.
//
// Setting a machine up takes from seconds to minutes, so the answer is a
// stream of JSON lines, one per step, ending with the result or the error. A
// setup carries on when the app stops listening — a machine left half set up
// is worse than one set up with nobody watching — and ends with the gateway.

// setupTimeout bounds one setup, image build included.
const setupTimeout = 45 * time.Minute

type setupRequest struct {
	Machine      string `json:"machine"`
	Name         string `json:"name"`
	Port         int    `json:"port"`
	IdleS        *int   `json:"idle_s"`
	Image        string `json:"image"` // start (default), wait, skip
	SudoPassword string `json:"sudo_password"`
	Identity     string `json:"identity"`
}

// SetupEvent is one line of a setup's answer: a step, then at the end
// either the result or the error. Code says what kind of error it is when an
// app can do something about it: "sudo_password" when sudo there wants one.
type SetupEvent struct {
	Step   *provision.Step   `json:"step,omitempty"`
	Done   bool              `json:"done,omitempty"`
	Result *provision.Result `json:"result,omitempty"`
	Error  string            `json:"error,omitempty"`
	Code   string            `json:"code,omitempty"`
}

// setups is the machines being set up now, so two at once do not trip on
// each other.
type setups struct {
	mu sync.Mutex
	m  map[string]bool
}

func (s *setups) begin(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]bool{}
	}
	if s.m[key] {
		return false
	}
	s.m[key] = true
	return true
}

func (s *setups) end(key string) {
	s.mu.Lock()
	delete(s.m, key)
	s.mu.Unlock()
}

func (s *Server) handleHostSetup(w http.ResponseWriter, r *http.Request) {
	if !s.master(w, r) {
		return
	}
	var req setupRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, `the body is {"machine": "tenet", "name": …, "port": …, "idle_s": …, "image": "start" | "wait" | "skip", "sudo_password": …}`)
		return
	}
	o, err := setupOptions(req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	key := strings.ToLower(strings.TrimSpace(req.Machine))
	if !s.running.begin(key) {
		writeErr(w, http.StatusConflict, req.Machine+" is being set up already")
		return
	}

	events := make(chan SetupEvent, 64)
	o.Progress = func(st provision.Step) {
		select {
		case events <- SetupEvent{Step: &st}:
		default: // nobody is keeping up; the result still arrives
		}
	}
	s.mu.Lock()
	base := s.baseCtx
	s.mu.Unlock()
	go func() {
		defer s.running.end(key)
		defer close(events)
		ctx, cancel := context.WithTimeout(base, setupTimeout)
		defer cancel()
		s.logf("hosts: setting up %s", req.Machine)
		res, err := provision.Host(ctx, s.reg, req.Machine, o)
		final := SetupEvent{Done: true}
		if err != nil {
			final.Error = err.Error()
			if errors.Is(err, provision.ErrSudoPassword) {
				final.Code = "sudo_password"
			}
			s.logf("hosts: setting up %s: %v", req.Machine, err)
		}
		if res.Host != "" {
			final.Result = &res
			s.logf("hosts: %s is a host", res.Host)
		}
		events <- final
	}()

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	enc := json.NewEncoder(w)
	for ev := range events {
		if enc.Encode(ev) != nil {
			// The app went; the setup goes on, and nobody needs its steps.
			go func() {
				for range events {
				}
			}()
			return
		}
		if flusher != nil {
			flusher.Flush()
		}
	}
}

func setupOptions(req setupRequest) (provision.Options, error) {
	o := provision.Options{Name: strings.TrimSpace(req.Name), Port: req.Port, SudoPassword: req.SudoPassword, Identity: req.Identity}
	if strings.TrimSpace(req.Machine) == "" {
		return o, errors.New(`"machine" is needed: anything ssh reaches with a key (tenet, root@100.x.y.z), local, or a host set up before`)
	}
	if req.IdleS != nil {
		if *req.IdleS < 0 {
			return o, errors.New("idle_s cannot be negative")
		}
		d := time.Duration(*req.IdleS) * time.Second
		o.Idle = &d
	}
	switch req.Image {
	case "", "start":
	case "wait":
		o.Image = provision.ImageWait
	case "skip":
		o.Image = provision.ImageSkip
	default:
		return o, errors.New(`image is "start", "wait" or "skip"`)
	}
	return o, nil
}

func (s *Server) handleHostCheck(w http.ResponseWriter, r *http.Request) {
	if !s.master(w, r) {
		return
	}
	var req setupRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil || strings.TrimSpace(req.Machine) == "" {
		writeErr(w, http.StatusBadRequest, `the body is {"machine": "tenet"}`)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	m, err := provision.Check(ctx, s.reg, req.Machine, provision.Options{Identity: req.Identity})
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (s *Server) handleHostUninstall(w http.ResponseWriter, r *http.Request) {
	if !s.master(w, r) {
		return
	}
	var req struct {
		Purge        bool   `json:"purge"`
		SudoPassword string `json:"sudo_password"`
		Identity     string `json:"identity"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, `the body is {"purge": false, "sudo_password": …}, or nothing`)
			return
		}
	}
	name := r.PathValue("name")
	if !s.running.begin(strings.ToLower(name)) {
		writeErr(w, http.StatusConflict, name+" is being set up")
		return
	}
	defer s.running.end(strings.ToLower(name))
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	err := provision.Uninstall(ctx, s.reg, name, req.Purge, provision.Options{SudoPassword: req.SudoPassword, Identity: req.Identity})
	switch {
	case errors.Is(err, provision.ErrSudoPassword):
		writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error(), "code": "sudo_password"})
	case err != nil:
		if _, ok := s.reg.Get(name); !ok {
			writeErr(w, http.StatusNotFound, err.Error())
			return
		}
		writeErr(w, http.StatusBadGateway, err.Error())
	default:
		s.logf("hosts: took hollow off %s", name)
		w.WriteHeader(http.StatusNoContent)
	}
}
