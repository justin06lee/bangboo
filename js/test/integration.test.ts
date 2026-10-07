// Against the real engine, built at the repo root (go build -o build/bangboo .).
//
// Nothing here sends input — no pointer, no keys, no typing, no take-over —
// to local/desktop or to a served desktop: on a developer's machine those are
// the real screen. Streams are opened view-only, read until the hello, and
// closed. Every bangboo here keeps its state in a temporary home, so the
// user's own hosts and share are never touched.

import { afterAll, beforeAll, describe, expect, test } from "bun:test";
import { existsSync } from "node:fs";
import * as http from "node:http";
import { resolve } from "node:path";
import { Gateway, GatewayError } from "../src/client.js";
import { serveDesktop, startGateway, type RunningGateway, type ServedDesktop } from "../src/engine.js";
import { createProxy } from "../src/proxy.js";
import type { StreamHello } from "../src/types.js";
import { BunWebSocket, alive, close, listen, rawUpgrade, tmp } from "./helpers.js";

const binary = resolve(import.meta.dir, "../../build/bangboo");
const have = existsSync(binary);
if (!have) {
  console.warn(`\nskipping the integration tests: there is no engine at ${binary}.\nBuild it at the repo root with: go build -o build/bangboo .\n`);
}

const SERVED = "sdk-test";

