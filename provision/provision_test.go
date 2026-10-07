package provision

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/justin06lee/bangboo/hosts"
	"github.com/justin06lee/hollow/api"
	"github.com/justin06lee/hollow/client"
)

// fakeMachine answers the scripts provisioning sends the way a Linux machine
// would, and remembers what it was sent.
type fakeMachine struct {
	mu       sync.Mutex
	uid      string
	osName   string
	arch     string
	kvm      bool
	systemd  bool
	hollow   string // the version installed, or ""
	env      string // /etc/hollow.env
	password string // what sudo wants; "" for passwordless sudo
	code     string // what hollow connect answers with

	sent      []byte
	installed []string // the root scripts that ran
	removed   []string
	scripts   []string
}

func (f *fakeMachine) name() string { return "root@tenet" }

func (f *fakeMachine) run(_ context.Context, script string, stdin io.Reader) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scripts = append(f.scripts, script)
	asRoot := f.uid == "0"
	switch {
	case strings.HasPrefix(script, "sudo -n "):
		if f.password != "" {
			return "", errors.New("root@tenet: sudo: a password is required")
		}
		asRoot = true
	case strings.HasPrefix(script, "sudo -S "):
		line, _ := io.ReadAll(stdin)
		if strings.TrimRight(string(line), "\n") != f.password {
			return "", errors.New("root@tenet: sudo: 1 incorrect password attempt")
		}
		asRoot = true
	}
	switch {
	case strings.Contains(script, probeSep):
		kvm, sd, hv := "nokvm", "nosystemd", "hollow none"
		if f.kvm {
			kvm = "kvm"
		}
		if f.systemd {
			sd = "systemd"
		}
		if f.hollow != "" {
			hv = "hollow " + f.hollow
		}
		return fmt.Sprintf("%s\n%s\n%s\n%s\n%s\n%s\n%s\n%s\n%s\n", f.osName, f.arch, f.uid, kvm, sd, hv, probeSep, f.env, probeSep), nil
	case strings.HasPrefix(script, "t=$(mktemp"):
		f.sent, _ = io.ReadAll(stdin)
		return "/tmp/hollow.bangboo.Ab12Cd\n", nil
	case strings.Contains(script, "service install"):
		if !asRoot {
			return "", errors.New("root@tenet: hollow service install: must be root")
		}
		f.installed = append(f.installed, script)
		f.hollow = "v9.9.9"
		return "", nil
	case strings.Contains(script, "service uninstall"):
		if !asRoot {
			return "", errors.New("root@tenet: must be root")
		}
		f.removed = append(f.removed, script)
		return "", nil
	case strings.Contains(script, "hollow connect"):
		if !asRoot {
			return "", errors.New("root@tenet: open /var/lib/hollow/token: permission denied")
		}
		return f.code, nil
	case strings.HasPrefix(script, "rm -f "):
		return "", nil
	}
	return "", fmt.Errorf("root@tenet: the fake machine does not know %q", script)
}

func (f *fakeMachine) ran(substr string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.scripts {
		if strings.Contains(s, substr) {
			return true
		}
	}
	return false
}

// fakeHollow is the hollow that answers once the machine is set up.
type fakeHollow struct {
	srv    *httptest.Server
	name   string
	mu     sync.Mutex
	image  string
	pulled int
}

func newFakeHollow(t *testing.T, name, image string) *fakeHollow {
	f := &fakeHollow{name: name, image: image}
	m := http.NewServeMux()
	m.HandleFunc("GET /v1/hello", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(api.Hello{Hollow: "v9.9.9", Name: f.name})
	})
	m.HandleFunc("GET /v1/images/linux", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		img := api.Image{OS: "linux", State: f.image}
		if f.image == api.ImagePulling {
			f.image = api.ImageReady // ready by the next look
		}
		json.NewEncoder(w).Encode(img)
	})
	m.HandleFunc("POST /v1/images/linux/pull", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.pulled++
		f.image = api.ImagePulling
		json.NewEncoder(w).Encode(api.Image{OS: "linux", State: f.image})
	})
	f.srv = httptest.NewServer(m)
	t.Cleanup(f.srv.Close)
	return f
}

// thisHost is this machine's short name: a connect code whose only address is
// loopback is taken only from the machine it names.
func thisHost() string {
	h, _ := os.Hostname()
	if i := strings.IndexByte(h, '.'); i > 0 {
		h = h[:i]
	}
	return strings.ToLower(h)
}

type env struct {
	t       *testing.T
	reg     *hosts.Registry
	machine *fakeMachine
	hollow  *fakeHollow
	reached []string // the machines reach was asked for
}

