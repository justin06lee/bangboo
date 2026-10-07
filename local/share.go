package local

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/justin06lee/bangboo/hosts"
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

func sharePath() string  { return filepath.Join(hosts.Dir(), "local.json") }
func personPath() string { return filepath.Join(hosts.Dir(), "local.person") }

// LoadShare reads what is shared now; ok is false when nothing is.
func LoadShare() (Share, bool) {
	b, err := os.ReadFile(sharePath())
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
func SaveShare(s Share) error {
	if !s.Active() {
		return errors.New("a share has to end in the future")
	}
	if err := os.MkdirAll(hosts.Dir(), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return os.WriteFile(sharePath(), append(b, '\n'), 0o600)
}

// Unshare takes the desktop back.
func Unshare() error {
	if err := os.Remove(sharePath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// ErrNotShared is what an agent hears when it reaches for the desktop
// uninvited.
var ErrNotShared = errors.New("the user's own desktop is not shared with agents. They can allow it for a while with `bangboo local share` (add --shell and --files to include commands and files); until then work on a VM desk with desk_new")

// personWindow is how long a person's last action keeps the desk theirs, so
// that a person who is clicking around is never fighting an agent for the
// pointer. hollow uses the same minute after a live view closes.
const personWindow = 60 * time.Second

// Claim records that a person is using the desk now. Agents' actions are
// refused until they stop for a minute, or Release.
func Claim() error {
	if err := os.MkdirAll(hosts.Dir(), 0o700); err != nil {
		return err
	}
	p := personPath()
	if err := os.Chtimes(p, time.Now(), time.Now()); err == nil {
		return nil
	}
	return os.WriteFile(p, nil, 0o600)
}

// Release hands the desk back to agents.
func Release() error {
	if err := os.Remove(personPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// PersonHasIt is whether a person has used the desk in the last minute.
func PersonHasIt() bool {
	st, err := os.Stat(personPath())
	return err == nil && time.Since(st.ModTime()) < personWindow
}

// ErrPaused is what an agent hears when a person is using the desk.
var ErrPaused = errors.New("a person has taken this desk over and is using it; wait for them to hand it back (desk_list shows when, screenshots still work)")

// refusal is a part of the desktop the user did not share. It is
// ErrNotShared to errors.Is, with words that say which part.
type refusal string

func (r refusal) Error() string { return string(r) }
func (refusal) Unwrap() error   { return ErrNotShared }

// missing is what the desktop cannot do yet. It is errors.ErrUnsupported to
// errors.Is, with words that say what to do instead.
type missing string

func (m missing) Error() string { return string(m) }
func (missing) Unwrap() error   { return errors.ErrUnsupported }
