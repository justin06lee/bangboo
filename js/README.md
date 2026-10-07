# @phaethon/sdk

bangboo for apps written in JavaScript and TypeScript: an Electron app with a
Node server, a CLI built with `bun build --compile`, a Tauri app with a React
frontend, a website. It starts bangboo's gateway, shows a live desk in a page
with one element, `<phaethon-desk>`, and hands agents bangboo's tools. There
is no Go to build and nothing to clone: the engine comes as a binary in a
platform package that installs with the SDK.

```sh
bun add @phaethon/sdk        # or npm install, pnpm add
```

bangboo is built for macOS (arm64, x64) and Linux (x64, arm64). The install
fetches the one binary for the machine it runs on: `@phaethon/bangboo-darwin-arm64`
and its siblings are optional dependencies, each marked with its `os` and `cpu`.

The package is ES modules, for Node 20 and later, Bun, and Electron. From
CommonJS, `await import("@phaethon/sdk")`, or `require` it on Node 22.12 and
later, which loads ES modules that way too.

| import | for | what |
| --- | --- | --- |
| `@phaethon/sdk` | Node, Bun, Electron's main process | everything: the engine, the client, the proxy, the types |
| `@phaethon/sdk/client` | anywhere, pages too | `Gateway` and the types; fetch and nothing else |
| `@phaethon/sdk/element` | pages | defines `<phaethon-desk>`, with its TypeScript types |
| `@phaethon/sdk/phaethon-desk.js` | a `<script>` tag | the element's script as it is |

## Three ways in

### 1. A backend starts the gateway

```ts
import { startGateway } from "@phaethon/sdk";

const gw = await startGateway();          // a free port on 127.0.0.1, a fresh master token
const { desks, errors } = await gw.client.desks();

// A page gets an embed token, never the master token: one desk, for a while.
const embed = await gw.client.embed("local", { ttlSeconds: 900, viewOnly: true });
// → { url, token: "bbe_…", expires: Date, desk: "local/desktop", ttlSeconds, viewOnly }

await gw.stop();
```

The gateway is bangboo's own (`bangboo gateway --embedded`). It listens on
loopback, makes a master token that lives in its memory only, and stops when
its stdin closes; stdin is a pipe this process holds, so the gateway stops by
itself when the app goes, however it goes. `stop()` closes the pipe, waits for
live streams to hand back what they held, and sends SIGTERM, then SIGKILL, if
it has to.

```ts
startGateway({
  binary?: string,              // see "Shipping the binary"
  home?: string,                // bangboo's state (BANGBOO_HOME): hosts, the share. Default ~/.config/bangboo
  allowOrigins?: string[],      // pages on other origins that may call it: "http://localhost:5173"
  addr?: string,                // a fixed address, such as "127.0.0.1:7077"
  env?: Record<string, string>,
  onLog?: (line: string) => void,
  timeoutMs?: number,           // for the ready line; default 30 s
}) → Promise<{ url, token, component, version, pid, client: Gateway, stop(), exited }>
```

`token` is there to be read, not printed: logging the object, or turning it
into JSON, leaves it out.

The client works on any gateway, started here or not:

```ts
import { Gateway, GatewayError } from "@phaethon/sdk/client";

const g = new Gateway({ url: "http://127.0.0.1:7077", token, session: "my-app" });

await g.version();                                    // { bangboo, os, arch }
await g.tools();                                      // every tool, with its JSON schema
await g.call("desk_new", { name: "research" });       // { content: [{ type: "text", text }], isError? }
await g.desks();                                      // { desks: DeskRow[], errors?: { host: why } }
await g.desk("tenet/ab12cd");                         // one DeskRow
await g.screenshot("tenet/ab12cd", { format: "jpeg", quality: 70, maxWidth: 1280 });
                                                      // { data: Uint8Array, mime, screenWidth, screenHeight }
await g.takeOver("tenet/ab12cd");                     // agents wait until…
await g.handBack("tenet/ab12cd");
await g.embed("tenet/ab12cd", { ttlSeconds: 600, viewOnly: false });

await g.hosts.list();
await g.hosts.add({ code: "hollow1-…", name: "studio" });
await g.hosts.add({ name: "peer", urls: ["http://10.77.0.4:7070"], token, temporary: true });
await g.hosts.remove("peer");

await g.local.state();                                // { desk, person, share }
await g.local.share({ forSeconds: 3600, shell: false, files: false });   // or { until: Date }
await g.local.unshare();
```

