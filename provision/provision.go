// Package provision makes a Linux machine a hollow host, from any program:
// it reaches the machine over ssh, sends it hollow, has hollow install itself
// as a service (QEMU too, if it is missing), adds the host to the registry,
// and starts building the image desks boot from. An app calls Host and its
// user has VMs, with nothing installed by hand on either machine.
//
// The machine has to be x86_64 Linux with KVM and systemd, reachable by ssh
// with a key (the user's own: their agent, keys and ~/.ssh/config), as root
// or as a user with sudo. A sudo that wants a password is given one only when
// the program passes it (Options.SudoPassword); nothing is ever prompted for.
//
// Doing it again upgrades the host to the hollow this program carries, and
// keeps its port and idle timeout unless told otherwise. A host set up here
// remembers how it was reached (hosts.Host.SSH), so it is done again by name.
package provision

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/justin06lee/bangboo/hosts"
	"github.com/justin06lee/hollow/api"
	"github.com/justin06lee/hollow/client"
)

// Image says what to do about the Linux image a host's desks boot from.
type Image string

const (
	// ImageStart starts building it and returns: the host builds it on its
	// own, a few minutes on a new one, and desks can start once it is ready.
	ImageStart Image = ""
	// ImageWait builds it and waits until it is ready.
	ImageWait Image = "wait"
	// ImageSkip leaves it alone.
	ImageSkip Image = "skip"
)

// Options says how to set a machine up. The zero value is a host with
// everything as hollow has it, set up as whoever ssh logs in as.
type Options struct {
	// Name is what to call the host. Default: what the machine calls itself.
	Name string
	// Port is the port hollow listens on there; 0 keeps the host's own
	// (7070 on a new one).
	Port int
	// Idle has the host stop desks unused this long; nil keeps the host's
	// own, 0 is never.
	Idle *time.Duration
	// Image is what to do about the Linux image.
	Image Image
	// SudoPassword is for a login whose sudo wants one. It goes to sudo on
	// the machine, on its standard input, and nowhere else.
	SudoPassword string
	// Identity is an ssh private key to log in with, besides ssh's own.
	Identity string
	// Hollow is the hollow to send, built for linux/amd64, and its version.
	// Nil is the one this bangboo carries (Carried).
	Hollow        []byte
	HollowVersion string
	// Progress hears each step, for a person watching. It may be nil.
	Progress func(Step)
}

// Step is one thing done, for a person watching.
type Step struct {
	Stage   string `json:"stage"` // reach, check, send, install, register, image
	Message string `json:"message"`
}

func (o Options) say(stage, format string, a ...any) {
	if o.Progress != nil {
		o.Progress(Step{Stage: stage, Message: fmt.Sprintf(format, a...)})
	}
}

// Machine is what Check found.
type Machine struct {
	SSH     string `json:"ssh"` // how it was reached; "" for this machine
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	Root    bool   `json:"root"` // logged in as root, so no sudo is needed
	KVM     bool   `json:"kvm"`
	Systemd bool   `json:"systemd"`
	Hollow  string `json:"hollow,omitempty"` // the hollow it runs now, if any
	Port    int    `json:"port"`             // where hollow listens, or will
	// Problem is why it cannot be a host, or "".
	Problem string `json:"problem,omitempty"`

	uid, env, unitIdle string
}

// Result is a host set up.
type Result struct {
	Host   string   `json:"host"` // its name in the registry
	SSH    string   `json:"ssh,omitempty"`
	URLs   []string `json:"urls"`
	Reach  string   `json:"reachable_at,omitempty"`
	Hollow string   `json:"hollow"` // the version it runs now
	Port   int      `json:"port"`
	// Image is the Linux image's state: ready, building, or missing when
	// left alone; ImageError says why one failed.
	Image      string `json:"image"`
	ImageError string `json:"image_error,omitempty"`
}

// ErrSudoPassword is a login whose sudo wants a password nobody gave.
var ErrSudoPassword = errors.New("sudo there wants a password: pass it (SudoPassword), log in as root, or give the user passwordless sudo")

