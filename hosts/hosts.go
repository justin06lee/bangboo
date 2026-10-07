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
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/justin06lee/bangboo/desk"
	"github.com/justin06lee/hollow/client"
)

// Host is one hollow host.
type Host struct {
	Name  string    `json:"name"`
	URLs  []string  `json:"urls"`
	Token string    `json:"token"`
	Added time.Time `json:"added"`

	// SSH is how the machine was reached when bangboo set it up (package
	// provision): user@host, or local for this machine. Setting it up again —
	// to upgrade it — goes the same way. Empty for a host added by its code.
	SSH string `json:"ssh,omitempty"`

	// Temporary is a host this process found for itself — a peer on a mesh
	// it watches, say — and keeps in memory only: it is never written to
	// hosts.json, and it is gone when the process is.
	Temporary bool `json:"-"`
}

var dirOverride atomic.Pointer[string]

// SetDir moves bangboo's state for this process: for a program that embeds
// bangboo and keeps its own state somewhere of its own. "" goes back to the
// default. Set it before anything is loaded.
func SetDir(dir string) { dirOverride.Store(&dir) }

// Dir is where bangboo keeps its state. SetDir moves it, then BANGBOO_HOME.
func Dir() string {
	if p := dirOverride.Load(); p != nil && *p != "" {
		return *p
	}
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

	// Transport, when set, carries every request to every host: for a
	// program whose network is its own (a mesh on a userspace netstack).
	// Set it before the first Client. A host with more than one address is
	// probed for the one that answers over the system's network (hollow's
	// client.Hello), so give such a host the one address that works.
	Transport http.RoundTripper

	mu      sync.Mutex
	hosts   []Host // in hosts.json
	temp    []Host // Temporary: this process only
	clients map[string]*client.Client
}

type file struct {
	Hosts []Host `json:"hosts"`
}

// Load reads the registry. A missing file is an empty registry.
func Load() (*Registry, error) {
	return Open(filepath.Join(Dir(), "hosts.json"))
}

// Open reads the registry kept at path. A missing file is an empty registry;
// path "" is one that is never written, for hosts that are all Temporary.
func Open(path string) (*Registry, error) {
	r := &Registry{path: path, clients: map[string]*client.Client{}}
	if path == "" {
		return r, nil
	}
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

func (r *Registry) save() error {
	if r.path == "" {
		return errors.New("this registry keeps temporary hosts only")
	}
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
	out := append(append([]Host(nil), r.hosts...), r.temp...)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Get is one host by name.
func (r *Registry) Get(name string) (Host, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.getLocked(name)
}

func (r *Registry) getLocked(name string) (Host, bool) {
	for _, list := range [][]Host{r.hosts, r.temp} {
		for _, h := range list {
			if h.Name == name {
				return h, true
			}
		}
	}
	return Host{}, false
}

// Client is a client for a host, made once and kept, so the address it
// found answering is remembered for the life of the process.
func (r *Registry) Client(name string) (*client.Client, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.clients[name]; ok {
		return c, nil
	}
	h, ok := r.getLocked(name)
	if !ok {
		return nil, fmt.Errorf("no host called %q; bangboo host ls shows the ones there are", name)
	}
	c := client.NewMulti(h.URLs, h.Token)
	c.Name = h.Name
	next := r.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	c.HTTP = &http.Client{Transport: roleTransport{next: next}}
	r.clients[name] = c
	return c, nil
}

// roleTransport says, on a request made for an agent, that it is one: a
// desktop served from another machine then holds the agent to what its
// owner shared. A hollow host ignores it.
type roleTransport struct{ next http.RoundTripper }

func (t roleTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if desk.IsAgent(req.Context()) {
		req = req.Clone(req.Context())
		req.Header.Set(desk.RoleHeader, "agent")
	}
	return t.next.RoundTrip(req)
}

// CheckName says whether a host may be called name. "local" is what the
// tools call the desktop you are sitting at.
func CheckName(name string) error {
	if name == "" {
		return errors.New("a host needs a name")
	}
	if strings.ContainsAny(name, "/ \t\r\n") {
		return fmt.Errorf("host name %q may not contain a slash or a space", name)
	}
	if name == "local" {
		return errors.New(`"local" is reserved for the desktop you are sitting at (bangboo local); pick another name`)
	}
	return nil
}

// Put adds a host, replacing any of the same name, and writes hosts.json
// unless the host is Temporary.
func (r *Registry) Put(h Host) error {
	if err := CheckName(h.Name); err != nil {
		return err
	}
	var urls []string
	for _, u := range h.URLs {
		if u = strings.TrimRight(strings.TrimSpace(u), "/"); u != "" {
			urls = append(urls, u)
		}
	}
	if len(urls) == 0 {
		return fmt.Errorf("host %s has no address", h.Name)
	}
	h.URLs = urls
	if h.Added.IsZero() {
		h.Added = time.Now().UTC().Truncate(time.Second)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	wasSaved := r.dropLocked(h.Name)
	if h.Temporary {
		r.temp = append(r.temp, h)
		if wasSaved {
			return r.save()
		}
		return nil
	}
	r.hosts = append(r.hosts, h)
	return r.save()
}

// dropLocked forgets a host by name, saying whether it was in hosts.json.
func (r *Registry) dropLocked(name string) (saved bool) {
	delete(r.clients, name)
	for i, h := range r.hosts {
		if h.Name == name {
			r.hosts = append(r.hosts[:i], r.hosts[i+1:]...)
			saved = true
			break
		}
	}
	for i, h := range r.temp {
		if h.Name == name {
			r.temp = append(r.temp[:i], r.temp[i+1:]...)
			break
		}
	}
	return saved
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
	if err := CheckName(name); err != nil {
		return Host{}, err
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
	h := Host{Name: name, URLs: urls, Token: c.Token, Added: time.Now().UTC().Truncate(time.Second)}
	return h, r.Put(h)
}

// Remove takes a host out.
func (r *Registry) Remove(name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.getLocked(name); !ok {
		return fmt.Errorf("no host called %q", name)
	}
	if r.dropLocked(name) {
		return r.save()
	}
	return nil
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

// Reach reports which address of a host answers, or why none does.
func (r *Registry) Reach(ctx context.Context, name string) (string, error) {
	c, err := r.Client(name)
	if err != nil {
		return "", err
	}
	return c.Reachable(ctx)
}
