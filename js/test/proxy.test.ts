import { afterAll, beforeEach, describe, expect, test } from "bun:test";
import { createHash } from "node:crypto";
import * as http from "node:http";
import type { Duplex } from "node:stream";
import { createProxy, proxyFetch, type ProxyOptions } from "../src/proxy.js";
import { BunWebSocket, close, listen, maskedText, rawUpgrade, readFrames, request, textFrame } from "./helpers.js";

// The gateway's stand-in: it records what reached it, answers plain requests
// with what it saw, and takes WebSockets, saying first what it saw and then
// echoing. It is node:http with the handshake done by hand, which, as Go's
// server does, reads bytes that came in right behind the upgrade request.
interface Seen {
  method: string;
  url: string;
  host: string | null;
  origin: string | null;
  cookie: string | null;
  authorization: string | null;
  custom: string | null;
  body: string;
}
let seen: Seen[] = [];

const one = (v: string | string[] | undefined) => (Array.isArray(v) ? v.join(", ") : (v ?? null));
const seenOf = (req: http.IncomingMessage, body: string): Seen => ({
  method: req.method ?? "",
  url: req.url ?? "",
  host: one(req.headers.host),
  origin: one(req.headers.origin),
  cookie: one(req.headers.cookie),
  authorization: one(req.headers.authorization),
  custom: one(req.headers["x-custom"]),
  body,
});

const upstream = http.createServer(async (req, res) => {
  let body = "";
  for await (const chunk of req) body += chunk;
  const s = seenOf(req, body);
  seen.push(s);
  if ((req.url ?? "").split("?")[0]!.endsWith("/stream")) {
    res.writeHead(426, { "Content-Type": "application/json" });
    res.end(JSON.stringify({ error: "this is a WebSocket" }));
    return;
  }
  res.writeHead(200, { "Content-Type": "application/json", "X-From": "gateway" });
  res.end(JSON.stringify(s));
});
upstream.on("upgrade", (req: http.IncomingMessage, socket: Duplex, head: Buffer) => {
  const s = seenOf(req, "");
  seen.push(s);
  socket.on("error", () => {});
  const accept = createHash("sha1").update(`${req.headers["sec-websocket-key"]}258EAFA5-E914-47DA-95CA-C5AB0DC85B11`).digest("base64");
  socket.write(`HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: ${accept}\r\n\r\n`);
  socket.write(textFrame(JSON.stringify({ type: "hello", seen: s })));
  let buf: Buffer = Buffer.from(head);
  const take = (d: Buffer) => {
    buf = Buffer.concat([buf, d]);
    const r = readFrames(buf);
    buf = r.rest;
    for (const f of r.frames) {
      if (f.opcode === 8) socket.end();
      else if (f.opcode === 1) socket.write(textFrame("echo:" + f.data.toString()));
    }
  };
  socket.on("data", take);
  take(Buffer.alloc(0));
});
const upstreamPort = await listen(upstream);
const gatewayURL = `http://127.0.0.1:${upstreamPort}`;
const gatewayHost = `127.0.0.1:${upstreamPort}`;

// The app: its own routes, and the gateway under /phaethon.
async function app(options: Partial<ProxyOptions> = {}) {
  const proxy = createProxy({ target: gatewayURL, prefix: "/phaethon", ...options });
  const server = http.createServer((req, res) => {
    if (proxy.handleRequest(req, res)) return;
    res.end("the app's own: " + req.url);
  });
  server.on("upgrade", (req, socket, head) => {
    if (!proxy.handleUpgrade(req, socket, head)) socket.end("HTTP/1.1 400 Bad Request\r\nConnection: close\r\n\r\n");
  });
  const port = await listen(server);
  return { port, server };
}

const viewer = await app();
const everything = await app({ allow: "all", prefix: "/phaethon/" });
afterAll(async () => {
  await close(viewer.server);
  await close(everything.server);
  await close(upstream);
});

beforeEach(() => {
  seen = [];
});

const pageHeaders = { Origin: "http://app.example", Cookie: "session=app-secret", "X-Custom": "kept", Authorization: "Bearer bbe_page" };