### Giving your users VMs

VM desks run on hollow hosts: x86_64 Linux machines with KVM. Your app can make
any such machine one, over ssh, with nothing installed on it first — the engine
carries hollow and sends it:

```ts
const m = await g.hosts.check("tenet");               // { os, arch, kvm, systemd, hollow?, problem? } — changes nothing
if (m.problem) throw new Error(m.problem);

try {
  const host = await g.hosts.setup({
    machine: "tenet",                                 // anything ssh reaches with a key, or "local"
    image: "start",                                   // start building the image (default), "wait" for it, or "skip"
    onProgress: (step) => console.log(step.message),  // reached root@tenet over ssh · sending hollow · installing it …
  });
  // { host: "tenet", hollow: "v0.3.0", reachable_at, image: "building", … }: agents can desk_new on it
} catch (err) {
  if (err instanceof GatewayError && err.code === "sudo_password") {
    // the login there is not root and its sudo wants a password: ask the person, and
    // call setup again with { sudoPassword }. It goes to sudo on the machine and nowhere else.
  }
}

await g.hosts.setup({ machine: "tenet" });            // again, later: upgrades it, keeps its port and idle timeout
await g.hosts.uninstall("tenet", { purge: false });   // takes hollow off it, and forgets it
```

ssh runs as the user your app runs as, with their keys, agent and
`~/.ssh/config`, and never prompts: a machine that wants a password to log in
is reported, not asked about. With no user given it tries root, then their own
login with sudo. A setup carries on if your app stops listening (a machine half
set up is worse than one finished with nobody watching); call `hosts.list()`
to see how it ended.

A desk is `host/id`, as `desks()` lists it, or `local/desktop` (`"local"` for
short): the machine the gateway runs on. A refusal throws a `GatewayError`
with the gateway's own words and its `status` (0 when it could not be
reached). A tool that fails is not a refusal: it answers with `isError` and
words an agent can act on. `session` names the tools session calls run in,
which is where "the current desk" lives, so two parts of an app that name
different sessions never act on each other's desk.

### 2. A page shows a desk

```ts
import "@phaethon/sdk/element";
```

```html
<phaethon-desk src="http://127.0.0.1:7077" desk="local/desktop" token="bbe_…" controls view-only
               style="display:block;height:480px"></phaethon-desk>
```

The token is an embed token your backend minted with `embed()`. Give the
element the `desk` that `embed()` answered with. The element draws the desk
on a canvas and, unless it is view-only, sends the pointer and keyboard back;
clicking the screen takes the desk over, and agents on it wait until it is
handed back.

