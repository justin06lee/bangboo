package gateway

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"runtime"
	"strings"
	"time"

	"github.com/justin06lee/bangboo/hosts"
	"github.com/justin06lee/bangboo/local"
)

// What an app does besides watching desks: the hosts it knows and the share
// of the desktop it sits on. These are the user's to decide, so they all want
// the master token — the app's backend, never a page. They are what `bangboo
// host` and `bangboo local share` do, for an app with a settings screen.

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	if !s.master(w, r) {
		return
	}
	v := s.cfg.Version
	if v == "" {
		v = "dev"
	}
	writeJSON(w, http.StatusOK, map[string]string{"bangboo": v, "os": runtime.GOOS, "arch": runtime.GOARCH})
}

// HostRow is a host as the API shows it: never its token.
type HostRow struct {
	Name      string    `json:"name"`
	URLs      []string  `json:"urls"`
	Added     time.Time `json:"added"`
	Temporary bool      `json:"temporary,omitempty"`
	// SSH is how bangboo reached the machine to set it up (POST
	// /v1/hosts/setup), and so how it upgrades it; empty for one added by
	// its code.
	SSH string `json:"ssh,omitempty"`
}

func hostRow(h hosts.Host) HostRow {
	return HostRow{Name: h.Name, URLs: h.URLs, Added: h.Added, Temporary: h.Temporary, SSH: h.SSH}
}

func (s *Server) handleHosts(w http.ResponseWriter, r *http.Request) {
	if !s.master(w, r) {
		return
	}
	rows := []HostRow{}
	for _, h := range s.reg.List() {
		rows = append(rows, hostRow(h))
	}
	writeJSON(w, http.StatusOK, rows)
}

type hostAdd struct {
	// Code is a connect code: from `hollow connect` for a VM host, or from
	// `bangboo local serve` for another machine's desktop.
	Code string `json:"code"`
	// Or the parts, for a host found some other way (a mesh's peers).
	Name      string   `json:"name"`
	URLs      []string `json:"urls"`
	Token     string   `json:"token"`
	Temporary bool     `json:"temporary"`
}

func (s *Server) handleHostAdd(w http.ResponseWriter, r *http.Request) {
	if !s.master(w, r) {
		return
	}
	var req hostAdd
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, `the body is {"code": "hollow1-…"}, or {"name": …, "urls": […], "token": …, "temporary": true}`)
		return
	}
	var (
		h   hosts.Host
		err error
	)
	if strings.TrimSpace(req.Code) != "" {
		if req.Temporary {
			writeErr(w, http.StatusBadRequest, "a host added by code is kept; leave out temporary, or give the parts instead")
			return
		}
		h, err = s.reg.Add(req.Code, req.Name)
	} else {
		h = hosts.Host{Name: req.Name, URLs: req.URLs, Token: req.Token, Temporary: req.Temporary}
		err = s.reg.Put(h)
		if err == nil {
			h, _ = s.reg.Get(req.Name)
		}
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, hostRow(h))
}

func (s *Server) handleHostRemove(w http.ResponseWriter, r *http.Request) {
	if !s.master(w, r) {
		return
	}
	if err := s.reg.Remove(r.PathValue("name")); err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// LocalState is the desktop the gateway runs on: whether it can be driven
// from here, whether a person is using it, and what agents have of it.
type LocalState struct {
	Desk   DeskRow      `json:"desk"`
	Person bool         `json:"person"`
	Share  *local.Share `json:"share"`
}

func (s *Server) localState() LocalState {
	st := LocalState{Desk: s.localRow(), Person: local.PersonHasIt()}
	if sh, ok := local.LoadShare(); ok {
		st.Share = &sh
	}
	return st
}

func (s *Server) handleLocal(w http.ResponseWriter, r *http.Request) {
	if !s.master(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, s.localState())
}

type shareRequest struct {
	For   int       `json:"for_s"` // seconds from now
	Until time.Time `json:"until"` // or an end
	Shell bool      `json:"shell"`
	Files bool      `json:"files"`
}

// maxShare is how long one share may run, as with bangboo local share: a
// share is for a while, not for good, so an app cannot hand the desktop over
// and forget.
const maxShare = 24 * time.Hour

func (s *Server) handleShare(w http.ResponseWriter, r *http.Request) {
	if !s.master(w, r) {
		return
	}
	var req shareRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, `the body is {"for_s": 7200, "shell": false, "files": false}, or "until" (RFC 3339) in place of for_s`)
		return
	}
	until := req.Until
	if req.For > 0 {
		until = time.Now().Add(time.Duration(req.For) * time.Second)
	}
	if until.IsZero() || !until.After(time.Now()) {
		writeErr(w, http.StatusBadRequest, "a share needs for_s (seconds) or an until in the future")
		return
	}
	if until.Sub(time.Now()) > maxShare {
		writeErr(w, http.StatusBadRequest, "a share runs 24 hours at most, as bangboo local share does; share again when it ends")
		return
	}
	if err := local.SaveShare(local.Share{Until: until.UTC().Truncate(time.Second), Shell: req.Shell, Files: req.Files}); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.logf("local: shared with agents until %s (shell %v, files %v)", until.Format(time.RFC3339), req.Shell, req.Files)
	writeJSON(w, http.StatusOK, s.localState())
}

func (s *Server) handleUnshare(w http.ResponseWriter, r *http.Request) {
	if !s.master(w, r) {
		return
	}
	if err := local.Unshare(); err != nil && !errors.Is(err, local.ErrNotShared) {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.logf("local: no longer shared with agents")
	writeJSON(w, http.StatusOK, s.localState())
}