describe("createProxy, plain HTTP", () => {
  test("passes /embed files on, prefix stripped, Host the gateway's, Origin and cookies dropped", async () => {
    const r = await request(viewer.port, "GET", "/phaethon/embed/phaethon-desk.js?v=1", pageHeaders);
    expect(r.status).toBe(200);
    expect(r.headers["x-from"]).toBe("gateway");
    const s = JSON.parse(r.body) as Seen;
    expect(s.url).toBe("/embed/phaethon-desk.js?v=1");
    expect(s.host).toBe(gatewayHost);
    expect(s.origin).toBeNull();
    expect(s.cookie).toBeNull();
    expect(s.custom).toBe("kept");
    // What the page itself sent goes on; nothing is added.
    expect(s.authorization).toBe("Bearer bbe_page");
    const bare = await request(viewer.port, "GET", "/phaethon/embed/desk?desk=local%2Fdesktop&t=bbe_1");
    expect((JSON.parse(bare.body) as Seen).authorization).toBeNull();
  });

  test("passes on a plain GET of a stream, which is how the element learns why a socket failed", async () => {
    const r = await request(viewer.port, "GET", "/phaethon/v1/desks/tenet/ab12/stream?t=bbe_1&input=0");
    expect(r.status).toBe(426);
    expect(seen[0]!.url).toBe("/v1/desks/tenet/ab12/stream?t=bbe_1&input=0");
  });

  test("refuses everything else under the prefix without asking the gateway", async () => {
    const refused: Array<[string, string]> = [
      ["GET", "/phaethon/v1/desks"],
      ["GET", "/phaethon/v1/desks/tenet/ab12"],
      ["GET", "/phaethon/v1/desks/tenet/ab12/screenshot"],
      ["POST", "/phaethon/v1/desks/tenet/ab12/pause"],
      ["POST", "/phaethon/v1/embed"],
      ["GET", "/phaethon/v1/hosts"],
      ["GET", "/phaethon/v1/version"],
      ["PUT", "/phaethon/v1/local/share"],
      ["POST", "/phaethon/v1/call/shell"],
      ["DELETE", "/phaethon/embed/phaethon-desk.js"],
      ["POST", "/phaethon/v1/desks/tenet/ab12/stream"],
      ["GET", "/phaethon/"],
      ["GET", "/phaethon"],
      ["GET", "/phaethon/embed/../v1/hosts"],
      ["GET", "/phaethon/v1/desks/../../v1/x/stream"],
      ["GET", "/phaethon/v1/desks/a/%2e%2e/stream"],
      ["GET", "/phaethon/v1/desks/a%2Fb/c/stream"],
      ["GET", "/phaethon/v1/desks/a/b/c/stream"],
      ["GET", "/phaethon/embed/a/b"],
    ];
    for (const [method, path] of refused) {
      const r = await request(viewer.port, method, path, pageHeaders);
      expect([method, path, r.status]).toEqual([method, path, 404]);
      expect(JSON.parse(r.body).error).toContain("not here");
    }
    expect(seen).toHaveLength(0);
  });

  test("leaves what is not under the prefix to the app", async () => {
    for (const path of ["/", "/api/things", "/phaethonx/embed/a", "/embed/phaethon-desk.js"]) {
      const r = await request(viewer.port, "GET", path);
      expect(r.body).toBe("the app's own: " + path);
    }
    expect(seen).toHaveLength(0);
  });

  test('allow: "all" passes on every route, bodies too, still without Origin', async () => {
    const body = JSON.stringify({ desk: "local", view_only: true });
    const r = await request(everything.port, "POST", "/phaethon/v1/embed", { ...pageHeaders, "Content-Type": "application/json" }, body);
    const s = JSON.parse(r.body) as Seen;
    expect(s.method).toBe("POST");
    expect(s.url).toBe("/v1/embed");
    expect(s.body).toBe(body);
    expect(s.origin).toBeNull();
    expect(s.host).toBe(gatewayHost);
  });

  test("the target may be a function, read at each request", async () => {
    let target = "http://127.0.0.1:1";
    const proxy = createProxy({ target: () => target, prefix: "/p" });
    const server = http.createServer((req, res) => void proxy.handleRequest(req, res));
    const port = await listen(server);
    try {
      const down = await request(port, "GET", "/p/embed/x");
      expect(down.status).toBe(502);
      expect(JSON.parse(down.body).error).toContain("the gateway did not answer");
      target = gatewayURL;
      const up = await request(port, "GET", "/p/embed/x");
      expect(up.status).toBe(200);
    } finally {
      await close(server);
    }
  });
});