describe.skipIf(!have)("the real engine", () => {
  let gw: RunningGateway;
  let desk: ServedDesktop | undefined;
  const logs: string[] = [];

  beforeAll(async () => {
    gw = await startGateway({ binary, home: tmp(), onLog: (l) => logs.push(l) });
  }, 60_000);

  afterAll(async () => {
    await desk?.stop();
    await gw?.stop();
  });

  test("starts on loopback and says its version", async () => {
    expect(gw.url).toMatch(/^http:\/\/127\.0\.0\.1:\d+$/);
    expect(gw.token).toMatch(/^[0-9a-f]{64}$/);
    expect(gw.component).toBe(gw.url + "/embed/phaethon-desk.js");
    const v = await gw.client.version();
    expect(v.bangboo).toBe(gw.version);
    expect(v.os).toBe(process.platform);
    // Nothing it logged holds the token.
    expect(logs.join("\n")).not.toContain(gw.token);
  });

  test("lists this machine's desk, usable or not", async () => {
    const list = await gw.client.desks();
    const local = list.desks.find((d) => d.handle === "local/desktop");
    expect(local).toBeDefined();
    expect(typeof local!.available).toBe("boolean");
    // Without a display it is there anyway, and says why it cannot be used.
    if (!local!.available) expect(local!.error).toBeTruthy();
    expect((await gw.client.desk("local")).handle).toBe("local/desktop");
    expect((await gw.client.tools()).some((t) => t.name === "desk_list")).toBe(true);
  });

  test("adds, lists and removes a host", async () => {
    const row = await gw.client.hosts.add({ name: "sdk-temp", urls: ["http://127.0.0.1:9"], temporary: true });
    expect(row).toMatchObject({ name: "sdk-temp", urls: ["http://127.0.0.1:9"], temporary: true });
    expect((await gw.client.hosts.list()).map((h) => h.name)).toContain("sdk-temp");
    await gw.client.hosts.remove("sdk-temp");
    expect((await gw.client.hosts.list()).map((h) => h.name)).not.toContain("sdk-temp");
    const err = await gw.client.hosts.remove("sdk-temp").catch((e) => e);
    expect(err).toBeInstanceOf(GatewayError);
    expect(err.status).toBe(404);
  });

  test("shares this desktop for a while, and takes it back", async () => {
    const shared = await gw.client.local.share({ forSeconds: 60 });
    expect(shared.share).not.toBeNull();
    const state = await gw.client.local.state();
    expect(state.share).not.toBeNull();
    const left = Date.parse(state.share!.until) - Date.now();
    expect(left).toBeGreaterThan(50_000);
    expect(left).toBeLessThanOrEqual(61_000);
    expect(state.share!.shell).toBeFalsy();
    expect((await gw.client.local.unshare()).share).toBeNull();
    expect((await gw.client.local.state()).share).toBeNull();
  });

  test("mints an embed token, which can do nothing but its desk", async () => {
    const e = await gw.client.embed("local", { ttlSeconds: 120, viewOnly: true });
    expect(e.token).toMatch(/^bbe_[0-9a-f]+$/);
    expect(e.desk).toBe("local/desktop");
    expect(e.viewOnly).toBe(true);
    expect(e.ttlSeconds).toBe(120);
    expect(e.expires.getTime()).toBeGreaterThan(Date.now());
    expect(e.url.startsWith(gw.url + "/embed/desk?")).toBe(true);

    const page = new Gateway({ url: gw.url, token: e.token });
    const err = await page.desks().catch((x) => x);
    expect(err).toBeInstanceOf(GatewayError);
    expect(err.status).toBe(403);
    expect(err.message).toContain("master token");
  });

  test("answers a wrong handle with the gateway's own words", async () => {
    const err = await gw.client.desk("nohost/x").catch((e) => e);
    expect(err).toBeInstanceOf(GatewayError);
    expect(err.status).toBe(404);
    expect(err.message).toContain("nohost");
  });

  test("checks a machine, and turns down one that cannot be a host, changing nothing", async () => {
    // The machine the tests run on, reached without ssh. A Mac is not a
    // host, so it is set up too, to see it turned down; a Linux machine might
    // be one, so there it is only checked.
    const m = await gw.client.hosts.check("local");
    expect(m.os).toBeTruthy();
    expect(typeof m.kvm).toBe("boolean");
    if (process.platform !== "darwin") return;
    expect(m.os).toBe("Darwin");
    expect(m.problem).toContain("Linux");
    const before = (await gw.client.hosts.list()).map((h) => h.name);
    const steps: string[] = [];
    const err = await gw.client.hosts.setup({ machine: "local", image: "skip", onProgress: (s) => steps.push(s.stage) }).catch((e) => e);
    expect(err).toBeInstanceOf(GatewayError);
    expect(err.message).toMatch(/Linux|carries no hollow/);
    expect((await gw.client.hosts.list()).map((h) => h.name)).toEqual(before);
  });

  test("serves this desktop, with a connect code", async () => {
    desk = await serveDesktop({ binary, home: tmp(), addrs: ["127.0.0.1:0"] });
    expect(desk.code.startsWith("hollow1-")).toBe(true);
    expect(desk.listening[0]).toMatch(/^127\.0\.0\.1:\d+$/);
    expect(desk.urls).toEqual([`http://${desk.listening[0]}`]);
    expect(desk.name).toBeTruthy();
  }, 60_000);

  test("another gateway adds it by code, and lists NAME/desktop", async () => {
    const row = await gw.client.hosts.add({ code: desk!.code, name: SERVED });
    expect(row.name).toBe(SERVED);
    expect(row.urls).toEqual(desk!.urls);
    const list = await gw.client.desks();
    expect(list.errors?.[SERVED]).toBeUndefined();
    expect(list.desks.map((d) => d.handle)).toContain(`${SERVED}/desktop`);
  }, 30_000);

  test("a page's stream through the proxy says hello (view-only, nothing sent)", async () => {
    const e = await gw.client.embed(`${SERVED}/desktop`, { viewOnly: true, ttlSeconds: 60 });
    const proxy = createProxy({ target: gw.url, prefix: "/phaethon" });
    const app = http.createServer((req, res) => {
      if (!proxy.handleRequest(req, res)) res.end("app");
    });
    app.on("upgrade", (req, socket, head) => {
      if (!proxy.handleUpgrade(req, socket, head)) socket.destroy();
    });
    const port = await listen(app);
    const path = `/phaethon/v1/desks/${SERVED}/desktop/stream?t=${e.token}&input=0&fps=1&max_w=320`;
    try {
      const first = await new Promise<{ hello?: StreamHello; closed?: string }>((done) => {
        const sock = new BunWebSocket(`ws://127.0.0.1:${port}${path}`, { headers: { Origin: "http://app.example" } });
        const timer = setTimeout(() => {
          sock.close();
          done({ closed: "no message within 20s" });
        }, 20_000);
        sock.onmessage = (ev) => {
          if (typeof ev.data !== "string") return;
          clearTimeout(timer);
          sock.close();
          done({ hello: JSON.parse(ev.data) as StreamHello });
        };
        sock.onclose = (ev) => {
          clearTimeout(timer);
          done({ closed: `closed ${ev.code} ${ev.reason}` });
        };
      });
      if (first.hello) {
        expect(first.hello.type).toBe("hello");
        expect(first.hello.desk).toBe(`${SERVED}/desktop`);
        expect(first.hello.input).toBe(false);
        expect(first.hello.held).toBe(false);
        expect(first.hello.screen_w).toBeGreaterThan(0);
        expect(first.hello.frame_w).toBeLessThanOrEqual(320);
        return;
      }
      // No hello: the screen could not be captured here (no permission, no
      // display). The gateway must then have refused the upgrade in words.
      const ws = rawUpgrade(port, path);
      const answer = await ws.answered;
      ws.close();
      console.warn(`\nno stream from the served desktop (${first.closed}); the gateway said ${answer.status}: ${answer.body}\n`);
      expect(answer.status).toBeGreaterThanOrEqual(400);
      expect(JSON.parse(answer.body).error).toBeTruthy();
    } finally {
      await close(app);
    }
  }, 60_000);

  test("stop() ends both, and they exit", async () => {
    await gw.client.hosts.remove(SERVED);
    const d = desk!;
    await d.stop();
    expect(await d.exited).toBe(0);
    expect(alive(d.pid)).toBe(false);
    await gw.stop();
    expect(await gw.exited).toBe(0);
    expect(alive(gw.pid)).toBe(false);
  }, 30_000);
});
