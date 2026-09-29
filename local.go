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
	"runtime"
	"strings"
	"time"

	"github.com/justin06lee/bangboo/internal/gateway"
	"github.com/justin06lee/bangboo/internal/local"
)

const localUsage = `bangboo local — the desktop you are sitting at, as a desk

  bangboo local share [--for 1h] [--shell] [--files]
                        let agents use this desktop for a while: the screen,
                        pointer and keyboard; --shell adds commands, --files adds files
  bangboo local unshare take it back
  bangboo local status  what is shared, and whether a person has the desk
  bangboo local check   take one frame and read the pointer, to see that it works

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

	u, err := mintLocalLink(ctx, ln.Addr().String(), token)
	if err != nil {
		stop()
		<-served
		return err
	}
	if printOnly || !openBrowser(u) {
		fmt.Println(u)
	} else {
		fmt.Println("opened your desktop in the browser")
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

// mintLocalLink asks a gateway for a link to the local desk that lasts the
// session, using the master token only on this machine's loopback.
func mintLocalLink(ctx context.Context, addr, token string) (string, error) {
	body, _ := json.Marshal(map[string]any{"desk": "local", "ttl_s": 12 * 3600})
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
		return "", fmt.Errorf("the desktop cannot be viewed: %s", orStatus(out.Error, res.Status))
	}
	return out.URL, nil
}

func orStatus(msg, status string) string {
	if msg != "" {
		return msg
	}
	return status
}
