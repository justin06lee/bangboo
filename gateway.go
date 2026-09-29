package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"strings"

	"github.com/justin06lee/bangboo/internal/gateway"
)

// cmdGateway serves bangboo over HTTP and WebSocket, for apps that are not a
// harness: an Electron shell, a website, a program in any language.
func cmdGateway(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("gateway", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:7077", "where to listen")
	unsafeBind := fs.Bool("unsafe-bind", false, "listen on a non-loopback address (anyone who reaches it and holds the token can drive your desks)")
	var origins []string
	fs.Func("allow-origin", "a page origin (scheme://host[:port]) that may call the API and embed the player; repeat for more", func(v string) error {
		for _, o := range strings.Split(v, ",") {
			if o = strings.TrimSpace(o); o != "" {
				origins = append(origins, o)
			}
		}
		return nil
	})
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: bangboo gateway [--addr 127.0.0.1:7077] [--allow-origin ORIGIN ...] [--unsafe-bind]\n\n"+
			"Serves the tools, the desks and a live view of each over HTTP and WebSocket, and the\n"+
			"<phaethon-desk> web component. The master token is in "+gateway.TokenPath()+".")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		fs.Usage()
		return flag.ErrHelp
	}

	loopback, err := gateway.CheckBind(*addr)
	if err != nil {
		return err
	}
	if !loopback {
		if !*unsafeBind {
			return fmt.Errorf("--addr %s is not a loopback address, so anything that reaches it could try the token. Use 127.0.0.1, or pass --unsafe-bind if you mean it", *addr)
		}
		fmt.Fprintf(os.Stderr, "WARNING: the gateway is listening on %s, not on loopback only. Anyone who can reach that address and holds\n"+
			"the master token can run commands on your desks and use the desktop of this machine. Traffic is plain HTTP.\n", *addr)
	}

	reg, err := registry()
	if err != nil {
		return err
	}
	token, err := gateway.LoadToken()
	if err != nil {
		return err
	}
	s, err := gateway.New(gateway.Config{
		Addr: *addr, UnsafeBind: *unsafeBind, Registry: reg, Token: token, AllowOrigins: origins,
		Logf: log.New(os.Stderr, "gateway: ", log.LstdFlags).Printf,
	})
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}

	base := "http://" + ln.Addr().String()
	fmt.Printf("bangboo gateway listening on %s\n", base)
	fmt.Printf("  master token   %s  (read it from a backend, never put it in a page or a URL)\n", gateway.TokenPath())
	fmt.Printf("  component      %s/embed/phaethon-desk.js\n", base)
	if len(origins) > 0 {
		fmt.Printf("  allowed pages  %s\n", strings.Join(origins, ", "))
	} else {
		fmt.Println("  allowed pages  only the gateway's own (--allow-origin lets others call it and embed the player)")
	}
	if err := s.Serve(ctx, ln); err != nil {
		return err
	}
	fmt.Println("bangboo gateway stopped")
	return nil
}
