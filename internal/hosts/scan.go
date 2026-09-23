package hosts

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/justin06lee/hollow/client"
)

// Found is a hollow answering somewhere on a network this machine is on.
type Found struct {
	Name       string `json:"name"`
	Version    string `json:"version"`
	URL        string `json:"url"`
	Via        string `json:"via"` // makima, tailscale, route, local
	Peer       string `json:"peer,omitempty"`
	Registered bool   `json:"registered"`
}

type candidate struct {
	addr string // an IP, or a name
	via  string
	peer string
}

// Scan asks every machine this one can see on its overlay networks whether a
// hollow answers on port. It needs nothing configured: the peers come from
// Tailscale and makima when their commands answer, and from the host routes
// a mesh installs when they do not.
func (r *Registry) Scan(ctx context.Context, port int) []Found {
	cands := map[string]candidate{}
	add := func(c candidate) {
		if _, ok := cands[c.addr]; !ok {
			cands[c.addr] = c
		}
	}
	for _, c := range tailscalePeers(ctx) {
		add(c)
	}
	for _, c := range makimaPeers(ctx) {
		add(c)
	}
	for _, c := range routePeers(ctx) {
		add(c)
	}
	add(candidate{addr: "127.0.0.1", via: "local"})

	var (
		mu    sync.Mutex
		found []Found
		wg    sync.WaitGroup
		sem   = make(chan struct{}, 32)
	)
	for _, c := range cands {
		wg.Add(1)
		go func(c candidate) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			u := fmt.Sprintf("http://%s:%d", hostport(c.addr), port)
			pctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
			defer cancel()
			h, err := client.Hello(pctx, u)
			if err != nil {
				return
			}
			mu.Lock()
			found = append(found, Found{Name: h.Name, Version: h.Hollow, URL: u, Via: c.via, Peer: c.peer})
			mu.Unlock()
		}(c)
	}
	wg.Wait()

	known := map[string]bool{}
	for _, h := range r.List() {
		known[h.Name] = true
		for _, u := range h.URLs {
			known[u] = true
		}
	}
	for i := range found {
		found[i].Registered = known[found[i].Name] || known[found[i].URL]
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].Name != found[j].Name {
			return found[i].Name < found[j].Name
		}
		return viaRank(found[i].Via) < viaRank(found[j].Via)
	})
	return found
}

func viaRank(v string) int {
	switch v {
	case "makima":
		return 0
	case "tailscale":
		return 1
	case "route":
		return 2
	}
	return 3
}

func hostport(addr string) string {
	if ip := net.ParseIP(addr); ip != nil && ip.To4() == nil {
		return "[" + addr + "]"
	}
	return addr
}

func output(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout = &out
	err := cmd.Run()
	return out.Bytes(), err
}

func tailscaleBinary() string {
	if p, err := exec.LookPath("tailscale"); err == nil {
		return p
	}
	if runtime.GOOS == "darwin" {
		p := "/Applications/Tailscale.app/Contents/MacOS/Tailscale"
		if _, err := exec.LookPath(p); err == nil {
			return p
		}
	}
	return ""
}

func tailscalePeers(ctx context.Context) []candidate {
	bin := tailscaleBinary()
	if bin == "" {
		return nil
	}
	out, err := output(ctx, bin, "status", "--json")
	if err != nil {
		return nil
	}
	var st struct {
		Peer map[string]struct {
			HostName     string   `json:"HostName"`
			DNSName      string   `json:"DNSName"`
			TailscaleIPs []string `json:"TailscaleIPs"`
			Online       bool     `json:"Online"`
		} `json:"Peer"`
	}
	if json.Unmarshal(out, &st) != nil {
		return nil
	}
	var cs []candidate
	for _, p := range st.Peer {
		if !p.Online {
			continue
		}
		for _, ip := range p.TailscaleIPs {
			if net.ParseIP(ip).To4() != nil {
				cs = append(cs, candidate{addr: ip, via: "tailscale", peer: p.HostName})
			}
		}
	}
	return cs
}

// makima's status lists peers as "  NAME  ADDRESS  PATHS...". It needs the
// daemon's socket, which the person who started makima can read; when it
// cannot be read the routes below find the same peers without names.
var makimaLine = regexp.MustCompile(`^\s+(\S+)\s+(\d+\.\d+\.\d+\.\d+)\s`)

func makimaPeers(ctx context.Context) []candidate {
	if _, err := exec.LookPath("makima"); err != nil {
		return nil
	}
	out, err := output(ctx, "makima", "status")
	if err != nil {
		return nil
	}
	var cs []candidate
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		m := makimaLine.FindStringSubmatch(sc.Text())
		if m == nil || m[1] == "NAME" {
			continue
		}
		cs = append(cs, candidate{addr: m[2], via: "makima", peer: m[1]})
	}
	return cs
}

// routePeers is every single-address route through a point-to-point
// interface: the shape a mesh gives each peer it can reach.
func routePeers(ctx context.Context) []candidate {
	tunnels := map[string]bool{}
	if ifaces, err := net.Interfaces(); err == nil {
		for _, ifc := range ifaces {
			if ifc.Flags&net.FlagUp != 0 && ifc.Flags&net.FlagPointToPoint != 0 {
				tunnels[ifc.Name] = true
			}
		}
	}
	var own = map[string]bool{}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok {
				own[ipn.IP.String()] = true
			}
		}
	}
	var cs []candidate
	addIP := func(dst, iface string) {
		dst = strings.TrimSuffix(dst, "/32")
		ip := net.ParseIP(dst)
		if ip == nil || ip.To4() == nil || own[dst] || !tunnels[iface] {
			return
		}
		cs = append(cs, candidate{addr: dst, via: "route", peer: iface})
	}
	switch runtime.GOOS {
	case "darwin":
		out, err := output(ctx, "netstat", "-rn", "-f", "inet")
		if err != nil {
			return nil
		}
		sc := bufio.NewScanner(bytes.NewReader(out))
		for sc.Scan() {
			f := strings.Fields(sc.Text())
			if len(f) >= 4 {
				addIP(f[0], f[len(f)-1])
			}
		}
	case "linux":
		for _, table := range []string{"main", "52"} { // 52 is where Tailscale keeps its routes
			out, err := output(ctx, "ip", "-4", "route", "show", "table", table)
			if err != nil {
				continue
			}
			sc := bufio.NewScanner(bytes.NewReader(out))
			for sc.Scan() {
				f := strings.Fields(sc.Text())
				for i := 0; i+1 < len(f); i++ {
					if f[i] == "dev" {
						addIP(f[0], f[i+1])
					}
				}
			}
		}
	}
	return cs
}
