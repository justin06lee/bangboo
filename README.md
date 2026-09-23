<div align="center">

<img src="assets/bangboo.svg" alt="bangboo" width="620" />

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
| `desk_list` · `desk_use` · `desk_close` | Every desk on every host. Switch the current desk. Stop one. |
| `computer` | The screen: `screenshot`, `left_click`, `double_click`, `triple_click`, `right_click`, `mouse_move`, `left_click_drag`, `scroll`, `type`, `key`, `hold_key`, `wait`, `zoom`, `cursor_position`. Every action answers with a settled screenshot. |
| `browser_open` · `browser_read` | A page as text: title, address, visible text in windows, and numbered links, buttons and fields. |
| `browser_click` · `browser_type` | Act on those numbers with real mouse and key events, then answer with the page afterwards. |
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
```

Arguments are `key=value`, where values that parse as JSON are JSON and
comma-separated numbers are a list. You can also pass one JSON object, or
`-` for JSON on stdin. Screenshots are saved to files and their paths
printed. `--json` prints the raw result. The current desk is remembered
between calls, and `BANGBOO_DESK` or `--desk=` overrides it.

## Layout

```
main.go             the CLI: mcp, tools, call, host, status
internal/tools      the tools: desks, the computer, the browser, shell, files, windows, recording
internal/mcp        MCP over stdio: the handshake, tools/list, tools/call, cancellation
internal/hosts      the host registry, and scanning makima and Tailscale for hollows
```