| | |
| --- | --- |
| attributes | `src` (the gateway's URL, or a path on the page's own origin such as `/phaethon`; default: the page's origin), `desk`, `token`, `view-only`, `controls`, `fps`, `quality`, `max-w` |
| properties | `src`, `desk`, `token`, `viewOnly`, `controls`; read-only `state`, `held`, `os` |
| methods | `takeOver()`, `handBack()` (promises), `focus()`, `screenshot(type?, quality?)` → `Blob` |
| events | `phaethon-state` `{state, error?, retrying?}`, `phaethon-frame` `{width, height, count}`, `phaethon-takeover` `{held}`, `phaethon-notice` `{message, level}` |
| parts | `root`, `bar`, `stage`, `canvas`, `overlay`, `button`, for `::part()` |

The script is the gateway's own (`gateway/web/phaethon-desk.js`), copied into
the package as it is. Importing it where there is no `customElements` does
nothing, so a page rendered on a server first (Next, Remix, Astro) imports it
at the top like any module. `document.createElement("phaethon-desk")` and
`querySelector("phaethon-desk")` are typed as `PhaethonDeskElement`.

React 19 passes properties and events to custom elements as they are. For
JSX, declare the element once in your app (this package does not touch
React's types, which you may not have):

```ts
import type { PhaethonDeskAttributes, PhaethonDeskElement } from "@phaethon/sdk/element";
declare module "react" { namespace JSX { interface IntrinsicElements {
  "phaethon-desk": React.DetailedHTMLProps<React.HTMLAttributes<PhaethonDeskElement>, PhaethonDeskElement> & PhaethonDeskAttributes } } }
```

```tsx
<phaethon-desk ref={ref} src="/phaethon" desk={embed.desk} token={embed.token} controls
               onphaethon-state={(e) => setState(e.detail.state)} />
```

Without a bundler, load the script with a tag: the gateway serves it at
`/embed/phaethon-desk.js` (that is `gw.component`), or copy
`@phaethon/sdk/phaethon-desk.js` next to your page. Or skip the element: the
`url` from `embed()` is a page of the gateway's own that shows the desk full
bleed, for a plain `<iframe>` (the page's origin has to be one of
`allowOrigins` for the gateway to let itself be framed).

### 3. An agent gets the tools

```ts
import { mcpServer } from "@phaethon/sdk";

mcpServer({ home })   // → { command: "/…/bangboo", args: ["mcp"], env: { BANGBOO_HOME: home } }
```

That is a stdio MCP server, the shape the Claude Agent SDK takes in
`options.mcpServers`, and `claude mcp add-json` too. The agent then has
bangboo's tools: desks on the hosts bangboo knows (start one, list them,
switch), the browser and the computer on a desk (screenshots, clicks,
typing), and commands and files on it.

```ts
import { query } from "@anthropic-ai/claude-agent-sdk";

for await (const m of query({ prompt, options: { mcpServers: { bangboo: mcpServer() } } })) { … }
```

```sh
claude mcp add-json bangboo "$(node -e 'import("@phaethon/sdk").then(m => console.log(JSON.stringify(m.mcpServer())))')"
```

An ACP client wants the server named and its env as a list:

```ts
const s = mcpServer();
const acp = { name: "bangboo", command: s.command, args: s.args, env: Object.entries(s.env).map(([name, value]) => ({ name, value })) };
```

Agents get this machine's own desktop only while the user shares it
(`gw.client.local.share(...)`, or `bangboo local share`), and never while a
person is using it. The hosts and the share live in bangboo's home, so give
`mcpServer` the same `home` as the gateway the app manages them with.

Any other bangboo command runs with `run(args, { binary?, home?, input? })` →
`{ code, stdout, stderr }`, such as `run(["host", "ls", "--json"])`.

## Shipping the binary

`binaryPath()` finds bangboo, in this order:

1. the `binary` option, which then has to exist;
2. the environment variable `PHAETHON_BANGBOO`;
3. a file next to the app's executable (`process.execPath`) called `bangboo`
   or `bangboo-<rust triple>`: a Tauri sidecar, or an app built with
   `bun build --compile`. Not next to `node` or `bun` themselves, whose
   directory is everybody's;
4. the platform package, `@phaethon/bangboo-<platform>-<arch>/bin/bangboo`;
   in Electron, `app.asar` in its path becomes `app.asar.unpacked`.

It throws, naming the package to install, when there is none.

`npx phaethon-sdk path` prints what it found; `npx phaethon-sdk version`
prints the SDK's version and bangboo's.

### Electron

The platform package is in `node_modules`, which electron-builder packs into
`app.asar`, and nothing inside an archive can be run. Unpack it, and the SDK
finds it there by itself:

```yaml
# electron-builder.yml
asarUnpack:
  - node_modules/@phaethon/bangboo-*/**
```

Or ship it as a resource of its own and say where it is:

```yaml
mac:
  extraResources:
    - from: node_modules/@phaethon/bangboo-darwin-${arch}/bin/bangboo
      to: bangboo
linux:
  extraResources:
    - from: node_modules/@phaethon/bangboo-linux-${arch}/bin/bangboo
      to: bangboo
```

```ts
startGateway({ binary: app.isPackaged ? path.join(process.resourcesPath, "bangboo") : undefined });
```

Either way, the binary is the one in `node_modules`, and an install fetches
only the machine's own. To build for another architecture, install its
package too: `npm install --force @phaethon/bangboo-darwin-x64`.

### Tauri

```sh
bunx phaethon-sdk sidecar --out src-tauri/binaries
```

copies bangboo to `src-tauri/binaries/bangboo-<target triple>`, which is the
name Tauri wants for

```json
{ "bundle": { "externalBin": ["binaries/bangboo"] } }
```

Run it before `tauri build` (`beforeBuildCommand`); `--triple
x86_64-apple-darwin` copies another target's binary, from its platform
package. Then start the gateway from the app with the shell plugin (allow
`shell:allow-spawn` for the sidecar in a capability):

```ts
import { Command } from "@tauri-apps/plugin-shell";
import { Gateway, type GatewayReady } from "@phaethon/sdk/client";

const cmd = Command.sidecar("binaries/bangboo", ["gateway", "--embedded", "--allow-origin", location.origin]);
const ready = new Promise<GatewayReady>((resolve) => cmd.stdout.on("data", (line) => resolve(JSON.parse(line))));
const child = await cmd.spawn();          // stdin stays open; bangboo stops when the app does
const { url, token } = await ready;
const gateway = new Gateway({ url, token });
```

A Tauri page is the app's own code rather than a website, so it may hold the
master token; give the element an embed token all the same.

### bun build --compile

An executable built with Bun carries no packages: put bangboo beside it.

```sh
bun build --compile app.ts --outfile dist/app
cp "$(bunx phaethon-sdk path)" dist/bangboo
```

## Pages that may only talk to their own origin

An app whose pages have a CSP like `connect-src 'self'` serves the gateway
under a path of its own instead. `createProxy` passes on only what the
element needs, a desk's stream and the files under `/embed`, and answers 404
to everything else; it rewrites `Host` for the gateway, drops `Origin` (the
app vouches for its pages; the gateway would refuse an origin it was not told
about) and the app's cookies, and adds no credential, so a page gets through
it what its embed token gives it and no more.

```ts
import http from "node:http";
import { createProxy, startGateway } from "@phaethon/sdk";

const gw = await startGateway();
const proxy = createProxy({ target: gw.url, prefix: "/phaethon" });   // target may be a function

const server = http.createServer((req, res) => {
  if (proxy.handleRequest(req, res)) return;
  app(req, res);                                   // your own routes
});
server.on("upgrade", (req, socket, head) => {
  if (!proxy.handleUpgrade(req, socket, head)) socket.destroy();
});
```

```html
<phaethon-desk src="/phaethon" desk="local/desktop" token="bbe_…"></phaethon-desk>
```

`allow: "all"` passes on every route instead; the gateway's own checks still
apply. The proxy drops `Origin`, so an app that accepts WebSockets from pages
on other origins checks `Origin` itself before it calls `handleUpgrade`. The
gateway's player page works behind a prefix too, for an `<iframe>`:
`/phaethon/embed/desk?` plus the query of `embed().url`.

For a fetch-style server (Hono, Next route handlers, `Bun.serve`),
`proxyFetch(request, options)` answers the plain HTTP part, and is `null` for
a request that is the app's:

```ts
const res = await proxyFetch(request, { target: gw.url, prefix: "/phaethon" });
if (res) return res;
```

A WebSocket cannot be passed on with fetch. In `Bun.serve`, upgrade it with
Bun's own API and pipe it to the gateway:

```ts
const prefix = "/phaethon";
const stream = /^\/phaethon\/v1\/desks\/[^/]+\/[^/]+\/stream$/;
type Pipe = { url: string; up?: WebSocket; queue: (string | Buffer)[] };

Bun.serve<Pipe>({
  async fetch(req, server) {
    const url = new URL(req.url);
    if (stream.test(url.pathname) && req.headers.get("upgrade")?.toLowerCase() === "websocket") {
      const to = gw.url.replace(/^http/, "ws") + url.pathname.slice(prefix.length) + url.search;
      return server.upgrade(req, { data: { url: to, queue: [] } }) ? undefined : new Response(null, { status: 400 });
    }
    return (await proxyFetch(req, { target: gw.url, prefix })) ?? app(req);
  },
  websocket: {
    open(ws) {
      const up = new WebSocket(ws.data.url);
      up.binaryType = "arraybuffer";
      up.onopen = () => ws.data.queue.splice(0).forEach((m) => up.send(m));
      up.onmessage = (e) => ws.send(e.data);
      // 4001 is the gateway saying the embed token expired: the element wants to hear it.
      up.onclose = (e) => ws.close(e.code === 1005 || e.code === 1006 ? 1011 : e.code, e.reason);
      ws.data.up = up;
    },
    message(ws, msg) {
      const up = ws.data.up!;
      if (up.readyState === WebSocket.OPEN) up.send(msg);
      else ws.data.queue.push(msg);
    },
    close(ws) {
      ws.data.up?.close();
    },
  },
});
```

## A page that connects to the gateway itself

Start the gateway with the page's origin in `allowOrigins` (exactly as the
browser writes it: `http://localhost:5173`, `tauri://localhost`), and let the
page's CSP reach it, HTTP and WebSocket both:

