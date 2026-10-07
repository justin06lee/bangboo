package provision

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode"
)

// A machine is reached over ssh, and nothing else: whatever ssh reaches — a
// makima name, a Tailscale name or address, an alias in ~/.ssh/config — can
// become a host. Nothing needs to be installed on it first; bangboo carries
// hollow and sends it. ssh runs as the user running bangboo, with their keys,
// agent and config, and never asks anything: a machine that wants a password
// to log in is reported, not prompted for.
//
// This is phaethon's own way in (remote.go there), kept in step by hand.

// shell is somewhere a script runs: a machine over ssh, or this one.
type shell interface {
	run(ctx context.Context, script string, stdin io.Reader) (string, error)
	name() string
}

type remote struct {
	dest     string // user@host, or host
	host     string // the host part, for URLs
	local    bool   // this machine: no ssh at all
	identity string // an ssh key to use, besides ssh's own
}

func (r remote) sshArgs(extra ...string) []string {
	args := []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "StrictHostKeyChecking=accept-new"}
	if r.identity != "" {
		args = append(args, "-i", r.identity, "-o", "IdentitiesOnly=yes")
	}
	return append(args, extra...)
}

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// run runs a shell script there and returns its stdout.
func (r remote) run(ctx context.Context, script string, stdin io.Reader) (string, error) {
	var cmd *exec.Cmd
	if r.local {
		cmd = exec.CommandContext(ctx, "sh", "-c", script)
	} else {
		cmd = exec.CommandContext(ctx, "ssh", r.sshArgs("--", r.dest, "sh -c "+shQuote(script))...)
	}
	var out, errb bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = strings.TrimSpace(out.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		return out.String(), fmt.Errorf("%s: %s", r.name(), lastLines(msg, 15))
	}
	return out.String(), nil
}

func (r remote) name() string {
	if r.local {
		return "this machine"
	}
	return r.dest
}

func lastLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// IsThisMachine is whether a machine names the one bangboo runs on.
func IsThisMachine(machine string) bool {
	switch machine {
	case "local", "localhost", "this", ".":
		return true
	}
	return false
}

// checkMachine refuses what ssh would read as something other than a
// machine: an option (-oProxyCommand=… runs a command here), or anything
// with a space or a control character in it.
func checkMachine(machine string) error {
	if machine == "" {
		return errors.New("which machine? a name or address ssh reaches, user@host, or local")
	}
	if strings.HasPrefix(machine, "-") || strings.IndexFunc(machine, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return fmt.Errorf("%q is not a machine ssh can reach", machine)
	}
	return nil
}

// reach works out how to ssh to machine. A bare name is tried as given —
// ssh's own config and MagicDNS may know it — and then as a makima name;
// with no user given, as root and then as ssh's default user.
func reach(ctx context.Context, machine, identity string) (remote, error) {
	if err := checkMachine(machine); err != nil {
		return remote{}, err
	}
	if identity != "" {
		if _, err := os.Stat(identity); err != nil {
			return remote{}, fmt.Errorf("the ssh key %s: %w", identity, err)
		}
	}
	if IsThisMachine(machine) {
		return remote{local: true, host: "127.0.0.1"}, nil
	}
	user, host, hasUser := strings.Cut(machine, "@")
	if !hasUser {
		host, user = machine, ""
	}
	hostsToTry := []string{host}
	if !strings.Contains(host, ".") && net.ParseIP(host) == nil {
		if _, err := net.DefaultResolver.LookupHost(ctx, host+".makima"); err == nil {
			hostsToTry = append(hostsToTry, host+".makima")
		}
	}
	// Root first when no user is given: setting a machine up means
	// installing a service, and a normal user's sudo may want a password.
	usersToTry := []string{user}
	if user == "" {
		usersToTry = []string{"root", ""}
	}
	var tried []string
	for _, h := range hostsToTry {
		for _, u := range usersToTry {
			dest := h
			if u != "" {
				dest = u + "@" + h
			}
			tried = append(tried, dest)
			r := remote{dest: dest, identity: identity}
			cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			err := exec.CommandContext(cctx, "ssh", r.sshArgs("--", dest, "true")...).Run()
			cancel()
			if err == nil {
				r.host = apiHost(ctx, h, dest)
				return r, nil
			}
			if ctx.Err() != nil {
				return remote{}, ctx.Err()
			}
		}
	}
	return remote{}, fmt.Errorf("could not ssh to %s (tried %s). Setting a machine up needs ssh with a key to it — over makima, Tailscale, or anything else ssh reaches — as root or as a user with sudo", machine, strings.Join(tried, ", "))
}

// apiHost is the name to reach hollow on that machine by. hollow listens on
// mesh addresses, not the LAN, so a makima name is preferred over whatever
// ssh used — which may be an alias for a .local address — and ssh's own
// idea of the hostname is the fallback.
func apiHost(ctx context.Context, h, dest string) string {
	base := h
	if i := strings.IndexByte(base, '.'); i > 0 && net.ParseIP(base) == nil {
		base = base[:i]
	}
	if net.ParseIP(h) == nil {
		if _, err := net.DefaultResolver.LookupHost(ctx, base+".makima"); err == nil {
			return base + ".makima"
		}
	}
	out, err := exec.CommandContext(ctx, "ssh", "-G", "--", dest).Output()
	if err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			if v, ok := strings.CutPrefix(line, "hostname "); ok && v != "" {
				return v
			}
		}
	}
	return h
}