// target finds how to reach a machine: a host set up here before, by name,
// the way it was reached then; anything else, the way ssh reaches it.
func target(ctx context.Context, reg *hosts.Registry, machine string, o Options) (shell, remote, string, error) {
	if reg != nil {
		if h, ok := reg.Get(machine); ok && h.SSH != "" {
			if err := checkMachine(h.SSH); err != nil {
				return nil, remote{}, "", err
			}
			r := remote{dest: h.SSH, host: hostOf(h.URLs), identity: o.Identity}
			if IsThisMachine(h.SSH) {
				r = remote{local: true, host: "127.0.0.1"}
			}
			return reachVia(r), r, machine, nil
		}
	}
	r, err := reachFn(ctx, machine, o.Identity)
	if err != nil {
		return nil, remote{}, "", err
	}
	return reachVia(r), r, "", nil
}

// The seams the tests take: finding a machine without ssh, and a shell on
// it that is not ssh.
var (
	reachFn  = reach
	reachVia = func(r remote) shell { return r }
)

// hostOf is the host part of a host's first address, for the URL hollow is
// told it is reached at.
func hostOf(urls []string) string {
	for _, u := range urls {
		u = strings.TrimPrefix(strings.TrimPrefix(u, "http://"), "https://")
		if i := strings.LastIndexByte(u, ':'); i > 0 {
			u = u[:i]
		}
		return strings.Trim(u, "[]")
	}
	return ""
}

func probe(ctx context.Context, sh shell, sshDest string) (Machine, error) {
	out, err := sh.run(ctx, probeScript, nil)
	if err != nil {
		return Machine{}, err
	}
	sections := strings.SplitN(out, probeSep+"\n", 3)
	f := strings.Fields(sections[0])
	if len(f) < 5 || len(sections) < 3 {
		return Machine{}, fmt.Errorf("unexpected answer from %s: %q", sh.name(), lastLines(out, 5))
	}
	m := Machine{SSH: sshDest, OS: f[0], Arch: f[1], uid: f[2], Root: f[2] == "0", KVM: f[3] == "kvm", Systemd: f[4] == "systemd",
		env: sections[1], unitIdle: strings.TrimSpace(sections[2])}
	if len(f) >= 7 && f[5] == "hollow" && f[6] != "none" {
		m.Hollow = f[6]
	}
	m.Port, _ = settle(m.env, m.unitIdle, settings{})
	switch {
	case m.OS != "Linux":
		m.Problem = fmt.Sprintf("%s runs %s; hollow hosts are Linux machines with KVM", sh.name(), m.OS)
	case m.Arch != "x86_64":
		m.Problem = fmt.Sprintf("%s is %s; hollow needs an x86_64 machine", sh.name(), m.Arch)
	case !m.KVM:
		m.Problem = fmt.Sprintf("%s has no /dev/kvm: turn on virtualization (VT-x or AMD-V) in its firmware", sh.name())
	case !m.Systemd:
		m.Problem = fmt.Sprintf("%s has no systemd; run `hollow serve` there under whatever supervises processes, then add its connect code", sh.name())
	}
	return m, nil
}

// Check reaches a machine and says whether it can be a host, changing
// nothing on it.
func Check(ctx context.Context, reg *hosts.Registry, machine string, o Options) (Machine, error) {
	sh, r, _, err := target(ctx, reg, machine, o)
	if err != nil {
		return Machine{}, err
	}
	return probe(ctx, sh, sshDest(r))
}

func sshDest(r remote) string {
	if r.local {
		return ""
	}
	return r.dest
}

