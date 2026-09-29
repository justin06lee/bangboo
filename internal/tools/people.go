package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	deskpkg "github.com/justin06lee/bangboo/internal/desk"
	"github.com/justin06lee/hollow/api"
)

// The tools here are about the person on the other side: the credentials
// they have left for an agent to use, and a way for them to see a desk and
// take it over.

func runSecrets(ctx context.Context, s *Session, _ json.RawMessage) (Result, error) {
	list := s.reg.List()
	if len(list) == 0 {
		return Result{}, errNoHosts
	}
	type row struct {
		host    string
		secrets []api.Secret
		err     error
	}
	rows := make([]row, len(list))
	var wg sync.WaitGroup
	for i, h := range list {
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			rows[i].host = name
			c, err := s.reg.Client(name)
			if err == nil {
				rows[i].secrets, err = c.Secrets(ctx)
			}
			rows[i].err = err
		}(i, h.Name)
	}
	wg.Wait()
	var b strings.Builder
	total := 0
	for _, r := range rows {
		if r.err != nil {
			fmt.Fprintf(&b, "%s: %v\n", r.host, r.err)
			continue
		}
		if len(r.secrets) == 0 {
			fmt.Fprintf(&b, "%s: no secrets stored\n", r.host)
			continue
		}
		fmt.Fprintf(&b, "%s:\n", r.host)
		for _, sec := range r.secrets {
			total++
			fmt.Fprintf(&b, "  {{%s}}", sec.Name)
			if sec.Username != "" {
				fmt.Fprintf(&b, " — account %s", sec.Username)
			}
			var ph []string
			if sec.Username != "" {
				ph = append(ph, "{{"+sec.Name+".username}}")
			}
			for _, f := range sec.Fields {
				switch f {
				case "password":
					ph = append(ph, "{{"+sec.Name+"}}")
				case "totp":
					ph = append(ph, "{{"+sec.Name+".totp}} (current code)")
				default:
					ph = append(ph, "{{"+sec.Name+"."+f+"}}")
				}
			}
			fmt.Fprintf(&b, "; type %s", strings.Join(ph, ", "))
			if len(sec.Sites) > 0 {
				fmt.Fprintf(&b, "; only on %s", strings.Join(sec.Sites, ", "))
			} else {
				b.WriteString("; anywhere, including shell commands")
			}
			b.WriteString("\n")
		}
	}
	if total == 0 {
		b.WriteString("\nThere is nothing to log in with. For a login you need, ask the user to store it — `bangboo secret set NAME --username U --site HOST` — or to log in themselves through desk_view.")
	} else {
		b.WriteString("\nA secret lives on its host: it only fills in on desks there.")
	}
	return ok(text("%s", strings.TrimRight(b.String(), "\n")))
}

func runDeskView(ctx context.Context, s *Session, args json.RawMessage) (Result, error) {
	var a struct {
		Desk string `json:"desk"`
		All  bool   `json:"all"`
	}
	if err := decode(args, &a); err != nil {
		return Result{}, err
	}
	var (
		url  string
		what string
	)
	if a.All && a.Desk == "" && s.getCurrent() == "" {
		list := s.reg.List()
		if len(list) != 1 {
			return Result{}, errors.New("which host? pass desk (host/id) to pick one, or all with a desk on the host you mean")
		}
		c, err := s.reg.Client(list[0].Name)
		if err != nil {
			return Result{}, err
		}
		if url, err = c.ViewURL(ctx, ""); err != nil {
			return Result{}, err
		}
		what = "every desk on " + list[0].Name
	} else {
		t, err := s.desk(ctx, a.Desk)
		if err != nil {
			return Result{}, err
		}
		if isLocal(t.handle()) {
			return ok(text("That is the user's own desktop, and they are at it: it is already in front of them. " +
				"If they want to watch or drive it from a browser or another app, `bangboo view local` opens it."))
		}
		v, isViewer := t.d.(deskpkg.Viewer)
		if !isViewer {
			return Result{}, fmt.Errorf("desk %s has no live view", t.handle())
		}
		what = "desk " + t.handle()
		if a.All {
			what = "every desk on " + t.host
		}
		if url, err = v.ViewURL(ctx, a.All); err != nil {
			return Result{}, err
		}
	}
	return ok(text("Live view of %s:\n%s\n\nGive the user this link. It opens once, within 15 minutes, in a browser on a machine that reaches the host (their makima or Tailscale network). "+
		"When they click into the screen they take the desk over and your actions on it wait until they press Hand back.", what, url))
}
