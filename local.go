package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/justin06lee/bangboo/gateway"
	"github.com/justin06lee/bangboo/local"
)

const localUsage = `bangboo local — the desktop you are sitting at, as a desk

  bangboo local share [--for 1h] [--shell] [--files]
                        let agents use this desktop for a while: the screen,
                        pointer and keyboard; --shell adds commands, --files adds files
  bangboo local unshare take it back
  bangboo local status  what is shared, and whether a person has the desk
  bangboo local check   take one frame and read the pointer, to see that it works
  bangboo local serve [--trust CIDR] [--view-only] [--port 7078]
                        serve this desktop to your other machines, on loopback and
                        your mesh (makima, Tailscale): it prints a code, and
                        'bangboo host add CODE' there makes it NAME/desktop

You always have it: 'bangboo view local' shows it live in a browser and lets you
click around in it. To put it in another app, run 'bangboo gateway' and embed
desk "local".
Agents only get it through 'share', for as long as you say, and never while
you are using it. Sharing is consent, not a sandbox: an agent that can see the
screen and use the keyboard can open a terminal.
`

func cmdLocal(args []string) error {
	if len(args) == 0 {
		fmt.Print(localUsage)
		return nil
	}
	switch args[0] {
	case "share":
		return localShare(args[1:])
	case "unshare":
		if err := local.Unshare(); err != nil {
			return err
		}
		fmt.Println("this desktop is no longer shared with agents")
		return nil
	case "status":
		return localStatus()
	case "check":
		return localCheck()
	case "serve":
		return localServe(args[1:])
	case "help", "-h", "--help":
		fmt.Print(localUsage)
		return nil
	}
	return fmt.Errorf("bangboo local: unknown command %q\n\n%s", args[0], localUsage)
}

func localShare(args []string) error {
	fs := flag.NewFlagSet("local share", flag.ContinueOnError)
	forD := fs.Duration("for", time.Hour, "how long to share it (at most 24h)")
	shell := fs.Bool("shell", false, "also let agents run commands as you")
	files := fs.Bool("files", false, "also let agents read and write your files")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("local share: unexpected %q", fs.Arg(0))
	}
	if *forD <= 0 || *forD > 24*time.Hour {
		return errors.New("--for has to be between a minute and 24h")
	}
	sh := local.Share{Until: time.Now().Add(*forD), Shell: *shell, Files: *files}
	if err := local.SaveShare(sh); err != nil {
		return err
	}
	fmt.Printf("shared with agents until %s: %s\n", sh.Until.Format("15:04"), shareWhat(sh))
	if err := usable(); err != nil {
		fmt.Printf("\nbut it will not work yet: %v\n", err)
	}
	fmt.Println("take it back any time with `bangboo local unshare`; agents wait while you are using it")
	return nil
}

