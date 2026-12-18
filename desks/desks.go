// Package desks is bangboo as a library: computers for an agent, compiled
// into the program that runs the agent instead of started beside it.
//
// It is the same hosts and the same tools the bangboo command serves over
// MCP, with nothing of the command around them. A program keeps a registry of
// hollow hosts in a directory of its own, opens a session over it, and hands
// the session's tools to its model:
//
//	hosts, err := desks.OpenHosts(dir)        // dir/hosts.json
//	_, err = hosts.Add(code, "")              // a code from `hollow connect`
//	s := desks.NewSession(hosts)
//	for _, t := range s.Tools() { ... }       // name, description, JSON schema
//	res := s.Call(ctx, "desk_new", nil)       // text and images, as MCP has them
//
// What it leaves alone: it reads and writes only the directory it was given
// (and, for a file an agent downloads or a recording it saves without saying
// where, a bangboo folder under the system's temporary directory). The
// bangboo command's settings do not reach it — not BANGBOO_HOME, not
// BANGBOO_DESK — it prints nothing, and it never exits the process. It builds
// without cgo on macOS, Linux and Windows; see NewSession for what that
// costs.
package desks

import (
	"context"
	"encoding/json"

	"github.com/justin06lee/bangboo/internal/hosts"
	"github.com/justin06lee/bangboo/internal/local"
	"github.com/justin06lee/bangboo/internal/tools"
)

// Instructions is what a model should be told about the tools as a whole,
// once, before it uses them: what a desk is and how to work on one. The MCP
// server sends the same words when a client connects.
const Instructions = tools.Instructions

// Host is one hollow host in a registry: the name it has here (Name), the
// name the hollow calls itself (Hostname), the addresses it answers at, and
// its token.
type Host = hosts.Host

// Found is a hollow that answered a Scan.
type Found = hosts.Found

// Tool is one thing an agent can do: its name, title, description, the JSON
// schema of its arguments (InputSchema), and hints about it (Annotations:
// readOnlyHint, destructiveHint). It marshals to JSON as MCP lists a tool.
type Tool = tools.Tool

// Result is a tool's whole answer. IsError marks one that failed; its text
// then says why in words an agent can act on.
type Result = tools.Result

// Content is one piece of an answer: Type is "text" (Text) or "image" (Data,
// base64, with its MIMEType).
type Content = tools.Content

// Share is what the user has handed to agents of their own desktop: until
// when, and whether commands and files go with the screen.
type Share = local.Share

// Hosts is a registry of hollow hosts, kept in one directory.
type Hosts struct {
	reg *hosts.Registry
}

// OpenHosts opens the registry kept in dir, as dir/hosts.json. A missing
// file, or a missing directory, is an empty registry; both are made when the
// first host is added, readable by their owner only, because the file holds
// tokens.
func OpenHosts(dir string) (*Hosts, error) {
	reg, err := hosts.Open(dir)
	if err != nil {
		return nil, err
	}
	return &Hosts{reg: reg}, nil
}

// Dir is the directory the registry is kept in.
func (h *Hosts) Dir() string { return h.reg.Dir() }

// Add puts a host in the registry from a connect code (`hollow connect`
// prints one), replacing a host of the same name. name is what to call it
// here, and may be anything without a slash or a space; empty takes the
// hollow's own name from the code. "local" is refused: it is what the tools
// call the user's own desktop.
func (h *Hosts) Add(code, name string) (Host, error) { return h.reg.Add(code, name) }

// Remove takes a host out of the registry.
func (h *Hosts) Remove(name string) error { return h.reg.Remove(name) }

// List is every host, by name.
func (h *Hosts) List() []Host { return h.reg.List() }

// Get is one host by name.
func (h *Hosts) Get(name string) (Host, bool) { return h.reg.Get(name) }

// Code is a connect code for a host already in the registry, the kind Add
// takes: its addresses, its token and the hollow's own name. The name it was
// given here is not in it; whoever adds the code chooses again. It is how a
// host is carried to another machine or another registry.
func (h *Hosts) Code(name string) (string, error) { return h.reg.Code(name) }

// Reach asks a host how it is, and reports the address that answered, or
// why none did: unreachable, or reached and refusing the token.
func (h *Hosts) Reach(ctx context.Context, name string) (string, error) {
	return h.reg.Reach(ctx, name)
}

// Scan looks for hollows on the networks this machine is on — its Tailscale
// and makima peers, the routes a mesh installs, and itself — asking each on
// port (hollow's default is 7070). It adds nothing: Registered says which of
// the ones found are in the registry already.
func (h *Hosts) Scan(ctx context.Context, port int) []Found { return h.reg.Scan(ctx, port) }

// ShareDesktop lets agents use the desktop this program is running on — the
// user's own screen, and with Shell and Files their commands and files —
// until s.Until. It is for the user to decide and the program to call; no
// tool can. An agent then reaches it as host "local".
func (h *Hosts) ShareDesktop(s Share) error { return local.In(h.reg.Dir()).SaveShare(s) }

// UnshareDesktop takes the desktop back.
func (h *Hosts) UnshareDesktop() error { return local.In(h.reg.Dir()).Unshare() }

// DesktopShare is what is shared now; ok is false when nothing is.
func (h *Hosts) DesktopShare() (s Share, ok bool) { return local.In(h.reg.Dir()).LoadShare() }

// Session is one agent's view of the desks: which one it is working on, and
// what it knows of each one's screen. Give each agent, or each conversation,
// its own, so that no two share a current desk. A session may be called from
// several goroutines at once.
type Session struct {
	s *tools.Session
}

// NewSession makes a session over a registry. Its current desk is kept in
// memory only and starts empty.
//
// Desks on hollow hosts work the same in every build. The user's own desktop
// (host "local", once shared with ShareDesktop) depends on the build: Linux
// drives X11 and Wayland without cgo; macOS needs cgo, and Windows has no
// backend yet, so there the tools answer with an error that says so.
func NewSession(h *Hosts) *Session {
	return &Session{s: tools.Embedded(h.reg)}
}

// Tools is every tool, in the order they are best read. The list is the
// caller's to keep; the schemas in it are shared and are not to be changed.
func (s *Session) Tools() []Tool { return s.s.Tools() }

// Call runs a tool with JSON arguments (nil for none) and returns its
// answer. A tool that fails, a tool that does not exist and arguments that
// do not parse all come back as a Result with IsError set, so there is no
// Go error to check. Cancelling ctx abandons the call.
func (s *Session) Call(ctx context.Context, name string, args json.RawMessage) Result {
	return s.s.Call(ctx, name, args)
}

// Current is the handle (host/id) of the desk the tools act on when they
// are not told which, or "" when there is none yet.
func (s *Session) Current() string { return s.s.Current() }
