package provision

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The scripts are phaethon's, and so are these tests of them: run for real,
// under dash when it is here, the strictest sh a host is likely to have.

var testShell = func() string {
	if p, err := exec.LookPath("dash"); err == nil {
		return p
	}
	return "sh"
}()

func sh(t *testing.T, script string, env ...string) string {
	t.Helper()
	cmd := exec.Command(testShell, "-c", script)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("sh: %v\n%s\n--- script:\n%s", err, out, script)
	}
	return string(out)
}

func intp(n int) *int                     { return &n }
func durp(d time.Duration) *time.Duration { return &d }
func strp(s string) *string               { return &s }

func TestEnvValue(t *testing.T) {
	file := "# hollow\nHOLLOW_PORT=8080\n  HOLLOW_IDLE = \"30m\"\nOTHER=x\nHOLLOW_PORT='9090'\n"
	if got := envValue(file, "HOLLOW_PORT"); got != "9090" {
		t.Errorf("HOLLOW_PORT = %q, want the later line, 9090", got)
	}
	if got := envValue(file, "HOLLOW_IDLE"); got != "30m" {
		t.Errorf("HOLLOW_IDLE = %q, want 30m", got)
	}
}

func TestSettle(t *testing.T) {
	for _, c := range []struct {
		name     string
		env      string
		unitIdle string
		want     settings
		port     int
		changes  map[string]string
	}{
		{"fresh host", "", "", settings{}, 7070, map[string]string{}},
		{"keeps its port", "HOLLOW_PORT=8080\n", "", settings{}, 8080, map[string]string{}},
		{"a new port", "", "", settings{port: intp(9090)}, 9090, map[string]string{"HOLLOW_PORT": "9090"}},
		{"back to the default port", "HOLLOW_PORT=8080\n", "", settings{port: intp(7070)}, 7070, map[string]string{"HOLLOW_PORT": ""}},
		{"a new idle timeout", "", "", settings{idle: durp(2 * time.Hour)}, 7070, map[string]string{"HOLLOW_IDLE": "2h0m0s"}},
		{"idle turned off", "HOLLOW_IDLE=1h\n", "", settings{idle: durp(0)}, 7070, map[string]string{"HOLLOW_IDLE": ""}},
		{"an idle timeout on the unit moves to the file", "", "30m0s", settings{}, 7070, map[string]string{"HOLLOW_IDLE": "30m0s"}},
		{"asking outranks the unit", "", "30m0s", settings{idle: durp(0)}, 7070, map[string]string{"HOLLOW_IDLE": ""}},
	} {
		t.Run(c.name, func(t *testing.T) {
			port, changes := settle(c.env, c.unitIdle, c.want)
			if port != c.port || !reflect.DeepEqual(changes, c.changes) {
				t.Errorf("settle = %d %v, want %d %v", port, changes, c.port, c.changes)
			}
		})
	}
}

// envScript run for real, against a file standing in for /etc/hollow.env.
func TestEnvScript(t *testing.T) {
	if envScript(map[string]string{}) != "" {
		t.Error("no changes should make no script")
	}
	for _, c := range []struct {
		name    string
		before  *string
		changes map[string]string
		after   *string
	}{
		{"removing from no file makes none", nil, map[string]string{"HOLLOW_PORT": ""}, nil},
		{"setting makes the file", nil, map[string]string{"HOLLOW_PORT": "8080"}, strp("HOLLOW_PORT=8080\n")},
		{"other lines stay", strp("# mine\nFOO=1\nHOLLOW_PORT=9000\n"), map[string]string{"HOLLOW_PORT": "8080", "HOLLOW_IDLE": "1h0m0s"},
			strp("# mine\nFOO=1\nHOLLOW_PORT=8080\nHOLLOW_IDLE=1h0m0s\n")},
		{"removing", strp("FOO=1\n  HOLLOW_IDLE=1h\n"), map[string]string{"HOLLOW_IDLE": ""}, strp("FOO=1\n")},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "hollow.env")
			if c.before != nil {
				if err := os.WriteFile(path, []byte(*c.before), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			sh(t, strings.ReplaceAll(envScript(c.changes), hostEnvFile, path))
			data, err := os.ReadFile(path)
			switch {
			case c.after == nil && err == nil:
				t.Fatalf("made %s: %q", path, data)
			case c.after == nil:
				return
			case err != nil:
				t.Fatal(err)
			case string(data) != *c.after:
				t.Errorf("file = %q, want %q", data, *c.after)
			}
		})
	}
}

