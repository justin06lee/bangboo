package provision

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// The shell that runs on the machine. It is phaethon's (hosts.go there), kept
// in step by hand: the two set up hosts the same way, so either can upgrade a
// host the other set up.

// DefaultPort is hollow's port when nothing says otherwise.
const DefaultPort = 7070

// A host's port and idle timeout live on the host, in the environment file
// hollow's service reads. An upgrade rewrites the service's unit but leaves
// this file alone, and every machine that manages the host sees the same
// values.
const hostEnvFile = "/etc/hollow.env"

// settings is what to change on a host; a nil field keeps what it has.
type settings struct {
	port *int
	idle *time.Duration
}

func hostURL(host string, port int) string {
	return "http://" + net.JoinHostPort(host, strconv.Itoa(port))
}

// The probe's sections: the machine, hollow's environment file, and the idle
// timeout on the unit's command line, where phaethon used to put it.
const probeSep = "--phaethon-probe--"

const probeScript = `uname -s; uname -m; id -u; [ -e /dev/kvm ] && echo kvm || echo nokvm; command -v systemctl >/dev/null && echo systemd || echo nosystemd; (hollow version 2>/dev/null || echo "hollow none") | head -1
echo ` + probeSep + `
cat ` + hostEnvFile + ` 2>/dev/null || sudo -n cat ` + hostEnvFile + ` 2>/dev/null
echo ` + probeSep + `
sed -n 's/^ExecStart=.* --idle \([^ ]*\).*$/\1/p' /etc/systemd/system/hollow.service 2>/dev/null
true`

// envValue reads one variable from a systemd environment file; a later
// line wins, as it does for systemd.
func envValue(file, key string) string {
	v := ""
	for _, line := range strings.Split(file, "\n") {
		k, val, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && strings.TrimSpace(k) == key {
			v = strings.Trim(strings.TrimSpace(val), `"'`)
		}
	}
	return v
}

// settle works out what a host should run with: what it runs with now —
// the unit's --idle outranks the environment file, as it does for hollow —
// with what was asked for on top. changes holds only the variables the
// environment file needs rewritten; "" removes one.
func settle(env, unitIdle string, want settings) (port int, changes map[string]string) {
	changes = map[string]string{}
	port = DefaultPort
	if p, err := strconv.Atoi(envValue(env, "HOLLOW_PORT")); err == nil && p > 0 {
		port = p
	}
	if want.port != nil {
		port = *want.port
		changes["HOLLOW_PORT"] = ""
		if port != DefaultPort {
			changes["HOLLOW_PORT"] = strconv.Itoa(port)
		}
	}
	switch {
	case want.idle != nil:
		changes["HOLLOW_IDLE"] = ""
		if *want.idle > 0 {
			changes["HOLLOW_IDLE"] = want.idle.String()
		}
	case unitIdle != "":
		// The upgrade writes a unit without it; the file keeps it.
		if _, err := time.ParseDuration(unitIdle); err == nil {
			changes["HOLLOW_IDLE"] = unitIdle
		}
	}
	return port, changes
}

// envScript rewrites the variables in changes in hollow's environment file,
// leaving every other line as it was. It creates the file only to put
// something in it.
func envScript(changes map[string]string) string {
	var drop []string
	add := ""
	for _, k := range []string{"HOLLOW_PORT", "HOLLOW_IDLE"} {
		v, ok := changes[k]
		if !ok {
			continue
		}
		drop = append(drop, "-e "+shQuote("^[[:space:]]*"+k+"="))
		if v != "" {
			add += k + "=" + v + "\n"
		}
	}
	if len(drop) == 0 {
		return ""
	}
	return fmt.Sprintf(`f=%s
if [ -e "$f" ] || [ -n %s ]; then
	{ [ -e "$f" ] && grep -v %s "$f"; printf %%s %s; } > "$f.phaethon" && cat "$f.phaethon" > "$f" && rm -f "$f.phaethon" || exit 1
fi
`, hostEnvFile, shQuote(add), strings.Join(drop, " "), shQuote(add))
}

// installScript is what runs as root on the machine: hollow's environment
// file brought up to date, then the hollow at bin installing itself as the
// service. HOLLOW_PORT tells the installer where to wait for the service to
// answer; the service itself reads it from the file.
func installScript(changes map[string]string, bin, url string, port int) string {
	return envScript(changes) + fmt.Sprintf("HOLLOW_PORT=%d %s service install --quiet --url %s >/dev/null\n",
		port, shQuote(bin), shQuote(url))
}

// asRoot wraps a script for a machine reached as uid: as it is for root,
// and through sudo for anyone else — with -S when there is a password to
// give it on stdin, and -n when there is not, so it fails rather than waits.
func asRoot(uid, script string, password bool) string {
	switch {
	case uid == "0":
		return script
	case password:
		return "sudo -S -p '' sh -c " + shQuote(script)
	}
	return "sudo -n sh -c " + shQuote(script)
}