```
connect-src 'self' http://127.0.0.1:PORT ws://127.0.0.1:PORT;
img-src 'self' blob: data:;
script-src 'self' http://127.0.0.1:PORT;      (only to load the element from the gateway)
frame-src http://127.0.0.1:PORT;              (only for the iframe player)
```

`startGateway()` picks a free port each time, so either write the header from
the backend that knows `gw.url`, fix the port with `addr: "127.0.0.1:7077"`,
or use the proxy above.

## Another machine's desktop

On the machine whose desktop it is:

```ts
import { serveDesktop } from "@phaethon/sdk";

const desk = await serveDesktop({ trust: ["100.64.0.0/10"] });   // loopback and the mesh (Tailscale, makima)
desk.code;     // "hollow1-…": whoever has it has this desktop as you do. Keep it like a password.
```

On the machine with the app:

```ts
await gw.client.hosts.add({ code, name: "studio" });
await gw.client.desks();   // … "studio/desktop"
```

It is then a desk like any other: embed it, watch it, take it over, and give
it to agents, who get it only while its owner shares it on that machine.
`serveDesktop` takes `addrs` (exact `host:port`s; `127.0.0.1:0` for a free
port), `port`, `trust` (networks that prove who their machines are),
`trustNames`, `name`, `viewOnly` (the screen and nothing else) and `newToken`
(turning away everyone who has the old code). A code whose only address is
loopback is accepted only on the machine it names.

