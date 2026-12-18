package local

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/justin06lee/bangboo/internal/hosts"
)

// The desktop is the user's own, so an agent gets it only when the user says
// so, for as long as they say, and for the parts they name. Sharing is
// recorded in a file the bangboo command writes (`bangboo local share`) and
// no tool can: every agent process reads the same answer, and an agent
// cannot widen it by asking.
//
// This is consent, not a sandbox. An agent that can see the screen and use
// the keyboard can open a terminal, so shell and files being off keeps a
// well-behaved agent to what it was given and no more.

// Share is what the user has handed to agents.
type Share struct {
	Until time.Time `json:"until"`
	Shell bool      `json:"shell,omitempty"`
	Files bool      `json:"files,omitempty"`
}

// Active is whether the share is still running.
func (s Share) Active() bool { return !s.Until.IsZero() && time.Now().Before(s.Until) }

// State is the directory the desktop's standing is kept in: what is shared
// with agents, and whether a person has it. The zero State is bangboo's own
// directory, which the bangboo command and its gateway use; a program with
// bangboo compiled into it keeps a State of its own (In), and then nothing
// here reads or writes anywhere else.
type State struct{ dir string }

// In is the State kept in dir.
func In(dir string) State { return State{dir: dir} }

func (st State) path(name string) string {
	dir := st.dir
	if dir == "" {
		dir = hosts.Dir()
	}
	return filepath.Join(dir, name)
}

func (st State) sharePath() string  { return st.path("local.json") }
func (st State) personPath() string { return st.path("local.person") }

// LoadShare reads what is shared now; ok is false when nothing is.
func (st State) LoadShare() (Share, bool) {
	b, err := os.ReadFile(st.sharePath())
	if err != nil {
		return Share{}, false
	}
	var s Share
	if json.Unmarshal(b, &s) != nil {
		return Share{}, false
	}
	return s, s.Active()
}

// SaveShare shares the desktop with agents.
func (st State) SaveShare(s Share) error {
	if !s.Active() {
		return errors.New("a share has to end in the future")
	}
	p := st.sharePath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return os.WriteFile(p, append(b, '\n'), 0o600)
}

// Unshare takes the desktop back.
func (st State) Unshare() error {
	if err := os.Remove(st.sharePath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// LoadShare, SaveShare and Unshare are those of bangboo's own directory.
func LoadShare() (Share, bool) { return State{}.LoadShare() }
func SaveShare(s Share) error  { return State{}.SaveShare(s) }
func Unshare() error           { return State{}.Unshare() }

// ErrNotShared is what an agent hears when it reaches for the desktop
// uninvited.
var ErrNotShared = errors.New("the user's own desktop is not shared with agents. They can allow it for a while with `bangboo local share` (add --shell and --files to include commands and files); until then work on a VM desk with desk_new")

// personWindow is how long a person's last action keeps the desk theirs, so
// that a person who is clicking around is never fighting an agent for the
// pointer. hollow uses the same minute after a live view closes.
const personWindow = 60 * time.Second

// Claim records that a person is using the desk now. Agents' actions are
// refused until they stop for a minute, or Release.
func (st State) Claim() error {
	p := st.personPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	if err := os.Chtimes(p, time.Now(), time.Now()); err == nil {
		return nil
	}
	return os.WriteFile(p, nil, 0o600)
}

// Release hands the desk back to agents.
func (st State) Release() error {
	if err := os.Remove(st.personPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// PersonHasIt is whether a person has used the desk in the last minute.
func (st State) PersonHasIt() bool {
	fi, err := os.Stat(st.personPath())
	return err == nil && time.Since(fi.ModTime()) < personWindow
}

// Claim, Release and PersonHasIt are those of bangboo's own directory.
func Claim() error      { return State{}.Claim() }
func Release() error    { return State{}.Release() }
func PersonHasIt() bool { return State{}.PersonHasIt() }

var errPaused = fmt.Errorf("a person has taken this desk over and is using it; wait for them to hand it back (desk_list shows when, screenshots still work)")