func newEnv(t *testing.T, m *fakeMachine, image string) *env {
	t.Helper()
	dir := t.TempDir()
	reg, err := hosts.Open(filepath.Join(dir, "hosts.json"))
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, reg: reg, machine: m, hollow: newFakeHollow(t, thisHost(), image)}
	if m.code == "" {
		code := client.Connect{URLs: []string{e.hollow.srv.URL}, Token: "tok", Name: thisHost()}.Encode()
		b, _ := json.Marshal(map[string]any{"code": code, "name": thisHost(), "urls": []string{e.hollow.srv.URL}, "version": "v9.9.9"})
		m.code = string(b)
	}
	oldReach, oldVia := reachFn, reachVia
	t.Cleanup(func() { reachFn, reachVia = oldReach, oldVia })
	reachFn = func(_ context.Context, machine, _ string) (remote, error) {
		if err := checkMachine(machine); err != nil {
			return remote{}, err
		}
		e.reached = append(e.reached, machine)
		return remote{dest: "root@" + machine, host: machine + ".makima"}, nil
	}
	reachVia = func(r remote) shell { return m }
	return e
}

func linuxBox() *fakeMachine {
	return &fakeMachine{uid: "0", osName: "Linux", arch: "x86_64", kvm: true, systemd: true}
}

var hollowBin = []byte("\x7fELF a hollow, as far as this test cares")

func TestHostSetsAMachineUp(t *testing.T) {
	m := linuxBox()
	e := newEnv(t, m, api.ImageMissing)
	var stages []string
	res, err := Host(context.Background(), e.reg, "tenet", Options{Hollow: hollowBin, HollowVersion: "v9.9.9",
		Progress: func(s Step) { stages = append(stages, s.Stage) }})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(m.sent, hollowBin) {
		t.Errorf("sent %q", m.sent)
	}
	if len(m.installed) != 1 || !strings.Contains(m.installed[0], "service install --quiet --url 'http://tenet.makima:7070'") {
		t.Errorf("installed with %q", m.installed)
	}
	if strings.HasPrefix(m.installed[0], "sudo") {
		t.Error("root was given sudo")
	}
	if !m.ran("rm -f '/tmp/hollow.bangboo.Ab12Cd'") {
		t.Error("the sent binary was left in /tmp")
	}
	h, ok := e.reg.Get(thisHost())
	if !ok || h.SSH != "root@tenet" || h.Token != "tok" {
		t.Fatalf("registered as %+v", h)
	}
	if res.Host != thisHost() || res.SSH != "root@tenet" || res.Port != 7070 || res.Hollow != "v9.9.9" || res.Reach == "" {
		t.Errorf("result: %+v", res)
	}
	if res.Image != "building" || e.hollow.pulled != 1 {
		t.Errorf("image %q, pulled %d times", res.Image, e.hollow.pulled)
	}
	if got := strings.Join(stages, " "); !strings.Contains(got, "reach") || !strings.Contains(got, "send") ||
		!strings.Contains(got, "install") || !strings.Contains(got, "register") || !strings.Contains(got, "image") {
		t.Errorf("stages: %s", got)
	}

	// Again, by the name it has now: the same machine, the same way, an
	// upgrade that keeps what it has.
	m.env = "HOLLOW_PORT=8080\n"
	e.reached = nil
	if _, err := Host(context.Background(), e.reg, thisHost(), Options{Hollow: hollowBin, Image: ImageSkip}); err != nil {
		t.Fatal(err)
	}
	if len(e.reached) != 0 {
		t.Errorf("a host set up here was looked for again: %v", e.reached)
	}
	if last := m.installed[len(m.installed)-1]; !strings.Contains(last, ":8080'") || strings.Contains(last, "HOLLOW_PORT=8080\n") {
		t.Errorf("the upgrade did not keep the port, or rewrote it: %q", last)
	}
}

func TestHostSettings(t *testing.T) {
	m := linuxBox()
	e := newEnv(t, m, api.ImageReady)
	idle := 2 * time.Hour
	res, err := Host(context.Background(), e.reg, "tenet", Options{Hollow: hollowBin, Port: 9090, Idle: &idle, Name: "big"})
	if err != nil {
		t.Fatal(err)
	}
	s := m.installed[0]
	if !strings.Contains(s, "HOLLOW_PORT=9090") || !strings.Contains(s, "HOLLOW_IDLE=2h0m0s") || !strings.Contains(s, ":9090'") {
		t.Errorf("install script: %s", s)
	}
	if res.Host != "big" || res.Image != "ready" || e.hollow.pulled != 0 {
		t.Errorf("result %+v, pulled %d", res, e.hollow.pulled)
	}
	if _, err := Host(context.Background(), e.reg, "tenet", Options{Hollow: hollowBin, Port: 70000}); err == nil {
		t.Error("a port that is not one")
	}
}