## Security, in short

- The master token can do everything, on every desk, the user's own desktop
  included. It stays in the backend: never in a page, never in a URL (the
  gateway refuses it there). `startGateway` makes a new one each time and
  keeps it in memory.
- A page gets an embed token: one desk, for a while (15 minutes unless said,
  12 hours at most), watching and, unless `viewOnly`, taking over. It can do
  nothing else.
- An embed token for `local/desktop` hands the page the user's real screen,
  pointer and keyboard. Make it `viewOnly` unless that is what the page is for.
- The gateway answers loopback, checks the `Host` header against DNS
  rebinding, and answers only its own pages and `allowOrigins`.
- Agents reach the user's own desktop only through a share the user made, for
  as long as it says, and never while a person is using it. A share is
  consent, not a sandbox.

## Developing

```sh
cd js
bun install
bun run build        # dist/: bun build per entry, tsc for the declarations, the element copied from ../gateway/web
bun run typecheck
bun test             # the integration tests use ../build/bangboo: go build -o build/bangboo . at the repo root
```

A release stages one directory per package and publishes them, platform
packages first:

```sh
bun scripts/stage.ts --version 0.3.0 --dist ../dist --out out [--scope @phaethon]
bun scripts/publish.ts --dir out [--dry-run] [--tag latest]
```

`--dist` holds the release binaries, `bangboo-<goos>-<goarch>`; a platform
whose binary is missing is left out with a warning. `--scope` is the one place
the npm scope is chosen: the SDK reads it back from its own name to find the
platform packages. `publish.ts` skips versions already on the registry, and
tags a prerelease `next` unless told otherwise.
