package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strings"

	"github.com/justin06lee/bangboo/gateway"
)

// cmdGateway serves bangboo over HTTP and WebSocket, for apps that are not a
// harness: an Electron shell, a website, a program in any language.
func cmdGateway(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("gateway", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:7077", "where to listen")
	unsafeBind := fs.Bool("unsafe-bind", false, "listen on a non-loopback address (anyone who reaches it and holds the token can drive your desks)")
	embedded := fs.Bool("embedded", false, "for an app that starts the gateway itself: a free loopback port unless --addr says otherwise, a fresh master token kept in memory only, one JSON line on stdout when ready, and a stop when stdin closes")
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
		fmt.Fprintln(os.Stderr, "usage: bangboo gateway [--addr 127.0.0.1:7077] [--allow-origin ORIGIN ...] [--unsafe-bind] [--embedded]\n\n"+
			"Serves the tools, the desks and a live view of each over HTTP and WebSocket, and the\n"+
			"<phaethon-desk> web component. The master token is in "+gateway.TokenPath()+",\n"+
			"except with --embedded, where the app that started the gateway is told it and no one else is.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		fs.Usage()
		return flag.ErrHelp
	}
	if *embedded && !flagSet(fs, "addr") {
		*addr = "127.0.0.1:0"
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
	var token string
	if *embedded {
		token, err = gateway.NewToken()
	} else {
		token, err = gateway.LoadToken()
	}
	if err != nil {
		return err
	}
	s, err := gateway.New(gateway.Config{
		Addr: *addr, UnsafeBind: *unsafeBind, Registry: reg, Token: token, AllowOrigins: origins,
		Version: version, Logf: log.New(os.Stderr, "gateway: ", log.LstdFlags).Printf,
	})
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}

	base := "http://" + ln.Addr().String()
	if *embedded {
		// The app reads this one line, and stops the gateway by closing its
		// stdin — which happens by itself when the app goes, however it goes.
		ctx = lifeline(ctx)
		if err := readyLine(map[string]any{
			"url": base, "token": token, "component": base + "/embed/phaethon-desk.js",
			"version": version, "pid": os.Getpid(),
		}); err != nil {
			return err
		}
		return s.Serve(ctx, ln)
	}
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

// flagSet is whether a flag was given, rather than left at its default.
func flagSet(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) { set = set || f.Name == name })
	return set
}

// lifeline is ctx, ended when stdin closes: an app that starts bangboo with a
// pipe for stdin stops it by closing the pipe, and the pipe closes by itself
// when the app exits or crashes, so no bangboo outlives the app that wanted it.
func lifeline(ctx context.Context) context.Context {
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		cancel()
	}()
	return ctx
}

// readyLine is the one line an app waits for on stdout: JSON, then newline.
// Everything for people goes to stderr.
func readyLine(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(append(b, '\n'))
	return err
}