// localServe serves this machine's desktop to other machines, as a host
// another bangboo adds with a connect code. Whoever adds it has the desktop
// as you do, so the code is as private as a password.
func localServe(args []string) error {
	fs := flag.NewFlagSet("local serve", flag.ContinueOnError)
	port := fs.Int("port", 7078, "the port, on loopback and every mesh address")
	var fixed, trusted, names []string
	fs.Func("addr", "listen on this host:port instead of loopback and the mesh (repeat for more)", func(v string) error {
		fixed = append(fixed, v)
		return nil
	})
	fs.Func("trust", "a network (CIDR) whose machines get in without the token, because the network proves who they are: 10.77.0.0/16 for makima, 100.64.0.0/10 for Tailscale (repeat for more)", func(v string) error {
		trusted = append(trusted, strings.Split(v, ",")...)
		return nil
	})
	fs.Func("trust-name", "a host name trusted machines may reach this desktop by, such as studio.makima (repeat for more)", func(v string) error {
		names = append(names, v)
		return nil
	})
	name := fs.String("name", "", "what the desktop calls itself (default: this machine's name)")
	viewOnly := fs.Bool("view-only", false, "serve the screen only: no input, commands, files or clipboard, for anyone")
	newToken := fs.Bool("new-token", false, "make a new token, turning away every machine that added the old one")
	embedded := fs.Bool("embedded", false, "for an app that starts it: one JSON line on stdout when ready, and a stop when stdin closes")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("local serve: unexpected %q", fs.Arg(0))
	}
	if *port < 1 || *port > 65535 {
		return errors.New("--port has to be a port number")
	}
	token, err := gateway.HostToken(*newToken)
	if err != nil {
		return err
	}
	cfg := gateway.HostConfig{Name: *name, Token: token, Names: names, ViewOnly: *viewOnly, Version: version,
		Logf: log.New(os.Stderr, "local serve: ", log.LstdFlags).Printf}
	if len(trusted) > 0 {
		if cfg.Trust, err = gateway.TrustNetworks(trusted...); err != nil {
			return err
		}
	}
	auto := len(fixed) == 0
	var ls *gateway.Listeners
	cfg.URLs = func() []string { return serveURLs(*port, ls.Bound(), auto) }
	h, err := gateway.NewHost(cfg)
	if err != nil {
		return err
	}
	if err := usable(); err != nil {
		fmt.Fprintf(os.Stderr, "warning: this desktop cannot be driven from here yet: %v\n", err)
	}

	base, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second,
		BaseContext: func(net.Listener) context.Context { return base }}
	ls, err = gateway.Listen(srv, fixed, *port, auto, cfg.Logf)
	if err != nil {
		return err
	}
	defer ls.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	urls := serveURLs(*port, ls.Bound(), auto)
	code := h.Connect(urls)
	if *embedded {
		ctx = lifeline(ctx)
		if err := readyLine(map[string]any{"name": h.Name(), "code": code, "urls": urls, "listening": ls.Bound(),
			"view_only": *viewOnly, "trust": trusted, "version": version, "pid": os.Getpid()}); err != nil {
			return err
		}
	} else {
		fmt.Printf("serving %s's desktop on %s\n", h.Name(), strings.Join(ls.Bound(), ", "))
		if len(trusted) > 0 {
			fmt.Printf("  trusted networks  %s (no token needed from there)\n", strings.Join(trusted, ", "))
		}
		if *viewOnly {
			fmt.Println("  view-only         the screen, and nothing else")
		}
		fmt.Printf("\non another machine, add it with:\n\n  bangboo host add %s\n\n", code)
		fmt.Printf("It is then %s/desktop there. Whoever has this code has your desktop as you do;\n"+
			"`bangboo local serve --new-token` turns away everyone who has the old one. Agents there\n"+
			"get it only while you share it here (bangboo local share).\n", h.Name())
	}

	select {
	case <-ctx.Done():
	case err = <-ls.Err():
	}
	sctx, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	_ = srv.Shutdown(sctx)
	cancel()
	h.Wait(6 * time.Second)
	return err
}

// serveURLs is where another machine reaches a served desktop: loopback and
// the mesh on port, or exactly the addresses bound (so --addr :0 says the
// port it got), with an address on every interface named as the mesh and
// loopback on its port.
func serveURLs(port int, bound []string, auto bool) []string {
	if auto {
		return gateway.URLs(port, nil)
	}
	var out []string
	seen := map[string]bool{}
	for _, a := range bound {
		h, p, err := net.SplitHostPort(a)
		if err != nil {
			continue
		}
		var us []string
		if ip := net.ParseIP(h); h == "" || (ip != nil && ip.IsUnspecified()) {
			n, _ := strconv.Atoi(p)
			us = gateway.URLs(n, nil)
		} else {
			us = []string{"http://" + net.JoinHostPort(h, p)}
		}
		for _, u := range us {
			if !seen[u] {
				seen[u] = true
				out = append(out, u)
			}
		}
	}
	return out
}

func shareWhat(sh local.Share) string {
	parts := []string{"the screen, pointer and keyboard"}
	if sh.Shell {
		parts = append(parts, "commands")
	}
	if sh.Files {
		parts = append(parts, "files")
	}
	return strings.Join(parts, ", ")
}

