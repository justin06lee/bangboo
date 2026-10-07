package gateway

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/justin06lee/bangboo/hosts"
)

// TokenPath is where the master token lives. Whatever starts the gateway
// and whatever mints embed tokens reads it from here, so it never has to
// travel through a command line, a page or a URL.
func TokenPath() string { return filepath.Join(hosts.Dir(), "gateway.token") }

// LoadToken reads the master token, making one on the first run: 32 random
// bytes as hex, in a file only its owner can read.
func LoadToken() (string, error) {
	path := TokenPath()
	for {
		b, err := os.ReadFile(path)
		if err == nil {
			tok := strings.TrimSpace(string(b))
			if len(tok) < 32 {
				// Not overwritten: it is not ours to guess about.
				return "", fmt.Errorf("%s does not hold a token; delete it and start the gateway again to make a new one", path)
			}
			// A token someone else could read is no secret. Tighten it
			// rather than refuse: the owner asked for a gateway, not a chore.
			if st, err := os.Stat(path); err == nil && st.Mode().Perm()&0o077 != 0 {
				_ = os.Chmod(path, 0o600)
			}
			return tok, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return "", err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return "", err
		}
		// O_EXCL: two gateways starting together end up with one token.
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		tok := hex.EncodeToString(raw)
		_, err = f.WriteString(tok + "\n")
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(path)
			return "", err
		}
		return tok, nil
	}
}

// NewToken is a fresh master token that is never written anywhere: for a
// gateway an app starts and talks to alone (bangboo gateway --embedded).
func NewToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

// isMaster compares in constant time.
func isMaster(master, got string) bool {
	return got != "" && subtle.ConstantTimeCompare([]byte(master), []byte(got)) == 1
}

// An embed token is what a page gets instead of the master token: good for
// one desk, for a while, and only for watching it and (unless view-only)
// taking it over. It is made by whoever holds the master token, and lives
// in the gateway's memory, so restarting the gateway ends every one.
const (
	embedPrefix   = "bbe_"
	defaultTTL    = 15 * time.Minute
	maxTTL        = 12 * time.Hour
	maxLiveEmbeds = 10_000
)

type grant struct {
	desk     string // host/id, or local/desktop
	expires  time.Time
	viewOnly bool
}

type embeds struct {
	mu sync.Mutex
	// Keyed by a hash of the token, so the map holds nothing that could be
	// replayed, and finding a token in it takes time that says nothing about
	// how close a guess was.
	m map[[32]byte]grant
}

func newEmbeds() *embeds { return &embeds{m: map[[32]byte]grant{}} }

var errTooManyEmbeds = errors.New("too many live embed tokens; wait for some to expire")

func (e *embeds) mint(desk string, ttl time.Duration, viewOnly bool) (string, time.Time, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	tok := embedPrefix + hex.EncodeToString(raw)
	now := time.Now()
	exp := now.Add(ttl)

	e.mu.Lock()
	defer e.mu.Unlock()
	for k, v := range e.m {
		if now.After(v.expires) {
			delete(e.m, k)
		}
	}
	if len(e.m) >= maxLiveEmbeds {
		return "", time.Time{}, errTooManyEmbeds
	}
	e.m[sha256.Sum256([]byte(tok))] = grant{desk: desk, expires: exp, viewOnly: viewOnly}
	return tok, exp, nil
}

func (e *embeds) lookup(tok string) (grant, bool) {
	if !strings.HasPrefix(tok, embedPrefix) {
		return grant{}, false
	}
	e.mu.Lock()
	v, ok := e.m[sha256.Sum256([]byte(tok))]
	if ok && time.Now().After(v.expires) {
		delete(e.m, sha256.Sum256([]byte(tok)))
		ok = false
	}
	e.mu.Unlock()
	return v, ok
}