// Host makes machine a hollow host, or brings one up to date, and adds it to
// reg. machine is anything ssh reaches (tenet, tenet.makima, root@100.x.y.z),
// local for this machine, or the name of a host set up here before.
func Host(ctx context.Context, reg *hosts.Registry, machine string, o Options) (Result, error) {
	if reg == nil {
		return Result{}, errors.New("provision: no registry to add the host to")
	}
	if o.Port < 0 || o.Port > 65535 {
		return Result{}, fmt.Errorf("port %d: not a port", o.Port)
	}
	if o.Idle != nil && *o.Idle < 0 {
		return Result{}, errors.New("an idle timeout cannot be negative")
	}
	bin, version := o.Hollow, o.HollowVersion
	if bin == nil {
		bin, version = Carried()
	}
	if len(bin) == 0 {
		return Result{}, errors.New("this bangboo carries no hollow to install (it was built without one: make build next to a hollow checkout, or a release); pass one in Options.Hollow")
	}
	if version == "" {
		version = "unknown"
	}

	o.say("reach", "reaching %s", machine)
	sh, r, known, err := target(ctx, reg, machine, o)
	if err != nil {
		return Result{}, err
	}
	if !r.local {
		o.say("reach", "reached %s over ssh", r.dest)
	}
	m, err := probe(ctx, sh, sshDest(r))
	if err != nil {
		return Result{}, err
	}
	if m.Problem != "" {
		return Result{}, errors.New(m.Problem)
	}
	now := m.Hollow
	if now == "" {
		now = "none yet"
	}
	o.say("check", "%s: Linux x86_64 with KVM and systemd; hollow %s", sh.name(), now)

	var want settings
	if o.Port != 0 {
		want.port = &o.Port
	}
	want.idle = o.Idle
	port, changes := settle(m.env, m.unitIdle, want)

	o.say("send", "sending hollow %s (%.0f MB)", version, float64(len(bin))/(1<<20))
	tmp, err := send(ctx, sh, r, bin)
	if err != nil {
		return Result{}, err
	}
	defer sh.run(context.Background(), "rm -f "+shQuote(tmp), nil)

	o.say("install", "installing it as a service (QEMU too, if it is missing)")
	if err := root(ctx, sh, m.uid, installScript(changes, tmp, hostURL(r.host, port), port), o.SudoPassword); err != nil {
		return Result{}, fmt.Errorf("installing hollow on %s: %w", sh.name(), err)
	}

	info, err := connect(ctx, sh, m.uid, r.host, port, o.SudoPassword)
	if err != nil {
		return Result{}, err
	}
	name := o.Name
	if name == "" {
		name = known
	}
	if name == "" {
		name = info.Name
	}
	h, err := reg.Add(info.Code, name)
	if err != nil {
		return Result{}, err
	}
	if !r.local {
		h.SSH = r.dest
	} else {
		h.SSH = "local"
	}
	if err := reg.Put(h); err != nil {
		return Result{}, err
	}
	res := Result{Host: h.Name, SSH: h.SSH, URLs: h.URLs, Hollow: info.Version, Port: port}
	if res.Hollow == "" {
		res.Hollow = version
	}

	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	res.Reach, err = reg.Reach(cctx, h.Name)
	cancel()
	if err != nil {
		return res, fmt.Errorf("%s is set up, but this machine cannot reach it on port %d at any of %s. hollow listens only on loopback and on makima / Tailscale / WireGuard addresses: put both machines on the same one (%v)",
			h.Name, port, strings.Join(h.URLs, ", "), err)
	}
	o.say("register", "%s is a host, answering at %s", h.Name, res.Reach)

	res.Image, res.ImageError = image(ctx, reg, h.Name, o)
	return res, nil
}

// send puts the binary on the machine under a fresh name — a file left in
// /tmp by another user cannot be written over, not even by root, where
// fs.protected_regular is on — and says where.
func send(ctx context.Context, sh shell, r remote, bin []byte) (string, error) {
	if r.local {
		f, err := os.CreateTemp("", "hollow.bangboo.*")
		if err != nil {
			return "", err
		}
		defer f.Close()
		if _, err := f.Write(bin); err != nil {
			os.Remove(f.Name())
			return "", err
		}
		if err := f.Chmod(0o755); err != nil {
			os.Remove(f.Name())
			return "", err
		}
		return f.Name(), nil
	}
	out, err := sh.run(ctx, `t=$(mktemp /tmp/hollow.bangboo.XXXXXX) && cat > "$t" && chmod 0755 "$t" && echo "$t"`, bytes.NewReader(bin))
	if err != nil {
		return "", err
	}
	tmp := strings.TrimSpace(out)
	if !strings.HasPrefix(tmp, "/tmp/hollow.bangboo.") {
		return "", fmt.Errorf("unexpected answer from %s when sending hollow: %q", sh.name(), tmp)
	}
	return tmp, nil
}

