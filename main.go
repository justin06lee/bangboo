// Command bangboo is the bridge between an agent and the computers hollow
// runs: an MCP server a harness starts, and the same tools on the command
// line for anything that can run a program.
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/justin06lee/bangboo/desk"
	"github.com/justin06lee/bangboo/hosts"
	"github.com/justin06lee/bangboo/local"
	"github.com/justin06lee/bangboo/mcp"
	"github.com/justin06lee/bangboo/tools"
	"github.com/justin06lee/hollow/api"
	"github.com/justin06lee/hollow/client"
	"github.com/justin06lee/hollow/secrets"
)

var version = ""

func resolveVersion() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		if v := bi.Main.Version; v != "" && v != "(devel)" {
			return v
		}
		for _, s := range bi.Settings {
			if s.Key == "vcs.revision" && len(s.Value) >= 7 {
				return s.Value[:7]
			}
		}
	}
	return "dev"
}

const usage = `bangboo — computers for agents.

for a harness:
  bangboo mcp                          serve the tools over MCP on stdin/stdout

for anything that can run a program:
  bangboo tools [--json]               the tools, and what each takes
  bangboo call TOOL [ARGS]             run one: ARGS is JSON, "-" for JSON on stdin,
                                       or key=value pairs: values are JSON when they parse as JSON,
                                       numbers separated by commas are a list, anything else is text
      bangboo call desk_new name=research
      bangboo call browser_open url=example.com
      bangboo call computer action=left_click coordinate=640,400
      bangboo call shell command='ls -la'

hosts:
  bangboo host setup MACHINE           make a Linux machine a host over ssh: send it hollow, install
                                       it as a service, add it, build its image (again: upgrade it)
  bangboo host check MACHINE           can it be one? (changes nothing)
  bangboo host add CODE [--name N]     add a hollow host from its connect code
  bangboo host ls [--json]             the hosts, and whether each answers
  bangboo host rm NAME [--uninstall]   forget one; --uninstall also takes hollow off it
  bangboo host code NAME               print a host's connect code, e.g. for HOLLOW_CONNECT
  bangboo host scan [--json]           find hollows on your makima and Tailscale networks

for apps (Electron, websites, any language):
  bangboo gateway [--addr A] [--allow-origin O ...]
                                       HTTP and WebSocket: the tools, the desks, live views,
                                       and the <phaethon-desk> web component

you:
  bangboo view [DESK] [--host H] [--print]   watch desks live in your browser, and take one over
  bangboo local share|unshare|status|check   the desktop you are sitting at, as a desk agents can be
                                       given for a while (see "bangboo local")
  bangboo secret set NAME [flags]      store a login agents type as {{NAME}}; asks without echo
  bangboo secret ls | rm NAME | import FILE.csv
                                       see "bangboo secret" for the rest

  bangboo status                       hosts and desks at a glance
  bangboo version

Hosts live in ` + "`~/.config/bangboo/hosts.json`" + ` (BANGBOO_HOME moves it). On the command
line the current desk is remembered between calls; BANGBOO_DESK overrides it.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	version = resolveVersion()
	client.UserAgent = "bangboo/" + version

	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	args := os.Args[2:]
	var err error
	switch os.Args[1] {
	case "mcp", "serve":
		err = cmdMCP(ctx)
	case "tools":
		err = cmdTools(args)
	case "call", "run":
		err = cmdCall(ctx, args)
	case "host", "hosts":
		err = cmdHost(ctx, args)
	case "status":
		err = cmdStatus(ctx)
	case "view", "watch":
		err = cmdView(ctx, args)
	case "gateway":
		err = cmdGateway(ctx, args)
	case "secret", "secrets", "vault":
		err = cmdSecret(ctx, args)
	case "local":
		err = cmdLocal(args)
	case "version", "-v", "--version":
		fmt.Println("bangboo", version)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "bangboo: unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(2)
	}
	if err != nil {
		var ce callError
		if errors.As(err, &ce) {
			os.Exit(1)
		}
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(os.Stderr, "bangboo:", err)
		}
		os.Exit(1)
	}
}

type callError struct{}

func (callError) Error() string { return "the tool reported an error" }

func registry() (*hosts.Registry, error) { return hosts.Load() }

func cmdMCP(ctx context.Context) error {
	reg, err := registry()
	if err != nil {
		return err
	}
	// stdout is the protocol; anything else goes to stderr, which harnesses
	// keep as the server's log.
	s := tools.NewSession(reg, "")
	return mcp.New(s, "bangboo", version).Serve(ctx, os.Stdin, os.Stdout)
}

func cmdTools(args []string) error {
	fs := flag.NewFlagSet("tools", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print each tool's full schema")
	if err := fs.Parse(args); err != nil {
		return err
	}
	reg, err := registry()
	if err != nil {
		return err
	}
	list := tools.NewSession(reg, "").Tools()
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(list)
	}
	fmt.Println(tools.Instructions)
	fmt.Println()
	for _, t := range list {
		props, _ := t.InputSchema["properties"].(map[string]any)
		var names []string
		for k := range props {
			names = append(names, k)
		}
		sortStrings(names)
		fmt.Printf("%s(%s)\n    %s\n\n", t.Name, strings.Join(names, ", "), t.Description)
	}
	return nil
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

var numberList = regexp.MustCompile(`^-?[0-9.]+(,-?[0-9.]+)+$`)

// parseArgs turns the words after a tool's name into its JSON arguments.
func parseArgs(words []string) (json.RawMessage, error) {
	if len(words) == 0 {
		return json.RawMessage("{}"), nil
	}
	if len(words) == 1 && words[0] == "-" {
		b, err := io.ReadAll(os.Stdin)
		return json.RawMessage(b), err
	}
	if len(words) == 1 && strings.HasPrefix(strings.TrimSpace(words[0]), "{") {
		return json.RawMessage(words[0]), nil
	}
	m := map[string]any{}
	for _, w := range words {
		k, v, ok := strings.Cut(w, "=")
		if !ok {
			return nil, fmt.Errorf("%q: arguments are key=value, or one JSON object", w)
		}
		var parsed any
		switch {
		case numberList.MatchString(v):
			// coordinate=640,400 — brackets would be a glob to zsh.
			var nums []float64
			for _, f := range strings.Split(v, ",") {
				n, _ := strconv.ParseFloat(f, 64)
				nums = append(nums, n)
			}
			m[k] = nums
		case json.Unmarshal([]byte(v), &parsed) == nil:
			m[k] = parsed
		default:
			m[k] = v
		}
	}
	return json.Marshal(m)
}

func cmdCall(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("call", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print the whole result as JSON, images included")
	desk := fs.String("desk", "", "act on this desk instead of the current one")
	var words []string
	// Flags may sit anywhere; everything else is the tool and its arguments.
	for _, a := range args {
		switch {
		case a == "--json" || a == "-json":
			*asJSON = true
		case strings.HasPrefix(a, "--desk=") || strings.HasPrefix(a, "-desk="):
			*desk = a[strings.Index(a, "=")+1:]
		default:
			words = append(words, a)
		}
	}
	if len(words) == 0 {
		return errors.New("usage: bangboo call TOOL [ARGS]; bangboo tools lists them")
	}
	name := words[0]
	raw, err := parseArgs(words[1:])
	if err != nil {
		return err
	}
	if *desk != "" {
		var m map[string]any
		if json.Unmarshal(raw, &m) == nil {
			m["desk"] = *desk
			raw, _ = json.Marshal(m)
		}
	}
	reg, err := registry()
	if err != nil {
		return err
	}
	s := tools.NewSession(reg, filepath.Join(hosts.Dir(), "current"))
	res := s.Call(ctx, name, raw)
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(res); err != nil {
			return err
		}
	} else {
		for _, c := range res.Content {
			switch c.Type {
			case "text":
				fmt.Println(c.Text)
			case "image":
				path, err := saveImage(c)
				if err != nil {
					return err
				}
				fmt.Printf("[screenshot: %s]\n", path)
			}
		}
	}
	if res.IsError {
		return callError{}
	}
	return nil
}

func saveImage(c tools.Content) (string, error) {
	data, err := base64.StdEncoding.DecodeString(c.Data)
	if err != nil {
		return "", err
	}
	ext := ".png"
	if strings.Contains(c.MIMEType, "jpeg") {
		ext = ".jpg"
	}
	dir := filepath.Join(os.TempDir(), "bangboo", "shots")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, time.Now().Format("20060102-150405.000")+ext)
	return path, os.WriteFile(path, data, 0o644)
}

func cmdHost(ctx context.Context, args []string) error {
	if len(args) == 0 {
		args = []string{"ls"}
	}
	reg, err := registry()
	if err != nil {
		return err
	}
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("host add", flag.ContinueOnError)
		name := fs.String("name", "", "what to call it (default: the name in the code)")
		quiet := fs.Bool("quiet", false, "print nothing on success")
		var pos []string
		rest := args[1:]
		for len(rest) > 0 {
			if err := fs.Parse(rest); err != nil {
				return err
			}
			if fs.NArg() == 0 {
				break
			}
			pos = append(pos, fs.Arg(0))
			rest = fs.Args()[1:]
		}
		if len(pos) != 1 {
			return errors.New("usage: bangboo host add CODE [--name NAME]   (the code comes from `hollow connect` on a VM host, or `bangboo local serve` on a machine whose desktop you want)")
		}
		h, err := reg.Add(pos[0], *name)
		if err != nil {
			return err
		}
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		base, rerr := reg.Reach(cctx, h.Name)
		if *quiet {
			return rerr
		}
		if rerr != nil {
			fmt.Printf("added %s, but it does not answer yet: %v\n", h.Name, rerr)
			return nil
		}
		fmt.Printf("added %s — answering at %s\n", h.Name, base)
		return nil
	case "code":
		if len(args) != 2 {
			return errors.New("usage: bangboo host code NAME")
		}
		h, ok := reg.Get(args[1])
		if !ok {
			return fmt.Errorf("no host called %q", args[1])
		}
		fmt.Println(client.Connect{URLs: h.URLs, Token: h.Token, Name: h.Name}.Encode())
		return nil
	case "rm", "remove":
		return hostRemove(ctx, reg, args[1:])
	case "setup":
		return hostSetup(ctx, reg, args[1:])
	case "check":
		return hostCheck(ctx, reg, args[1:])
	case "ls", "list":
		return hostList(ctx, reg, len(args) > 1 && strings.TrimLeft(args[1], "-") == "json")
	case "scan", "discover":
		fs := flag.NewFlagSet("host scan", flag.ContinueOnError)
		asJSON := fs.Bool("json", false, "print JSON")
		port := fs.Int("port", api.DefaultPort, "the port hollow listens on")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		found := reg.Scan(ctx, *port)
		if *asJSON {
			if found == nil {
				found = []hosts.Found{}
			}
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(found)
		}
		if len(found) == 0 {
			fmt.Println("no hollow answers on any machine this one can see over makima or Tailscale")
			return nil
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tVERSION\tURL\tVIA\tADDED")
		for _, f := range found {
			added := "no"
			if f.Registered {
				added = "yes"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", f.Name, f.Version, f.URL, f.Via, added)
		}
		tw.Flush()
		fmt.Println("\nto add one, get its connect code on that machine (hollow connect), or let phaethon do it: phaethon host add NAME")
		return nil
	}
	return fmt.Errorf("unknown host command %q: setup, check, add, ls, rm, scan or code", args[0])
}

type hostRow struct {
	Name    string      `json:"name"`
	URLs    []string    `json:"urls"`
	Reach   string      `json:"reachable_at,omitempty"`
	Error   string      `json:"error,omitempty"`
	Version string      `json:"version,omitempty"`
	Backend string      `json:"backend,omitempty"` // "desktop" for another machine's desktop (bangboo local serve)
	SSH     string      `json:"ssh,omitempty"`     // how bangboo set it up, for upgrading it (host setup)
	FreeMB  int         `json:"free_mb,omitempty"`
	Desks   int         `json:"desks"`
	Images  []api.Image `json:"images,omitempty"`
}

func hostList(ctx context.Context, reg *hosts.Registry, asJSON bool) error {
	list := reg.List()
	rows := make([]hostRow, len(list))
	done := make(chan struct{}, len(list))
	for i, h := range list {
		go func(i int, h hosts.Host) {
			defer func() { done <- struct{}{} }()
			r := hostRow{Name: h.Name, URLs: h.URLs, SSH: h.SSH}
			c, err := reg.Client(h.Name)
			if err == nil {
				cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				var st api.Status
				if st, err = c.Status(cctx); err == nil {
					r.Reach, _ = c.Reachable(cctx)
					r.Version, r.Backend, r.FreeMB, r.Desks, r.Images = st.Version, st.Backend, st.FreeMB, st.Desks, st.Images
				}
			}
			if err != nil {
				r.Error = err.Error()
			}
			rows[i] = r
		}(i, h)
	}
	for range list {
		<-done
	}
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(rows)
	}
	if len(rows) == 0 {
		fmt.Println("no hosts yet: bangboo host add CODE, or phaethon host add MACHINE")
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "HOST\tANSWERING AT\tVERSION\tFREE\tDESKS\tIMAGES")
	for _, r := range rows {
		if r.Error != "" {
			fmt.Fprintf(tw, "%s\t-\t-\t-\t-\t%s\n", r.Name, r.Error)
			continue
		}
		if r.Backend == desk.DesktopBackend {
			fmt.Fprintf(tw, "%s\t%s\t%s\t-\t%d\ta desktop: %s/%s\n", r.Name, r.Reach, r.Version, r.Desks, r.Name, local.ID)
			continue
		}
		var imgs []string
		for _, img := range r.Images {
			s := img.OS + " " + img.State
			if img.Outdated {
				s += " (outdated)"
			}
			imgs = append(imgs, s)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%.1f GB\t%d\t%s\n", r.Name, r.Reach, r.Version, float64(r.FreeMB)/1024, r.Desks, strings.Join(imgs, ", "))
	}
	return tw.Flush()
}

func cmdStatus(ctx context.Context) error {
	reg, err := registry()
	if err != nil {
		return err
	}
	if err := hostList(ctx, reg, false); err != nil {
		return err
	}
	if len(reg.List()) == 0 {
		return nil
	}
	fmt.Println()
	res := tools.NewSession(reg, filepath.Join(hosts.Dir(), "current")).Call(ctx, "desk_list", nil)
	for _, c := range res.Content {
		fmt.Println(c.Text)
	}
	return nil
}

// cmdSecret fills the vaults of the hosts bangboo knows: every one of them,
// unless --host names one, so a login works whichever host a desk is on.
func cmdSecret(ctx context.Context, args []string) error {
	reg, err := registry()
	if err != nil {
		return err
	}
	return secrets.Main(ctx, secrets.Env{
		Prog:     "bangboo",
		HostFlag: true,
		Hosts: func(ctx context.Context, name string) ([]secrets.Host, error) {
			var names []string
			if name != "" {
				if _, ok := reg.Get(name); !ok {
					return nil, fmt.Errorf("no host called %q", name)
				}
				names = []string{name}
			} else {
				for _, h := range reg.List() {
					names = append(names, h.Name)
				}
			}
			if len(names) == 0 {
				return nil, errors.New("bangboo knows no hosts yet: bangboo host add CODE, or phaethon host add MACHINE")
			}
			var out []secrets.Host
			for _, n := range names {
				c, err := reg.Client(n)
				if err != nil {
					return nil, err
				}
				out = append(out, secrets.Host{Name: n, Client: c})
			}
			return out, nil
		},
	}, args)
}

// cmdView opens the live view: of one desk, or of every desk on a host.
func cmdView(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("view", flag.ContinueOnError)
	host := fs.String("host", "", "the host, when there is more than one")
	printOnly := fs.Bool("print", false, "print the link instead of opening it")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: bangboo view [DESK] [--host H] [--print]\n\nOpens the live view in your browser: every desk on the host, or one desk (host/id,\nan id, or a name). Click into a desk's screen to take it over; agents wait until\nyou hand it back.\n\n\"bangboo view local\" shows the desktop you are sitting at, until you press Ctrl-C.")
		fs.PrintDefaults()
	}
	var pos []string
	rest := args
	for {
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		rest = fs.Args()[1:]
	}
	if len(pos) > 1 {
		fs.Usage()
		return flag.ErrHelp
	}
	if len(pos) == 1 && (pos[0] == "local" || pos[0] == "local/desktop") {
		return viewLocal(ctx, *printOnly)
	}
	reg, err := registry()
	if err != nil {
		return err
	}
	type pick struct{ host, desk string }
	var picks []pick
	switch {
	case len(pos) == 1 && strings.Contains(pos[0], "/"):
		h, d, _ := strings.Cut(pos[0], "/")
		picks = []pick{{h, d}}
	case len(pos) == 1:
		for _, h := range reg.List() {
			if *host != "" && h.Name != *host {
				continue
			}
			c, err := reg.Client(h.Name)
			if err != nil {
				continue
			}
			if d, err := c.Desk(ctx, pos[0]); err == nil {
				picks = append(picks, pick{h.Name, d.ID})
			}
		}
		if len(picks) == 0 {
			return fmt.Errorf("no desk %q on any host", pos[0])
		}
		if len(picks) > 1 {
			return fmt.Errorf("%q is on more than one host; say which, as host/id", pos[0])
		}
	case *host != "":
		picks = []pick{{*host, ""}}
	default:
		for _, h := range reg.List() {
			picks = append(picks, pick{h.Name, ""})
		}
		if len(picks) == 0 {
			return errors.New("bangboo knows no hosts yet: bangboo host add CODE, or phaethon host add MACHINE")
		}
	}
	for _, p := range picks {
		c, err := reg.Client(p.host)
		if err != nil {
			return err
		}
		// Another machine's desktop has no viewer of its own: it is shown
		// through a gateway here, as this machine's is.
		if st, err := c.Status(ctx); err == nil && st.Backend == desk.DesktopBackend {
			handle := p.host + "/" + local.ID
			if len(picks) > 1 {
				fmt.Printf("%s is a desktop: bangboo view %s\n", p.host, handle)
				continue
			}
			return viewThrough(ctx, handle, handle, *printOnly)
		}
		u, err := c.ViewURL(ctx, p.desk)
		if err != nil {
			return fmt.Errorf("%s: %w", p.host, err)
		}
		if *printOnly || !openBrowser(u) {
			fmt.Println(u)
		} else {
			what := "every desk on " + p.host
			if p.desk != "" {
				what = p.host + "/" + p.desk
			}
			fmt.Printf("opened the live view of %s\n", what)
		}
	}
	if *printOnly {
		fmt.Fprintln(os.Stderr, "each link opens once, within 15 minutes, on a machine that reaches the host")
	}
	return nil
}

// openBrowser opens a URL in this machine's browser, when it has one.
func openBrowser(u string) bool {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", u)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	default:
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return false
		}
		cmd = exec.Command("xdg-open", u)
	}
	return cmd.Start() == nil
}
