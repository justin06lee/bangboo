// Package hosts is bangboo's address book: the hollow hosts it knows, how to
// reach each, and a client for each.
//
// It lives in one file, readable by its owner only, because it holds tokens.
package hosts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/justin06lee/hollow/client"
)

// Host is one hollow host.
type Host struct {
	// Name is what the host is called here, which is the user's to choose.
	Name string `json:"name"`
	// Hostname is what the hollow calls itself. It is how one of its
	// addresses is told from another machine that happens to answer there,
	// so it is kept apart from Name. Empty in a registry written before it
	// was kept; the host is then taken to be called Name.
	Hostname string    `json:"hostname,omitempty"`
	URLs     []string  `json:"urls"`
	Token    string    `json:"token"`
	Added    time.Time `json:"added"`
}

// hostname is the name the hollow answers to.
func (h Host) hostname() string {
	if h.Hostname != "" {
		return h.Hostname
	}
	return h.Name
}

// Dir is where bangboo keeps its state. BANGBOO_HOME moves it.
func Dir() string {
	if v := os.Getenv("BANGBOO_HOME"); v != "" {
		return v
	}
	if v := os.Getenv("XDG_CONFIG_HOME"); v != "" {
		return filepath.Join(v, "bangboo")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".bangboo"
	}
	return filepath.Join(home, ".config", "bangboo")
}

// Registry is the set of hosts, and a client for each.
type Registry struct {
	path string

	mu      sync.Mutex
	hosts   []Host
	clients map[string]*client.Client
}

type file struct {
	Hosts []Host `json:"hosts"`
}

// Load reads bangboo's own registry, the one in Dir.
func Load() (*Registry, error) { return Open(Dir()) }

// Open reads the registry kept in dir, as dir/hosts.json. A missing file is
// an empty registry, and nothing is written until a host is added. It looks
// nowhere else, so a program with bangboo compiled into it keeps its hosts
// in a directory of its own.
func Open(dir string) (*Registry, error) {
	r := &Registry{path: filepath.Join(dir, "hosts.json"), clients: map[string]*client.Client{}}
	data, err := os.ReadFile(r.path)
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	var f file
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", r.path, err)
	}
	r.hosts = f.Hosts
	return r, nil
}

// Dir is the directory the registry is kept in.
func (r *Registry) Dir() string { return filepath.Dir(r.path) }

func (r *Registry) save() error {
	if err := os.MkdirAll(filepath.Dir(r.path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(file{Hosts: r.hosts}, "", "  ")
	if err != nil {
		return err
	}
	tmp := r.path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, r.path)
}

// List is every host, by name.
func (r *Registry) List() []Host {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := append([]Host(nil), r.hosts...)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Get is one host by name.
func (r *Registry) Get(name string) (Host, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, h := range r.hosts {
		if h.Name == name {
			return h, true
		}
	}
	return Host{}, false
}

// Code is a connect code for a host, the kind Add takes: every address the
// registry has for it, its token, and the name the hollow calls itself —
// not the one it was given here, which whoever adds the code chooses again.
// It is the way to carry a host to another machine or another registry.
func (r *Registry) Code(name string) (string, error) {
	h, ok := r.Get(name)
	if !ok {
		return "", fmt.Errorf("no host called %q", name)
	}
	return client.Connect{URLs: h.URLs, Token: h.Token, Name: h.hostname()}.Encode(), nil
}

// Client is a client for a host, made once and kept, so the address it
// found answering is remembered for the life of the process.
func (r *Registry) Client(name string) (*client.Client, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.clients[name]; ok {
		return c, nil
	}
	for _, h := range r.hosts {
		if h.Name == name {
			c := client.NewMulti(h.URLs, h.Token)
			// The client asks each address who it is, and takes only the
			// ones that say this.
			c.Name = h.hostname()
			r.clients[name] = c
			return c, nil
		}
	}
	return nil, fmt.Errorf("no host called %q; bangboo host ls shows the ones there are", name)
}

// Add puts a host in the registry from a connect code, replacing one of the
// same name. Loopback addresses are kept only for a host on this machine:
// anywhere else they would reach whatever happens to listen here.
func (r *Registry) Add(code, name string) (Host, error) {
	c, err := client.ParseConnect(code)
	if err != nil {
		return Host{}, err
	}
	if name == "" {
		name = c.Name
	}
	if name == "" {
		name = hostOf(c.Addresses()[0])
	}
	if strings.ContainsAny(name, "/ ") {
		return Host{}, fmt.Errorf("host name %q may not contain a slash or a space", name)
	}
	// "local" is what the tools call the desktop you are sitting at.
	if name == "local" {
		return Host{}, errors.New(`"local" is reserved for the desktop you are sitting at (bangboo local); pick another name with --name`)
	}
	local := sameMachine(c.Name)
	var urls []string
	for _, u := range c.Addresses() {
		if isLoopback(u) && !local {
			continue
		}
		urls = append(urls, u)
	}
	if len(urls) == 0 {
		return Host{}, errors.New("the code has only loopback addresses, and names another machine; mint one with an address this machine can reach: hollow connect --url http://HOST:7070")
	}
	h := Host{Name: name, Hostname: c.Name, URLs: urls, Token: c.Token, Added: time.Now().UTC().Truncate(time.Second)}
	r.mu.Lock()
	defer r.mu.Unlock()
	replaced := false
	for i := range r.hosts {
		if r.hosts[i].Name == name {
			r.hosts[i] = h
			replaced = true
		}
	}
	if !replaced {
		r.hosts = append(r.hosts, h)
	}
	delete(r.clients, name)
	return h, r.save()
}

// Remove takes a host out.
func (r *Registry) Remove(name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, h := range r.hosts {
		if h.Name == name {
			r.hosts = append(r.hosts[:i], r.hosts[i+1:]...)
			delete(r.clients, name)
			return r.save()
		}
	}
	return fmt.Errorf("no host called %q", name)
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	h := u.Hostname()
	if i := strings.IndexByte(h, '.'); i > 0 && net.ParseIP(h) == nil {
		h = h[:i]
	}
	return h
}

func isLoopback(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := u.Hostname()
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func sameMachine(name string) bool {
	h, err := os.Hostname()
	if err != nil || name == "" {
		return false
	}
	if i := strings.IndexByte(h, '.'); i > 0 {
		h = h[:i]
	}
	return strings.EqualFold(h, name)
}

// Reach asks a host how it is, and reports the address that answered, or
// why none did. It asks every time: the client takes a host's only address
// on trust, and one it found answering earlier on memory.
func (r *Registry) Reach(ctx context.Context, name string) (string, error) {
	c, err := r.Client(name)
	if err != nil {
		return "", err
	}
	if _, err := c.Status(ctx); err != nil {
		return "", err
	}
	return c.Reachable(ctx)
}