func localStatus() error {
	sh, ok := local.LoadShare()
	if !ok {
		fmt.Println("not shared: agents cannot use this desktop (`bangboo local share`)")
	} else {
		fmt.Printf("shared until %s (%s left): %s\n", sh.Until.Format("15:04"), time.Until(sh.Until).Round(time.Second), shareWhat(sh))
	}
	if local.PersonHasIt() {
		fmt.Println("a person is using it now: agents wait")
	}
	d, err := local.Open(local.Person)
	if err != nil {
		fmt.Printf("this machine: not drivable — %v\n", err)
		return nil
	}
	w, h, err := d.Size()
	if err != nil {
		fmt.Printf("this machine (%s): cannot read the screen — %v\n", runtime.GOOS, err)
		return nil
	}
	fmt.Printf("this machine (%s): %dx%d\n", runtime.GOOS, w, h)
	return nil
}

func usable() error {
	d, err := local.Open(local.Person)
	if err != nil {
		return err
	}
	if _, err := d.Capture(false); err != nil {
		return err
	}
	return nil
}

func localCheck() error {
	d, err := local.Open(local.Person)
	if err != nil {
		return err
	}
	w, h, err := d.Size()
	if err != nil {
		return err
	}
	start := time.Now()
	img, err := d.Capture(true)
	if err != nil {
		return err
	}
	took := time.Since(start).Round(time.Millisecond)
	b := img.Bounds()
	fmt.Printf("screen %dx%d, frame %dx%d in %s\n", w, h, b.Dx(), b.Dy(), took)
	cur, err := d.Cursor(context.Background())
	if err != nil {
		return fmt.Errorf("the screen works but the pointer cannot be read: %w", err)
	}
	fmt.Printf("pointer at (%d, %d)\n", cur.X, cur.Y)
	return nil
}

// viewLocal shows this machine's own desktop live, in a browser: a gateway on
// a free loopback port for as long as the command runs, and one link into it.
// The person running it is the person at the desk, so the link needs no share.
func viewLocal(ctx context.Context, printOnly bool) error {
	if _, err := local.Open(local.Person); err != nil {
		return err
	}
	return viewThrough(ctx, "local", "your desktop", printOnly)
}

// viewThrough shows one desk live through a gateway of its own, on a free
// loopback port for as long as the command runs: for the desks that have no
// viewer of their own to link to — this machine's desktop, and another
// machine's, served with bangboo local serve.
func viewThrough(ctx context.Context, deskRef, what string, printOnly bool) error {
	reg, err := registry()
	if err != nil {
		return err
	}
	token, err := gateway.LoadToken()
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	srv, err := gateway.New(gateway.Config{
		Addr: ln.Addr().String(), Registry: reg, Token: token,
		Logf: log.New(os.Stderr, "view: ", log.LstdFlags).Printf,
	})
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ctx, ln) }()

	u, err := mintLink(ctx, ln.Addr().String(), token, deskRef)
	if err != nil {
		stop()
		<-served
		return err
	}
	if printOnly || !openBrowser(u) {
		fmt.Println(u)
	} else {
		fmt.Printf("opened %s in the browser\n", what)
	}
	fmt.Println("click into the screen to take it over; Ctrl-C here ends the view")
	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}
	<-served
	return nil
}

// mintLink asks a gateway for a link to a desk that lasts the session, using
// the master token only on this machine's loopback.
func mintLink(ctx context.Context, addr, token, deskRef string) (string, error) {
	body, _ := json.Marshal(map[string]any{"desk": deskRef, "ttl_s": 12 * 3600})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/v1/embed", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var out struct {
		URL   string `json:"url"`
		Error string `json:"error"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return "", err
	}
	if res.StatusCode != http.StatusOK || out.URL == "" {
		return "", fmt.Errorf("%s cannot be viewed: %s", deskRef, orStatus(out.Error, res.Status))
	}
	return out.URL, nil
}

func orStatus(msg, status string) string {
	if msg != "" {
		return msg
	}
	return status
}
