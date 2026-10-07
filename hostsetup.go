package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/justin06lee/bangboo/hosts"
	"github.com/justin06lee/bangboo/provision"
	"golang.org/x/term"
)

// hostSetup makes a Linux machine a host over ssh, or brings one bangboo set
// up before up to date (package provision).
func hostSetup(ctx context.Context, reg *hosts.Registry, args []string) error {
	fs := flag.NewFlagSet("host setup", flag.ContinueOnError)
	name := fs.String("name", "", "what to call it (default: its own name)")
	port := fs.Int("port", 0, "the port hollow listens on there (default: what it has, 7070 on a new host)")
	var idle *time.Duration
	fs.Func("idle", "have the host stop desks unused for this long, 0 for never (default: what it has)", func(v string) error {
		d, err := time.ParseDuration(v)
		if err == nil && d < 0 {
			err = errors.New("cannot be negative")
		}
		idle = &d
		return err
	})
	image := fs.String("image", "start", "the Linux image desks boot from: start building it, wait for it, or skip")
	identity := fs.String("identity", "", "an ssh private key to log in with, besides ssh's own")
	passStdin := fs.Bool("sudo-password-stdin", false, "read the password sudo wants there from stdin")
	pos, err := parseAnywhere(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: bangboo host setup MACHINE [--name N] [--port P] [--idle D] [--image start|wait|skip]\n" +
			"  MACHINE is anything ssh reaches with a key (tenet, tenet.makima, root@100.x.y.z), local for this machine,\n" +
			"  or the name of a host set up this way before, to upgrade it")
	}
	o := provision.Options{Name: *name, Port: *port, Idle: idle, Identity: *identity,
		Progress: func(s provision.Step) { fmt.Fprintf(os.Stderr, "  %s\n", s.Message) }}
	switch *image {
	case "start":
	case "wait":
		o.Image = provision.ImageWait
	case "skip":
		o.Image = provision.ImageSkip
	default:
		return fmt.Errorf("--image %s: start, wait or skip", *image)
	}
	if *passStdin {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return fmt.Errorf("reading the sudo password from stdin: %w", err)
		}
		o.SudoPassword = strings.TrimRight(line, "\r\n")
	}
	fmt.Fprintf(os.Stderr, "\nsetting up %s\n\n", pos[0])
	res, err := provision.Host(ctx, reg, pos[0], o)
	// A sudo that wants a password gets one from a person at a terminal.
	if errors.Is(err, provision.ErrSudoPassword) && o.SudoPassword == "" && term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprintf(os.Stderr, "  sudo on %s wants your password: ", pos[0])
		pw, rerr := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if rerr != nil {
			return rerr
		}
		o.SudoPassword = string(pw)
		res, err = provision.Host(ctx, reg, pos[0], o)
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr)
	switch res.Image {
	case "ready":
		fmt.Printf("%s is a host (hollow %s at %s): agents here can start desks on it now (desk_new)\n", res.Host, res.Hollow, res.Reach)
	case "building":
		fmt.Printf("%s is a host (hollow %s at %s); it is building the Linux image, a few minutes once, and desks can start when it is done\n", res.Host, res.Hollow, res.Reach)
	default:
		fmt.Printf("%s is a host (hollow %s at %s); its Linux image is %s%s\n", res.Host, res.Hollow, res.Reach, orStatus(res.Image, "not built"), orEmpty(": ", res.ImageError))
	}
	return nil
}

func orEmpty(prefix, s string) string {
	if s == "" {
		return ""
	}
	return prefix + s
}

// hostCheck says whether a machine can be a host, changing nothing on it.
func hostCheck(ctx context.Context, reg *hosts.Registry, args []string) error {
	fs := flag.NewFlagSet("host check", flag.ContinueOnError)
	identity := fs.String("identity", "", "an ssh private key to log in with, besides ssh's own")
	pos, err := parseAnywhere(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: bangboo host check MACHINE")
	}
	m, err := provision.Check(ctx, reg, pos[0], provision.Options{Identity: *identity})
	if err != nil {
		return err
	}
	who := "as root"
	if !m.Root {
		who = "as a user, so setting it up uses sudo"
	}
	fmt.Printf("%s: %s %s, reached %s\n", pos[0], m.OS, m.Arch, who)
	fmt.Printf("  KVM %s, systemd %s, hollow %s (port %d)\n", yesNo(m.KVM), yesNo(m.Systemd), orStatus(m.Hollow, "not installed"), m.Port)
	if m.Problem != "" {
		return errors.New(m.Problem)
	}
	fmt.Println("  it can be a host: bangboo host setup " + pos[0])
	return nil
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// hostRemove forgets a host, and with uninstall takes hollow off it first.
func hostRemove(ctx context.Context, reg *hosts.Registry, args []string) error {
	fs := flag.NewFlagSet("host rm", flag.ContinueOnError)
	uninstall := fs.Bool("uninstall", false, "also stop hollow on the machine and remove its service (a host set up with host setup)")
	purge := fs.Bool("purge", false, "with --uninstall: delete its images and token too")
	pos, err := parseAnywhere(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: bangboo host rm NAME [--uninstall [--purge]]")
	}
	if *uninstall {
		o := provision.Options{Progress: func(s provision.Step) { fmt.Fprintf(os.Stderr, "  %s\n", s.Message) }}
		if err := provision.Uninstall(ctx, reg, pos[0], *purge, o); err != nil {
			return err
		}
		fmt.Printf("took hollow off %s, and forgot it\n", pos[0])
		return nil
	}
	if err := reg.Remove(pos[0]); err != nil {
		return err
	}
	fmt.Printf("forgot %s\n", pos[0])
	return nil
}

// parseAnywhere reads flags wherever they sit among the arguments.
func parseAnywhere(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}
