package gateway

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"html"
	"net/http"
	"strings"
)

// The component and the player page that wraps it. They are plain files, no
// build step, and the gateway carries them so that one binary is the whole
// thing.

//go:embed web
var webFiles embed.FS

func mustRead(name string) []byte {
	b, err := webFiles.ReadFile(name)
	if err != nil {
		panic(err) // a file listed in go:embed missing from the binary
	}
	return b
}

// etag lets a page revalidate the component on every load and pay for the
// bytes only when they changed: Cache-Control no-cache, not no-store.
func etag(b []byte) string {
	sum := sha256.Sum256(b)
	return `"` + hex.EncodeToString(sum[:8]) + `"`
}

func serveStatic(w http.ResponseWriter, r *http.Request, body []byte, mime string) {
	h := w.Header()
	tag := etag(body)
	h.Set("Content-Type", mime)
	h.Set("Cache-Control", "no-cache")
	h.Set("ETag", tag)
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write(body)
}

// handleComponent serves <phaethon-desk>. It holds nothing secret, so it
// wants no token; a page loads it before it has anything to show one.
func (s *Server) handleComponent(w http.ResponseWriter, r *http.Request) {
	serveStatic(w, r, mustRead("web/phaethon-desk.js"), "text/javascript; charset=utf-8")
}

func (s *Server) handleAsset(name, mime string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		serveStatic(w, r, mustRead(name), mime)
	}
}

// pageHeaders are for the HTML the gateway serves. The player may be framed
// by the gateway's own pages and the origins the user allowed, and by no one
// else; and nothing on it can run but the gateway's own scripts.
func (s *Server) pageHeaders(w http.ResponseWriter, r *http.Request) {
	ancestors := "'self'"
	for _, o := range s.origins {
		ancestors += " " + o
	}
	h := w.Header()
	h.Set("Content-Security-Policy", fmt.Sprintf("default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' blob: data:; "+
		"connect-src 'self' ws://%[1]s wss://%[1]s; frame-ancestors %[2]s; base-uri 'none'; form-action 'none'", r.Host, ancestors))
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
}

// handleEmbedPage is the player: the component, full bleed, for one desk. It
// is opened with the embed token in the address, which is what lets a plain
// iframe work, so it is the one page that checks the token before serving.
func (s *Server) handleEmbedPage(w http.ResponseWriter, r *http.Request) {
	s.pageHeaders(w, r)
	q := r.URL.Query()
	tok := q.Get("t")
	deny := func(status int, why string) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>desk</title><body style="margin:0;display:grid;place-items:center;min-height:100vh;background:#0b0b0d;color:#c9c9cf;font:14px system-ui,sans-serif;text-align:center">
<p>%s</p>`, html.EscapeString(why))
	}
	if isMaster(s.token, tok) {
		deny(http.StatusUnauthorized, errMasterInURL.Error())
		return
	}
	e, ok := s.embeds.lookup(tok)
	if !ok {
		deny(http.StatusUnauthorized, "This link is wrong or has expired. Ask the app that showed it for a new one.")
		return
	}
	if e.desk != normalizeHandle(strings.TrimSpace(q.Get("desk"))) {
		deny(http.StatusForbidden, "This link is for another desk.")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(mustRead("web/desk.html"))
}