func TestHostWaitsForTheImage(t *testing.T) {
	m := linuxBox()
	e := newEnv(t, m, api.ImageMissing)
	var saw []string
	res, err := Host(context.Background(), e.reg, "tenet", Options{Hollow: hollowBin, Image: ImageWait,
		Progress: func(s Step) {
			if s.Stage == "image" {
				saw = append(saw, s.Message)
			}
		}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Image != "ready" || e.hollow.pulled != 1 {
		t.Errorf("image %q, pulled %d", res.Image, e.hollow.pulled)
	}
	if len(saw) < 2 {
		t.Errorf("image progress: %v", saw)
	}
}

func TestHostThroughSudo(t *testing.T) {
	// Passwordless sudo: no password asked for, none needed.
	m := linuxBox()
	m.uid = "1000"
	e := newEnv(t, m, api.ImageReady)
	if _, err := Host(context.Background(), e.reg, "tenet", Options{Hollow: hollowBin}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(m.installed[0], "sudo -n ") {
		t.Errorf("not through sudo -n: %q", m.installed[0])
	}

	// A sudo that wants a password, and none given: a refusal that says so,
	// and nothing installed.
	m2 := linuxBox()
	m2.uid, m2.password = "1000", "hunter2"
	e2 := newEnv(t, m2, api.ImageReady)
	_, err := Host(context.Background(), e2.reg, "tenet", Options{Hollow: hollowBin})
	if !errors.Is(err, ErrSudoPassword) {
		t.Fatalf("want ErrSudoPassword, got %v", err)
	}
	if len(m2.installed) != 0 || len(e2.reg.List()) != 0 {
		t.Error("something was installed or registered without the password")
	}
	if _, err := Host(context.Background(), e2.reg, "tenet", Options{Hollow: hollowBin, SudoPassword: "wrong"}); err == nil || !strings.Contains(err.Error(), "did not take that password") {
		t.Errorf("a wrong password: %v", err)
	}
	// With it: installed through sudo -S, and the connect code read as root.
	if _, err := Host(context.Background(), e2.reg, "tenet", Options{Hollow: hollowBin, SudoPassword: "hunter2"}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(m2.installed[0], "sudo -S ") || len(e2.reg.List()) != 1 {
		t.Errorf("installed with %q, hosts %v", m2.installed, e2.reg.List())
	}
	for _, s := range m2.scripts {
		if strings.Contains(s, "hunter2") {
			t.Fatalf("the password went into a script, where ps can see it: %q", s)
		}
	}
}

func TestHostRefusals(t *testing.T) {
	for name, m := range map[string]*fakeMachine{
		"a Mac":      {uid: "0", osName: "Darwin", arch: "arm64", kvm: false, systemd: false},
		"arm":        {uid: "0", osName: "Linux", arch: "aarch64", kvm: true, systemd: true},
		"no KVM":     {uid: "0", osName: "Linux", arch: "x86_64", kvm: false, systemd: true},
		"no systemd": {uid: "0", osName: "Linux", arch: "x86_64", kvm: true, systemd: false},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, m, api.ImageReady)
			mc, err := Check(context.Background(), e.reg, "tenet", Options{})
			if err != nil || mc.Problem == "" {
				t.Errorf("check: %+v %v", mc, err)
			}
			if _, err := Host(context.Background(), e.reg, "tenet", Options{Hollow: hollowBin}); err == nil {
				t.Error("set up anyway")
			}
			if len(m.sent) != 0 || len(m.installed) != 0 {
				t.Error("sent or installed something")
			}
		})
	}
	e := newEnv(t, linuxBox(), api.ImageReady)
	if _, err := Host(context.Background(), e.reg, "-oProxyCommand=touch /tmp/pwned", Options{Hollow: hollowBin}); err == nil {
		t.Error("an ssh option was taken for a machine")
	}
	if _, err := Host(context.Background(), e.reg, "tenet", Options{}); err == nil || !strings.Contains(err.Error(), "carries no hollow") {
		t.Errorf("no hollow to send: %v", err)
	}
}

func TestCheck(t *testing.T) {
	m := linuxBox()
	m.uid, m.hollow, m.env = "1000", "v0.3.0", "HOLLOW_PORT=8080\n"
	e := newEnv(t, m, api.ImageReady)
	mc, err := Check(context.Background(), e.reg, "tenet", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if mc.Problem != "" || mc.Root || !mc.KVM || !mc.Systemd || mc.Hollow != "v0.3.0" || mc.Port != 8080 || mc.SSH != "root@tenet" {
		t.Errorf("check: %+v", mc)
	}
	if len(m.installed) != 0 || len(m.sent) != 0 {
		t.Error("check changed the machine")
	}
}

func TestUninstall(t *testing.T) {
	m := linuxBox()
	e := newEnv(t, m, api.ImageReady)
	if _, err := Host(context.Background(), e.reg, "tenet", Options{Hollow: hollowBin, Name: "tenet"}); err != nil {
		t.Fatal(err)
	}
	if err := Uninstall(context.Background(), e.reg, "tenet", true, Options{}); err != nil {
		t.Fatal(err)
	}
	if len(m.removed) != 1 || !strings.Contains(m.removed[0], "hollow service uninstall --purge") {
		t.Errorf("removed with %q", m.removed)
	}
	if _, ok := e.reg.Get("tenet"); ok {
		t.Error("still in the registry")
	}
	// A host added by its code was not set up from here.
	if err := e.reg.Put(hosts.Host{Name: "other", URLs: []string{"http://10.0.0.9:7070"}}); err != nil {
		t.Fatal(err)
	}
	if err := Uninstall(context.Background(), e.reg, "other", false, Options{}); err == nil {
		t.Error("uninstalled a host with no way in")
	}
}
