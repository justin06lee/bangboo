package gateway_test

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/justin06lee/bangboo/gateway"
	"github.com/justin06lee/bangboo/hosts"
)

// A program that holds the gateway itself: desks for its own pages, and a
// token for one of them. Its pages load the player from the gateway, or the
// <phaethon-desk> element from @phaethon/sdk.
func Example() {
	ctx := context.Background()
	reg, err := hosts.Load() // the hosts bangboo knows: ~/.config/bangboo/hosts.json
	if err != nil {
		log.Fatal(err)
	}
	token, err := gateway.NewToken() // held in memory: this program is the only one that needs it
	if err != nil {
		log.Fatal(err)
	}
	gw, err := gateway.New(gateway.Config{Registry: reg, Token: token})
	if err != nil {
		log.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	go func() { _ = gw.Serve(ctx, ln) }()

	// A page may watch this machine's desktop for ten minutes, and not touch it.
	emb, err := gw.Embed(ctx, "local", 10*time.Minute, true)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("http://%s/embed/desk?%s\n", ln.Addr(), emb.Query())
}

// The desktop of every machine on a mesh, in one gateway: each machine
// serves its own (ExampleNewHost), and this one adds them as hosts it keeps
// in memory, as it finds them. Their desks are then NAME/desktop.
func Example_peers() {
	reg, err := hosts.Open("") // a registry that keeps nothing on disk
	if err != nil {
		log.Fatal(err)
	}
	// reg.Transport = meshTransport  // when the mesh is a userspace netstack
	for name, url := range map[string]string{"studio": "http://10.77.0.9:7078", "laptop": "http://10.77.0.4:7078"} {
		// A peer that trusts the mesh needs no token; one that does not
		// gives its code to hosts.Registry.Add instead.
		if err := reg.Put(hosts.Host{Name: name, URLs: []string{url}, Temporary: true}); err != nil {
			log.Fatal(err)
		}
	}
	token, _ := gateway.NewToken()
	gw, err := gateway.New(gateway.Config{Registry: reg, Token: token})
	if err != nil {
		log.Fatal(err)
	}
	_ = gw // serve it, and mint tokens for "studio/desktop" and "laptop/desktop"
}

// This machine's desktop, served to the machines on a makima mesh, which
// proves who each one is, so they need no token; anyone else needs the code.
func ExampleNewHost() {
	trust, err := gateway.TrustNetworks("10.77.0.0/16")
	if err != nil {
		log.Fatal(err)
	}
	token, err := gateway.HostToken(false) // kept in bangboo's state, so codes stay good
	if err != nil {
		log.Fatal(err)
	}
	h, err := gateway.NewHost(gateway.HostConfig{Token: token, Trust: trust})
	if err != nil {
		log.Fatal(err)
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	ls, err := gateway.Listen(srv, nil, 7078, true, nil) // loopback and every mesh address
	if err != nil {
		log.Fatal(err)
	}
	defer ls.Close()
	fmt.Println("bangboo host add", h.Connect(gateway.URLs(7078, nil)))
}