func TestProbeReadsUnitIdle(t *testing.T) {
	i := strings.LastIndex(probeScript, "sed -n")
	sed := probeScript[i : strings.Index(probeScript[i:], "\n")+i]
	for unit, want := range map[string]string{
		"ExecStart=/usr/local/bin/hollow serve --quiet --idle 30m0s\n": "30m0s",
		"ExecStart=/usr/local/bin/hollow serve --quiet\n":              "",
	} {
		path := filepath.Join(t.TempDir(), "hollow.service")
		os.WriteFile(path, []byte("[Service]\n"+unit), 0o644)
		if got := strings.TrimSpace(sh(t, strings.ReplaceAll(sed, "/etc/systemd/system/hollow.service", path))); got != want {
			t.Errorf("%q: got %q, want %q", unit, got, want)
		}
	}
}

// The whole root script, through every layer of quoting a machine reached as
// a user with sudo gets — ssh's sh -c, then sudo's sh -c — with a password
// handed to sudo on stdin. The sudo here stands in for the real one: it reads
// the password the way sudo -S does, and runs the rest.
func TestInstallScriptThroughSudo(t *testing.T) {
	dir := t.TempDir()
	env := filepath.Join(dir, "hollow.env")
	log := filepath.Join(dir, "log")
	bin := filepath.Join(dir, "hollow it's")
	os.WriteFile(bin, []byte("#!/bin/sh\necho \"port=$HOLLOW_PORT args=$*\" > '"+log+"'\necho hollow1-code\n"), 0o755)
	fakeSudo := filepath.Join(dir, "sudo")
	os.WriteFile(fakeSudo, []byte(`#!/bin/sh
[ "$1" = -S ] || { echo "not -S" >&2; exit 1; }
shift; [ "$1" = -p ] && shift 2
IFS= read -r pw
[ "$pw" = "hunter 2'\"" ] || { echo "sudo: incorrect password" >&2; exit 1; }
exec "$@"
`), 0o755)

	script := installScript(map[string]string{"HOLLOW_PORT": "8080", "HOLLOW_IDLE": "1h0m0s"}, bin, "http://tenet.makima:8080", 8080)
	script = strings.ReplaceAll(script, hostEnvFile, env)
	wrapped := "sh -c " + shQuote(asRoot("1000", script, true))
	cmd := exec.Command(testShell, "-c", wrapped)
	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
	cmd.Stdin = strings.NewReader("hunter 2'\"\n")
	if out, err := cmd.CombinedOutput(); err != nil || len(out) != 0 {
		t.Fatalf("%v: %s", err, out)
	}
	got, _ := os.ReadFile(log)
	if want := "port=8080 args=service install --quiet --url http://tenet.makima:8080\n"; string(got) != want {
		t.Errorf("hollow ran as %q, want %q", got, want)
	}
	if data, _ := os.ReadFile(env); string(data) != "HOLLOW_PORT=8080\nHOLLOW_IDLE=1h0m0s\n" {
		t.Errorf("env file = %q", data)
	}
	if asRoot("0", "x", true) != "x" || !strings.HasPrefix(asRoot("1000", "x", false), "sudo -n ") {
		t.Error("asRoot wraps root, or does not refuse to wait for a password")
	}
}

func TestCheckMachine(t *testing.T) {
	for _, bad := range []string{"", "-oProxyCommand=touch /tmp/x", "a b", "tenet\n", "root@tenet\t"} {
		if checkMachine(bad) == nil {
			t.Errorf("%q passed", bad)
		}
	}
	for _, good := range []string{"tenet", "root@tenet.makima", "100.64.0.1", "user@[fd7a::1]"} {
		if err := checkMachine(good); err != nil {
			t.Errorf("%q: %v", good, err)
		}
	}
}