describe("createProxy, WebSocket", () => {
  test("pipes a stream both ways, with the head, Host rewritten and Origin and cookies dropped", async () => {
    const ws = rawUpgrade(
      viewer.port,
      "/phaethon/v1/desks/tenet/ab12/stream?t=bbe_1",
      ["Origin: http://app.example", "Cookie: session=app-secret"],
      // In the same write as the upgrade: Node hands it over as `head`.
      maskedText("early"),
    );
    const a = await ws.answered;
    expect(a.status).toBe(101);
    const [hello, early] = await ws.frames(2);
    const h = JSON.parse(hello!.data.toString());
    expect(h.type).toBe("hello");
    expect(h.seen.url).toBe("/v1/desks/tenet/ab12/stream?t=bbe_1");
    expect(h.seen.host).toBe(gatewayHost);
    expect(h.seen.origin).toBeNull();
    expect(h.seen.cookie).toBeNull();
    expect(early!.data.toString()).toBe("echo:early");
    ws.send(maskedText("later"));
    const frames = await ws.frames(3);
    expect(frames[2]!.data.toString()).toBe("echo:later");
    ws.close();
  });

  test("works for a browser-style client too", async () => {
    const sock = new BunWebSocket(`ws://127.0.0.1:${viewer.port}/phaethon/v1/desks/local/desktop/stream?t=bbe_1`, {
      headers: { Origin: "http://app.example" },
    });
    const got: string[] = [];
    await new Promise<void>((resolve, reject) => {
      sock.onmessage = (ev) => {
        got.push(String(ev.data));
        if (got.length === 1) sock.send("hi");
        if (got.length === 2) resolve();
      };
      sock.onerror = () => reject(new Error("socket failed"));
    });
    sock.close();
    expect(JSON.parse(got[0]!).seen.origin).toBeNull();
    expect(got[1]).toBe("echo:hi");
  });

  test("refuses an upgrade of anything but a stream", async () => {
    for (const path of ["/phaethon/v1/desks", "/phaethon/embed/desk", "/phaethon/v1/desks/a/b/c/stream"]) {
      const ws = rawUpgrade(viewer.port, path);
      const a = await ws.answered;
      expect([path, a.status]).toEqual([path, 404]);
      ws.close();
    }
    expect(seen).toHaveLength(0);
  });

  test("leaves an upgrade outside the prefix to the app", async () => {
    const ws = rawUpgrade(viewer.port, "/socket");
    expect((await ws.answered).status).toBe(400);
    ws.close();
    expect(seen).toHaveLength(0);
  });

  test("says 502 when the gateway is not there", async () => {
    const proxy = createProxy({ target: "http://127.0.0.1:1", prefix: "/p" });
    const server = http.createServer();
    server.on("upgrade", (req, socket, head) => proxy.handleUpgrade(req, socket, head));
    const port = await listen(server);
    try {
      const ws = rawUpgrade(port, "/p/v1/desks/a/b/stream");
      const a = await ws.answered;
      expect(a.status).toBe(502);
      expect(JSON.parse(a.body).error).toContain("the gateway did not answer");
      ws.close();
    } finally {
      await close(server);
    }
  });
});

describe("proxyFetch", () => {
  const opts = { target: gatewayURL, prefix: "/phaethon" };
  const req = (path: string, init?: RequestInit) => new Request("http://app.example" + path, init);

  test("is null outside the prefix", async () => {
    expect(await proxyFetch(req("/api"), opts)).toBeNull();
    expect(await proxyFetch(req("/phaethonx/embed/a"), opts)).toBeNull();
  });

  test("passes on what a viewer needs, with Host the gateway's and no Origin", async () => {
    const res = (await proxyFetch(req("/phaethon/embed/player.js?x=1", { headers: pageHeaders }), opts))!;
    expect(res.status).toBe(200);
    expect(res.headers.get("x-from")).toBe("gateway");
    const s = (await res.json()) as Seen;
    expect(s.url).toBe("/embed/player.js?x=1");
    expect(s.host).toBe(gatewayHost);
    expect(s.origin).toBeNull();
    expect(s.cookie).toBeNull();
    expect(s.custom).toBe("kept");
  });

  test("refuses the rest", async () => {
    for (const [method, path] of [
      ["GET", "/phaethon/v1/desks"],
      ["POST", "/phaethon/v1/embed"],
      ["GET", "/phaethon/v1/hosts"],
    ] as const) {
      const res = (await proxyFetch(req(path, { method }), opts))!;
      expect(res.status).toBe(404);
    }
    expect(seen).toHaveLength(0);
  });

  test("cannot upgrade, and says so", async () => {
    const res = (await proxyFetch(req("/phaethon/v1/desks/a/b/stream", { headers: { Upgrade: "websocket", Connection: "Upgrade" } }), opts))!;
    expect(res.status).toBe(501);
    expect((await res.json()).error).toContain("WebSocket");
  });

  test('allow: "all" passes bodies on', async () => {
    const res = (await proxyFetch(req("/phaethon/v1/embed", { method: "POST", body: '{"desk":"local"}', headers: pageHeaders }), { ...opts, allow: "all" }))!;
    const s = (await res.json()) as Seen;
    expect(s.body).toBe('{"desk":"local"}');
    expect(s.origin).toBeNull();
  });

  test("says 502 when the gateway is not there", async () => {
    const res = (await proxyFetch(req("/phaethon/embed/x"), { ...opts, target: "http://127.0.0.1:1" }))!;
    expect(res.status).toBe(502);
  });
});
