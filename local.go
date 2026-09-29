package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/justin06lee/bangboo/internal/local"
)

const localUsage = `bangboo local — the desktop you are sitting at, as a desk

  bangboo local share [--for 1h] [--shell] [--files]
                        let agents use this desktop for a while: the screen,
                        pointer and keyboard; --shell adds commands, --files adds files
  bangboo local unshare take it back
  bangboo local status  what is shared, and whether a person has the desk
  bangboo local check   take one frame and read the pointer, to see that it works

You always have it: 'bangboo view local' shows it live in a browser or an app.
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
