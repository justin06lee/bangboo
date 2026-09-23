// Package mcp serves bangboo's tools over the Model Context Protocol, on
// stdin and stdout, which is how a harness — Claude Code, Codex, Cursor,
// Gemini — starts a local MCP server and talks to it.
//
// It is the protocol's small core, written out rather than taken from an
// SDK: newline-delimited JSON-RPC, the handshake, tools/list and tools/call,
// and cancellation. Requests are handled concurrently, because a harness may
// call several tools at once and a slow one — a desk booting — should not
// hold up the rest.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"sync"

	"github.com/justin06lee/bangboo/internal/tools"
)

// versions this server speaks, newest first.
var versions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Server is one MCP connection.
type Server struct {
	session *tools.Session
	name    string
	version string

	out     io.Writer
	writeMu sync.Mutex

	mu       sync.Mutex
	inflight map[string]context.CancelFunc
}

// New makes a server for a session.
func New(s *tools.Session, name, version string) *Server {
	return &Server{session: s, name: name, version: version, inflight: map[string]context.CancelFunc{}}
}

// Serve reads requests from in and answers on out until in closes.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	s.out = out
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	var wg sync.WaitGroup
	for sc.Scan() {
		line := append([]byte(nil), sc.Bytes()...)
		if len(line) == 0 {
			continue
		}
		var req request
		if err := json.Unmarshal(line, &req); err != nil {
			s.send(response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{-32700, "parse error: " + err.Error()}})
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.handle(ctx, req)
		}()
	}
	wg.Wait()
	return sc.Err()
}

func (s *Server) send(r response) {
	b, err := json.Marshal(r)
	if err != nil {
		log.Printf("mcp: encode: %v", err)
		return
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.out.Write(append(b, '\n'))
}

func (s *Server) reply(req request, result any) {
	if len(req.ID) == 0 {
		return // a notification wants no answer
	}
	s.send(response{JSONRPC: "2.0", ID: req.ID, Result: result})
}

func (s *Server) fail(req request, code int, msg string) {
	if len(req.ID) == 0 {
		return
	}
	s.send(response{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{code, msg}})
}

func (s *Server) handle(ctx context.Context, req request) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		v := versions[0]
		for _, known := range versions {
			if known == p.ProtocolVersion {
				v = known
			}
		}
		s.reply(req, map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": s.name, "title": "bangboo — computers for agents", "version": s.version},
			"instructions":    tools.Instructions,
		})
	case "ping":
		s.reply(req, map[string]any{})
	case "tools/list":
		s.reply(req, map[string]any{"tools": s.session.Tools()})
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			s.fail(req, -32602, "bad params: "+err.Error())
			return
		}
		cctx, cancel := context.WithCancel(ctx)
		key := string(req.ID)
		s.mu.Lock()
		s.inflight[key] = cancel
		s.mu.Unlock()
		res := s.session.Call(cctx, p.Name, p.Arguments)
		s.mu.Lock()
		delete(s.inflight, key)
		s.mu.Unlock()
		if cctx.Err() != nil && ctx.Err() == nil {
			cancel()
			return // cancelled: the protocol says not to answer
		}
		cancel()
		s.reply(req, res)
	case "notifications/cancelled":
		var p struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		if json.Unmarshal(req.Params, &p) == nil {
			s.mu.Lock()
			if cancel, ok := s.inflight[string(p.RequestID)]; ok {
				cancel()
			}
			s.mu.Unlock()
		}
	case "resources/list":
		s.reply(req, map[string]any{"resources": []any{}})
	case "resources/templates/list":
		s.reply(req, map[string]any{"resourceTemplates": []any{}})
	case "prompts/list":
		s.reply(req, map[string]any{"prompts": []any{}})
	case "logging/setLevel":
		s.reply(req, map[string]any{})
	default:
		if len(req.ID) > 0 {
			s.fail(req, -32601, fmt.Sprintf("method not found: %s", req.Method))
		}
	}
}