// root runs a script as root there.
func root(ctx context.Context, sh shell, uid, script, password string) error {
	var stdin io.Reader
	if password != "" && uid != "0" {
		stdin = strings.NewReader(password + "\n")
	}
	_, err := sh.run(ctx, asRoot(uid, script, stdin != nil), stdin)
	if err != nil && uid != "0" && stdin == nil && sudoWantsPassword(err) {
		return ErrSudoPassword
	}
	if err != nil && stdin != nil && sudoWantsPassword(err) {
		return errors.New("sudo there did not take that password")
	}
	return err
}

func sudoWantsPassword(err error) bool {
	s := err.Error()
	return strings.Contains(s, "password") || strings.Contains(s, "a terminal is required")
}

type connectInfo struct {
	Code    string   `json:"code"`
	Name    string   `json:"name"`
	URLs    []string `json:"urls"`
	Version string   `json:"version"`
}

// connect reads the host's connect code, which carries its token. It is
// root's to read; a user just added to the hollow group gets it at their
// next login, and sudo does not have to wait for that.
func connect(ctx context.Context, sh shell, uid, host string, port int, password string) (connectInfo, error) {
	cmd := fmt.Sprintf("env HOLLOW_PORT=%d hollow connect --state /var/lib/hollow --json --url %s", port, shQuote(hostURL(host, port)))
	out, err := sh.run(ctx, cmd, nil)
	if err != nil && uid != "0" {
		var stdin io.Reader
		if password != "" {
			stdin = strings.NewReader(password + "\n")
		}
		out, err = sh.run(ctx, asRoot(uid, cmd, stdin != nil), stdin)
	}
	if err != nil {
		return connectInfo{}, fmt.Errorf("reading the connect code on %s: %w", sh.name(), err)
	}
	var info connectInfo
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &info); err != nil || info.Code == "" {
		return connectInfo{}, fmt.Errorf("unexpected connect answer from %s: %q", sh.name(), lastLines(out, 5))
	}
	return info, nil
}

// image does what o.Image says about the host's Linux image, and says what
// state it is left in.
func image(ctx context.Context, reg *hosts.Registry, name string, o Options) (state, failure string) {
	c, err := reg.Client(name)
	if err != nil {
		return "", err.Error()
	}
	img, err := c.Image(ctx, "linux")
	if err != nil {
		return "", err.Error()
	}
	if img.State == api.ImageReady && !img.Outdated {
		o.say("image", "the Linux image is built and current")
		return "ready", ""
	}
	if o.Image == ImageSkip {
		return img.State, ""
	}
	why := "building the Linux image (a few minutes, once)"
	if img.Outdated {
		why = "rebuilding the Linux image with the newer recipe (a few minutes; desks keep running)"
	}
	o.say("image", "%s", why)
	if o.Image == ImageWait {
		img, err := c.PullAndWait(ctx, "linux", func(i api.Image) {
			o.say("image", "%s %s", i.State, i.Progress)
		})
		if err != nil {
			return img.State, err.Error()
		}
		o.say("image", "the Linux image is ready")
		return "ready", ""
	}
	if _, err := c.Pull(ctx, "linux"); err != nil && !(client.IsStatus(err, http.StatusConflict) && strings.Contains(err.Error(), "already")) {
		return img.State, err.Error()
	}
	return "building", ""
}

// Uninstall stops hollow on a host set up here and removes its service —
// purge deletes its images and token too — then forgets the host.
func Uninstall(ctx context.Context, reg *hosts.Registry, name string, purge bool, o Options) error {
	if reg == nil {
		return errors.New("provision: no registry")
	}
	h, ok := reg.Get(name)
	if !ok {
		return fmt.Errorf("no host called %q", name)
	}
	if h.SSH == "" {
		return fmt.Errorf("%s was added by its code, not set up from here, so how to reach it over ssh is not known: run `sudo hollow service uninstall` on it, then forget it", name)
	}
	sh, _, _, err := target(ctx, reg, name, o)
	if err != nil {
		return err
	}
	m, err := probe(ctx, sh, h.SSH)
	if err != nil {
		return err
	}
	cmd := "hollow service uninstall"
	if purge {
		cmd += " --purge"
	}
	o.say("install", "removing hollow from %s", sh.name())
	if err := root(ctx, sh, m.uid, cmd, o.SudoPassword); err != nil {
		return fmt.Errorf("removing hollow from %s: %w", sh.name(), err)
	}
	return reg.Remove(name)
}
