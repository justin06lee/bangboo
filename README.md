<div align="center">

<img src="assets/bangboo.svg" alt="bangboo" width="256" />

# bangboo

**Computers for agents.**<br>
*The bridge between an AI agent and the desks hollow runs. It is an MCP server any harness can start, and the same tools on the command line.*

</div>

---

bangboo gives an agent computers. It knows your
[hollow](https://github.com/justin06lee/hollow) hosts, and there can be any
number of them on your makima or Tailscale networks. It turns what an agent
wants into requests to them: start a desk, read this page, click that,
run a command, bring a file back.

It is one of three pieces. **hollow** runs the VMs, **bangboo** is what the
agent talks to, and [phaethon](https://github.com/justin06lee/phaethon)
installs both and wires bangboo into every harness on a machine. bangboo
works on its own with any hollow host.

## Install

```sh
phaethon install        # the easy way: bangboo, registered with every harness here
```

or from a clone, next to a hollow checkout:

```sh
make                    # build bangboo and install it on your PATH
```

Needs Go 1.26 or newer. Beside `../hollow` it builds against that checkout.
On its own it uses the published hollow module.

## Give it a host

Any x86_64 Linux machine with KVM and systemd can be one, set up from here
over ssh:

```sh
bangboo host check tenet       # can it be one? changes nothing
bangboo host setup tenet       # send it hollow, install it as a service, add it, build its image
```

`tenet` is anything ssh reaches with a key: a makima or Tailscale name, an
address, `user@host`, an alias from `~/.ssh/config`, or `local` for this
machine. Nothing has to be on it first: bangboo carries hollow (the release
binaries do, and `make build` beside a hollow checkout) and sends it, and hollow
installs QEMU itself if it is missing. With no user given it tries root, then
your own login with sudo; a sudo that wants a password asks you at a terminal,
or takes one on stdin (`--sudo-password-stdin`). `--port` and `--idle` are kept
on the host, `--image wait` waits for the image to build (a few minutes, once),
and `--name` names it. Running it again, by the machine or by the host's name,
upgrades it to the hollow this bangboo carries and keeps its settings;
`bangboo host rm tenet --uninstall` takes hollow off it again. An app does the
same with `POST /v1/hosts/setup` (see [Embedding](#embedding)), and a Go
program with the `provision` package.

Or add a host that is already serving:

```sh
bangboo host scan              # hollows answering on your makima and Tailscale networks
bangboo host add hollow1-…     # a connect code, from `hollow connect` on the host
bangboo host ls                # every host, the address it answers at, free memory, images
bangboo host code tenet        # print a host's connect code again
bangboo host rm tenet
```

A scan needs nothing configured. It asks Tailscale and makima for their
peers, falls back to the host routes a mesh installs, and knocks on each one.
Hosts live in `~/.config/bangboo/hosts.json`, readable by you only because
it holds tokens. `BANGBOO_HOME` moves it.

A host is kept with every address it answers at. bangboo uses the first one
that answers as that host, so the same host works from the house over makima
and from a café over Tailscale.

## Store your logins

An agent should never need your password. Store it on the hosts once:

```sh
bangboo secret set github --username octo@example.com --site github.com --totp
bangboo secret import ~/Downloads/passwords.csv   # Chrome, Firefox, Safari, Bitwarden, 1Password
bangboo secret ls
```

`set` asks for the password, and with `--totp` the 2FA seed, without echo.
It stores them on every host bangboo knows, or on one with `--host`. The
agent's `secrets` tool lists the names, accounts and sites, never the
values. The agent types `{{github.username}}`, `{{github}}` and
`{{github.totp}}` (the current code), and the hollow host fills them in on
the way to the desk. Anything the desk sends back has the values replaced by
their placeholders again. A login bound to a site is refused on every other
site, in commands, in terminals and in the address bar. That stops a page
from talking the agent into typing your password somewhere else.
[hollow's README](https://github.com/justin06lee/hollow#secrets) has the
details, and says what the vault does not protect against.

An import binds each login to its site. The export file holds every password
in plain text, so delete it after importing. `--match github` imports only
some logins, and `--dry-run` shows what would be stored.

## Watch it work, and take over

```sh
bangboo view                 # every desk, live, in your browser
bangboo view research        # one desk
```

Click into a desk's screen and you have it: the agent's actions on that desk
wait until you press **Hand back**, and it can still look. That is the way
through a CAPTCHA, a code sent to your phone, or a payment to confirm. The
agent's `desk_view` tool gives you the same link when it needs you. A link
opens once, within fifteen minutes, on any machine that reaches the host.

## Your own desktop

A desk is a VM, so nothing an agent does on one touches your machine. Sometimes
you want the real thing: your logged-in browser, an app that only runs here, or
just a look at your own screen from a browser or another app. That is the desk
called `local`: this machine's screen, pointer and keyboard, with no VM and no
hollow host in between.

```sh
bangboo view local             # your desktop, live, in a browser; click into it to drive it
bangboo local check            # one frame and the pointer: does it work on this machine?
bangboo local share --for 2h   # let agents use it: the screen, pointer and keyboard
bangboo local share --shell --files    # ... and commands, and files
bangboo local unshare          # take it back
```

**You always have it. An agent has it only when you say so.** Nothing an agent
can call widens a share; you run `bangboo local share`, for the time you name
(an hour unless you say, a day at most) and for the parts you name: the screen,
plus `--shell` for commands and `--files` for files. While it is shared it
appears as `local/desktop` in `desk_list` and `hosts`, and `desk_new host=local`
attaches it. A person at the desk always wins: an agent's actions are refused
while you have used the desk in the last minute, and it can still look.
`desk_close` ends the share.

This is consent, not a sandbox. An agent that can see your screen and use your
keyboard can open a terminal, so `--shell` and `--files` keep a well-behaved
agent to what you gave it and no more. Share it with agents you would let sit
at your machine.

What works on it: screenshots, clicks, drags, scrolling, keys, typing, windows
and the clipboard, and with a share that says so, commands and files. What does
not: the browser tools (use `computer` on whichever browser is open), recording,
and `{{secret}}` placeholders, which are filled in by a hollow host. Only the
main display is driven.

- **macOS** needs a cgo build (`make` does it; it needs the Xcode command line
  tools) and two permissions in System Settings > Privacy & Security: Screen
  Recording and Accessibility, granted to the app that runs bangboo (your
  terminal, or the agent harness), which then has to be quit and reopened. When
  one is missing bangboo says which and for what.
- **Linux** needs an X11 session (`DISPLAY`), and `xdotool` for typing and
  `xclip` for the clipboard. Wayland sessions are not driven yet.

To put your desktop in another app, embed `local/desktop`: see
[Embedding](#embedding).

## Your other machines

Any machine running bangboo can serve its desktop to your others. On the
machine whose desktop you want:

```sh
bangboo local serve            # prints a code
```

and on the machine you are sitting at:

```sh
bangboo host add hollow1-…     # the code
```

There it is a host with one desk, `NAME/desktop` (`studio/desktop`, say): in
`desk_list` and `bangboo host ls` beside the VM desks, live in `bangboo view`
and in any gateway, where you watch it, take it over and hand it back as you
would a VM. It answers the way a hollow host does, so everything that reaches a
host reaches it, and it starts no VMs.

It listens on loopback and on your mesh addresses (makima, Tailscale, any
WireGuard tunnel) on port 7078, the way hollow does, and never on the LAN;
`--addr` picks addresses yourself, `--port` the port. **Whoever has the code has
your desktop as you do**: the screen, the keyboard, and commands and files.
`--new-token` turns away everyone who has the old code; `--view-only` serves the
screen and nothing else. On a mesh that proves who each machine is, `--trust
10.77.0.0/16` (makima) or `--trust 100.64.0.0/10` (Tailscale) lets the mesh's
machines in without the code; only trust a network like that, never a LAN,
where anyone can take an address.

Agents on the other machine get it the way agents here get your desktop: only
while you share it **on the machine it belongs to** (`bangboo local share`
there). Every call the tools make says it is an agent's, and the served desktop
holds it to that machine's share; a person, through a gateway, is not held.

## Give it to an agent

phaethon registers it everywhere. By hand, it is a stdio MCP server:

```sh
claude mcp add -s user bangboo -- bangboo mcp       # Claude Code
codex mcp add bangboo -- bangboo mcp                # Codex
gemini mcp add -s user bangboo bangboo mcp          # Gemini CLI
```

and `{"command": "bangboo", "args": ["mcp"]}` under `mcpServers` for Cursor
or Claude Desktop.

## The tools

| Tool | What it does |
|---|---|
| `hosts` | Each host: whether it answers, free memory, desks, images. |
| `desk_new` | Start a desk and wait until it is ready, answering with a screenshot. A name that is already running reattaches. It picks the host with the most free memory. |
| `desk_list` · `desk_use` · `desk_close` | Every desk on every host, and whether you are watching or have it. Switch the current desk. Stop one. |
| `secrets` | The logins you stored: names, accounts, fields and sites, never values. The agent types them as `{{name}}` placeholders. |
| `desk_view` | A live-view link for you, when a step needs a person or you want to watch. |
| `computer` | The screen: `screenshot`, `left_click`, `double_click`, `triple_click`, `right_click`, `mouse_move`, `left_click_drag`, `scroll`, `type`, `key`, `hold_key`, `wait`, `zoom`, `cursor_position`. Every action answers with a settled screenshot. |
| `browser_open` · `browser_read` | A page as text: title, address, visible text in windows, and numbered links, buttons and fields. |
| `browser_click` · `browser_type` | Act on those numbers with real mouse and key events, then answer with the page afterwards. `browser_type` fills in secret placeholders. |
| `browser_eval` | JavaScript in the page, with the value returned as JSON. |
| `shell` | A command on the desk, returning the exit status, stdout and stderr. `background` starts servers and GUI apps. |
| `file_read` · `file_write` · `file_upload` · `file_download` | Files on the desk, and between it and this machine. |
| `windows` | List windows, bring one to the front, or close one. |
| `clipboard` | Read or set the desk's clipboard. |
| `record_start` · `record_stop` | Screen recording, saved here as MP4. |

Some things make agents better at this:

- **Pages come back as text.** For most web work an agent reads words and
  clicks numbered elements instead of guessing coordinates from pixels.
  Numbers are fresh after every action. The page is also on the screen, so
  the agent can switch to `computer` whenever layout matters.
- **`computer` speaks the familiar dialect.** Its actions and arguments are
  those of Anthropic's computer-use tool, which Claude already knows well.
- **Screenshots are sized for vision models.** Desks default to 1280x800,
  which a model takes in without shrinking. A bigger desk is scaled down to
  fit, and every coordinate an agent gives is scaled back. Coordinates
  always mean pixels in the last screenshot.
- **Every action waits for the screen to settle** before it takes its
  screenshot, so the agent sees where a click led, not the frame before.
- **Errors say what to do.** For example: "no desk selected: make one with
  desk_new", "not enough memory on tenet: 300 MB free, close a desk", or
  "element 12 is gone, read the page again".
- **Each connection is its own session.** Two agents on one machine each
  have their own current desk and never act on the other's.

## From the command line

Any program that can run a command can use the same tools:

```sh
bangboo tools                                     # every tool and its arguments
bangboo call desk_new name=research
bangboo call browser_open url=example.com
bangboo call browser_type index=2 text='Alan Turing' submit=true
bangboo call computer action=left_click coordinate=640,400
bangboo call shell command='ls -la'
bangboo call desk_close
bangboo status                                    # hosts and desks at a glance
bangboo view                                      # watch them live
bangboo secret set NAME --site HOST               # a login agents type as {{NAME}}
```

Arguments are `key=value`, where values that parse as JSON are JSON and
comma-separated numbers are a list. You can also pass one JSON object, or
`-` for JSON on stdin. Screenshots are saved to files and their paths
printed. `--json` prints the raw result. The current desk is remembered
between calls, and `BANGBOO_DESK` or `--desk=` overrides it.

## Embedding

`bangboo gateway` serves bangboo over HTTP and WebSocket, so an Electron app, a
website or a program in any language can use the tools and show a desk live:
VM desks on your hollow hosts, and your own desktop as `local/desktop`.

```sh
bangboo gateway                                   # http://127.0.0.1:7077
bangboo gateway --addr 127.0.0.1:7391 --allow-origin http://localhost:3000
```

The first run makes a master token in `~/.config/bangboo/gateway.token`,
readable by you only (`BANGBOO_HOME` moves it). The gateway prints where the
token is and never the token. It stops cleanly on Ctrl-C, handing back any desk
a person had taken over.

**Started by your app.** `bangboo gateway --embedded` is for a program that
runs the gateway as part of itself: it takes a free loopback port, makes a
master token that lives in its memory only, prints one JSON line on stdout when
it is ready, and stops when its stdin closes, which happens by itself when your
program exits, however it exits:

```sh
bangboo gateway --embedded
# {"url":"http://127.0.0.1:51273","token":"c876…","component":"http://127.0.0.1:51273/embed/phaethon-desk.js","version":"v0.4.0","pid":60076}
```

`@phaethon/sdk` (in [js/](js/)) does this for Node, Bun and Electron, with a
client for the API below, the element as a module, and a proxy for apps whose
pages may only talk to their own origin.

**Mint an embed token from your backend.** A page never gets the master token.
It gets an embed token: good for one desk, for a while (`ttl_s`, 900 seconds
unless you say, 12 hours at most), and it works until it expires, so a page can
reload. `desk` is `host/id`, a name, or `local/desktop`. Set `view_only` for a
token that can watch and not touch.

```sh
curl -s -X POST http://127.0.0.1:7077/v1/embed \
  -H "Authorization: Bearer $(cat ~/.config/bangboo/gateway.token)" \
  -d '{"desk": "tenet/ab12cd", "ttl_s": 900, "view_only": false}'
# {"url": "http://127.0.0.1:7077/embed/desk?desk=tenet%2Fab12cd&t=bbe_…",
#  "token": "bbe_…", "expires": "2026-09-28T21:52:40Z", …}
```

**Drop the component into a page.** It is one file with no dependencies, served
by the gateway, and draws the desk on a canvas and sends your pointer and
keyboard back:

```html
<script src="http://127.0.0.1:7077/embed/phaethon-desk.js"></script>
<phaethon-desk src="http://127.0.0.1:7077" desk="tenet/ab12cd" token="bbe_…" controls
               style="width: 100%; height: 480px"></phaethon-desk>
```

| Attribute | |
|---|---|
| `src` | The gateway's URL. Default: the page's own origin. |
| `desk` | `host/id` from `GET /v1/desks`, or `local/desktop`. |
| `token` | An embed token. A master token also works on a page you trust on the same machine: the element trades it for an embed token itself, so it never goes in a URL. |
| `view-only` | Watch, do not touch. |
| `fps` · `quality` · `max-w` | Stream settings: 1 to 30 frames a second, JPEG quality 10 to 95, widest frame. |
| `controls` | A bar with the connection state and a Take over / Hand back button. |

It has `takeOver()` and `handBack()` (both return a promise), `focus()` and
`screenshot()` (a Blob of what is on the canvas). It fires `phaethon-state`
(`connecting`, `live`, `error` or `closed`), `phaethon-frame`, `phaethon-takeover`
and `phaethon-notice` on the element. It reconnects with backoff, and gives up
only when the gateway says it will not let it in: a token that is wrong or
expired, or for another desk, or a desk that is gone. Its styles live in a
shadow root, so yours never reach in and its never leak out. The first click,
key or scroll takes the desk. Hovering does not, so the pointer of a desk
somebody else may be using never follows your mouse. Closing the page hands the
desk back. On a Linux desk the Command key does what Control does; on your own
Mac it stays Command.

**An Electron app.** The main process holds the master token and mints; the
renderer only ever sees the embed token:

```sh
bun add -d electron
```

```js
// main.js
const { app, BrowserWindow, ipcMain } = require('electron');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const GATEWAY = 'http://127.0.0.1:7077';
const master = () => fs.readFileSync(path.join(os.homedir(), '.config/bangboo/gateway.token'), 'utf8').trim();

ipcMain.handle('desk-token', async (_event, desk) => {
  const res = await fetch(`${GATEWAY}/v1/embed`, {
    method: 'POST',
    headers: { Authorization: `Bearer ${master()}` },
    body: JSON.stringify({ desk, ttl_s: 3600 }),
  });
  if (!res.ok) throw new Error((await res.json()).error);
  return (await res.json()).token;
});

app.whenReady().then(() => {
  const win = new BrowserWindow({
    webPreferences: { preload: path.join(__dirname, 'preload.js'), contextIsolation: true },
  });
  win.loadURL('http://localhost:5173'); // your renderer, from a dev server or your own server
});
```

```js
// preload.js: the renderer gets a function that asks for a token, not the master token
const { contextBridge, ipcRenderer } = require('electron');
contextBridge.exposeInMainWorld('bangboo', { deskToken: (desk) => ipcRenderer.invoke('desk-token', desk) });
```

```html
<!-- the renderer -->
<script src="http://127.0.0.1:7077/embed/phaethon-desk.js"></script>
<phaethon-desk id="desk" src="http://127.0.0.1:7077" desk="tenet/ab12cd" controls></phaethon-desk>
<script>
  bangboo.deskToken('tenet/ab12cd').then((t) => document.getElementById('desk').setAttribute('token', t));
</script>
```

```sh
bangboo gateway --allow-origin http://localhost:5173
bunx electron .
```

The renderer needs an origin the gateway knows. A page loaded from `file://` has
none it can vouch for, so it is refused: serve the renderer over http, or from a
custom scheme (`--allow-origin app://main`).

**An iframe.** For a page that wants no script of its own, the URL that
`/v1/embed` answers is a player page: the component, full bleed, for one desk.

```html
<iframe src="http://127.0.0.1:7077/embed/desk?desk=tenet%2Fab12cd&t=bbe_…"
        style="width: 100%; height: 480px; border: 0"></iframe>
```

```sh
bangboo gateway --allow-origin https://app.example.com
```

The player can be framed by the gateway's own pages and by the origins you
named, and by nothing else (`Content-Security-Policy: frame-ancestors`). It
posts `phaethon-state`, `phaethon-takeover` and `phaethon-notice` to the page
around it, and takes `{target: 'phaethon-desk', cmd: 'takeover' | 'handback' | 'focus'}`
from it. `examples/` has both as plain HTML.

**The rest of the API.** Everything is JSON, with `Authorization: Bearer <master token>`.

| Route | |
|---|---|
| `GET /v1/tools` | The tools, as `bangboo tools --json` prints them. |
| `POST /v1/call/{tool}` | Run one; the body is its arguments, the answer is its result. Each `X-Bangboo-Session` value has its own current desk, in memory only. An agent reaching `local/desktop` here is the same gated agent as over MCP. |
| `GET /v1/desks` | Every desk on every host, and `local/desktop`, with its state, OS, size, whether a person has it and how many are watching. |
| `POST /v1/embed` | An embed token for one desk. |
| `GET /v1/desks/{host}/{id}/screenshot` | PNG, or `?format=jpeg&quality=&max_w=`. |
| `POST /v1/desks/{host}/{id}/pause` | `{"paused": true}` takes the desk from agents, `false` gives it back. |
| `GET /v1/desks/{host}/{id}/stream` | A WebSocket, with the embed token (or the master token in a header) and `?fps=&quality=&max_w=&input=0`. |
| `GET /v1/version` | `{"bangboo", "os", "arch"}`. |
| `GET /v1/hosts` | The hosts, never their tokens. |
| `POST /v1/hosts` | `{"code": "hollow1-…", "name": …}` adds one and keeps it; `{"name", "urls", "token", "temporary": true}` adds one this gateway keeps in memory only, for machines your app finds itself. |
| `DELETE /v1/hosts/{name}` | Forget one. |
| `POST /v1/hosts/setup` | `{"machine": "tenet", "name", "port", "idle_s", "image": "start" \| "wait" \| "skip", "sudo_password"}` makes a Linux machine a host over ssh, or upgrades one, as `bangboo host setup` does. The answer is a JSON line per step, then `{"done": true, "result": …}` or `{"done": true, "error": …, "code": "sudo_password"}` when sudo there wants a password nobody gave. It carries on if you stop listening. |
| `POST /v1/hosts/check` | `{"machine": "tenet"}`: whether it can be a host, changing nothing. |
| `POST /v1/hosts/{name}/uninstall` | `{"purge": false, "sudo_password": …}` takes hollow off a host set up from here, and forgets it. |
| `GET /v1/local` | This machine's desktop: whether it can be driven, whether a person has it, and the share. |
| `PUT /v1/local/share` | `{"for_s": 7200, "shell": false, "files": false}` shares it with agents, a day at most, as `bangboo local share` does. |
| `DELETE /v1/local/share` | Takes it back. |

The stream is hollow's: the desk sends a JSON `hello` when its size changes,
then a JPEG for every change and one every five seconds regardless; you send
`{"t": "move" | "down" | "up" | "wheel" | "key" | "type" | "paste", …}` in the
desk's own pixels. The gateway adds `os`, `input` and `held` to the hello, and
`{"t": "takeover"}` and `{"t": "handback"}`. A desk taken over this way is given
back when the socket closes.

**What it lets in.** The gateway listens on loopback, and refuses another
address unless you pass `--unsafe-bind`. It checks the `Host` header, so a
website cannot reach it by pointing a name at 127.0.0.1. It answers a page only
from its own origin or one you gave `--allow-origin`, exactly (scheme, host and
port; no wildcard), for the API, the component and the WebSocket alike. The
master token is in a file, is sent in a header, and is refused in a URL. An embed
token works for one desk, for the player page and that desk's stream and pause,
and nothing else, until it expires; a stream ends with it. Restarting the gateway
ends every embed token. It is plain HTTP, meant for the same machine: put
your own TLS in front of it before it goes further. A token for `local/desktop`
lets its page use your own desktop as you, so make those `view_only` unless you
mean it.

## In your own program

There is nothing to build and no source to carry.

**Go.** The packages are public:

```sh
go get github.com/justin06lee/bangboo@latest
```

| Package | |
|---|---|
| `gateway` | The gateway (`New`, `Serve`, `Embed`), and a desktop served to other machines (`NewHost`, `Listen`, `TrustNetworks`). |
| `local` | This machine's desktop as a desk: `Open(local.Person)`, the share, take-over. |
| `hosts` | The hosts: from `hosts.json`, or kept in memory (`Open("")`, `Temporary`), over your own transport. |
| `provision` | Make a Linux machine a host over ssh: `provision.Host(ctx, reg, "tenet", provision.Options{})`, and `Check`, `Uninstall`. Build with `-tags hollow` and a hollow in `provision/carried/` (`make carry-hollow`) to carry one, or pass it in `Options.Hollow`. |
| `tools` | The tools agents call: `tools.NewSession(reg, "").Call(ctx, "computer", args)`. |
| `mcp` | Those tools as an MCP server over stdio. |
| `desk` | What a desk is to all of them, and hollow's. |

`gateway/example_test.go` has a program that holds the gateway, one that puts a
mesh's desktops in it, and a desktop served to a makima mesh. On a Mac the
desktop is cgo (`CGO_ENABLED=1`, macOS 13 or later), and Screen Recording and
Accessibility are granted to your app, which is what macOS sees running it.
Without cgo the desktop says so, and the rest works.

**Any other language.** Ship the `bangboo` binary with your app, start
`bangboo gateway --embedded`, and use the HTTP API above. From npm, `@phaethon/sdk`
carries the binary for macOS and Linux, and puts it where Electron, Tauri and
`bun build --compile` want it; see [js/README.md](js/README.md).

**Agents in your app.** `bangboo mcp` is the MCP server; give it to the agent
however your harness takes a stdio server, for instance in the Claude Agent SDK:

```js
mcpServers: { bangboo: { command: '/path/to/bangboo', args: ['mcp'] } }
```

## Layout

```
main.go             the CLI: mcp, tools, call, host, status, view, secret, gateway, local
local.go            bangboo local, and bangboo view local
tools/              the tools: desks, the computer, the browser, shell, files, windows, recording, secrets, the live view
desk/               what a desk is to the tools, and hollow's desk
local/              the desktop you are sitting at as a desk: the share, take-over, input, and a display per platform
mcp/                MCP over stdio: the handshake, tools/list, tools/call, cancellation
hosts/              the host registry, and scanning makima and Tailscale for hollows
provision/          making a Linux machine a host over ssh, with the hollow a build carries
gateway/            the HTTP and WebSocket gateway, and the <phaethon-desk> web component it serves
examples/           the component and the player in plain HTML pages
```
