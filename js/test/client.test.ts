import { afterAll, beforeEach, describe, expect, test } from "bun:test";
import { Gateway, GatewayError, deskPath } from "../src/client.js";

// A fake gateway: it records each request exactly as it arrived and answers
// from a table keyed by method and raw path.
interface Seen {
  method: string;
  path: string;
  search: string;
  headers: Headers;
  body: string;
}
let seen: Seen[] = [];
let answers: Record<string, () => Response> = {};

const fake = Bun.serve({
  port: 0,
  hostname: "127.0.0.1",
  async fetch(req) {
    const u = new URL(req.url);
    seen.push({ method: req.method, path: u.pathname, search: u.search, headers: req.headers, body: await req.text() });
    const a = answers[`${req.method} ${u.pathname}`];
    return a ? a() : Response.json({ error: "no such route" }, { status: 404 });
  },
});
afterAll(() => fake.stop(true));

const base = `http://127.0.0.1:${fake.port}`;
const json = (v: unknown, status = 200) => () => Response.json(v, { status });
const gw = new Gateway({ url: base + "/", token: "master-token" });
const row = { handle: "tenet/ab12", host: "tenet", id: "ab12", name: "x", state: "ready", os: "linux", width: 1, height: 1, paused: false, watchers: 0, available: true };

beforeEach(() => {
  seen = [];
  answers = {};
});

describe("handles", () => {
  test("are two path segments, each escaped on its own", () => {
    expect(deskPath("tenet/ab12")).toBe("/v1/desks/tenet/ab12");
    expect(deskPath("my host/a b")).toBe("/v1/desks/my%20host/a%20b");
    expect(deskPath("h/i#d?x=1&y")).toBe("/v1/desks/h/i%23d%3Fx%3D1%26y");
    expect(deskPath("h/100%")).toBe("/v1/desks/h/100%25");
    expect(deskPath("local")).toBe("/v1/desks/local/desktop");
    expect(deskPath("local/desktop")).toBe("/v1/desks/local/desktop");
  });

  test("anything else is refused before a request is made", async () => {
    for (const bad of ["", "tenet", "a/b/c", "/ab", "a/", "a/..", "../b", "a/."]) {
      expect(() => deskPath(bad)).toThrow(TypeError);
    }
    expect(() => gw.desk("a/b/c")).toThrow(/not a desk handle/);
    expect(seen).toHaveLength(0);
  });

  test("reach the gateway as they were escaped", async () => {
    answers["GET /v1/desks/my%20host/a%2Fb"] = json(row);
    // A slash inside an id is not a handle: refused, never sent as a third segment.
    expect(() => gw.desk("my host/a/b")).toThrow(TypeError);
    answers["GET /v1/desks/my%20host/a%23b"] = json(row);
    expect(await gw.desk("my host/a#b")).toEqual(row);
    expect(seen[0]!.path).toBe("/v1/desks/my%20host/a%23b");
  });
});

describe("requests", () => {
  test("carry the token, and the trailing slash of the URL is dropped", async () => {
    answers["GET /v1/version"] = json({ bangboo: "v1", os: "darwin", arch: "arm64" });
    expect(gw.url).toBe(base);
    expect(await gw.version()).toEqual({ bangboo: "v1", os: "darwin", arch: "arm64" });
    expect(seen[0]!.headers.get("authorization")).toBe("Bearer master-token");
  });

  test("the token is not on the client for anyone to print", () => {
    expect(Bun.inspect(gw)).not.toContain("master-token");
    expect(JSON.stringify(gw)).not.toContain("master-token");
  });

  test("tools and desks", async () => {
    answers["GET /v1/tools"] = json([{ name: "desk_list", description: "d", inputSchema: {} }]);
    answers["GET /v1/desks"] = json({ desks: [row], errors: { far: "unreachable" } });
    expect((await gw.tools())[0]!.name).toBe("desk_list");
    const list = await gw.desks();
    expect(list.desks[0]!.handle).toBe("tenet/ab12");
    expect(list.errors).toEqual({ far: "unreachable" });
  });

  test("call sends the arguments and names the session", async () => {
    answers["POST /v1/call/desk_new"] = json({ content: [{ type: "text", text: "ok" }] });
    answers["POST /v1/call/shell"] = json({ content: [{ type: "text", text: "no" }], isError: true });
    expect(await gw.call("desk_new", { name: "research" }, { session: "app-1" })).toEqual({ content: [{ type: "text", text: "ok" }] });
    expect(seen[0]!.headers.get("x-bangboo-session")).toBe("app-1");
    expect(seen[0]!.headers.get("content-type")).toBe("application/json");
    expect(JSON.parse(seen[0]!.body)).toEqual({ name: "research" });

    // A tool's failure is its answer, not a thrown error.
    expect((await gw.call("shell")).isError).toBe(true);
    expect(seen[1]!.body).toBe("{}");
    expect(seen[1]!.headers.get("x-bangboo-session")).toBeNull();

    const s = new Gateway({ url: base, token: "t", session: "mine" });
    await s.call("desk_new");
    expect(seen[2]!.headers.get("x-bangboo-session")).toBe("mine");
  });

  test("screenshot asks with a query and reads the geometry from the headers", async () => {
    answers["GET /v1/desks/local/desktop/screenshot"] = () =>
      new Response(new Uint8Array([0xff, 0xd8, 0xff]), {
        headers: { "Content-Type": "image/jpeg", "X-Screen-Width": "2560", "X-Screen-Height": "1600" },
      });
    const shot = await gw.screenshot("local", { format: "jpeg", quality: 50, maxWidth: 800 });
    expect(seen[0]!.search).toBe("?format=jpeg&quality=50&max_w=800");
    expect(shot.mime).toBe("image/jpeg");
    expect([...shot.data]).toEqual([0xff, 0xd8, 0xff]);
    expect(shot.screenWidth).toBe(2560);
    expect(shot.screenHeight).toBe(1600);
    await gw.screenshot("local");
    expect(seen[1]!.search).toBe("");
  });

  test("take over and hand back are a pause", async () => {
    answers["POST /v1/desks/tenet/ab12/pause"] = json({ ...row, paused: true });
    expect((await gw.takeOver("tenet/ab12")).paused).toBe(true);
    await gw.handBack("tenet/ab12");
    expect(JSON.parse(seen[0]!.body)).toEqual({ paused: true });
    expect(JSON.parse(seen[1]!.body)).toEqual({ paused: false });
  });

  test("embed sends whole seconds and gives back a Date", async () => {
    answers["POST /v1/embed"] = json({
      url: base + "/embed/desk?desk=local%2Fdesktop&t=bbe_1",
      token: "bbe_1",
      expires: "2026-10-07T01:00:00Z",
      desk: "local/desktop",
      ttl_s: 61,
      view_only: true,
    });
    const e = await gw.embed("local", { ttlSeconds: 60.2, viewOnly: true });
    expect(JSON.parse(seen[0]!.body)).toEqual({ desk: "local", view_only: true, ttl_s: 61 });
    expect(e).toEqual({
      url: base + "/embed/desk?desk=local%2Fdesktop&t=bbe_1",
      token: "bbe_1",
      expires: new Date("2026-10-07T01:00:00Z"),
      desk: "local/desktop",
      ttlSeconds: 61,
      viewOnly: true,
    });
    await gw.embed("tenet/ab12");
    expect(JSON.parse(seen[1]!.body)).toEqual({ desk: "tenet/ab12", view_only: false });
  });

  test("hosts", async () => {
    const host = { name: "studio", urls: ["http://10.0.0.2:7078"], added: "2026-10-06T00:00:00Z" };
    answers["GET /v1/hosts"] = json([host]);
    answers["POST /v1/hosts"] = json(host);
    answers["DELETE /v1/hosts/my%20studio"] = () => new Response(null, { status: 204 });
    expect(await gw.hosts.list()).toEqual([host]);
    await gw.hosts.add({ code: "hollow1-x", name: "studio" });
    await gw.hosts.add({ name: "peer", urls: ["http://10.0.0.3:7070"], token: "t", temporary: true });
    expect(await gw.hosts.remove("my studio")).toBeUndefined();
    expect(JSON.parse(seen[1]!.body)).toEqual({ code: "hollow1-x", name: "studio" });
    expect(JSON.parse(seen[2]!.body)).toEqual({ name: "peer", urls: ["http://10.0.0.3:7070"], token: "t", temporary: true });
    expect(seen[3]!.method).toBe("DELETE");
  });

  test("the local desktop's share", async () => {
    const state = { desk: { ...row, handle: "local/desktop" }, person: false, share: { until: "2026-10-07T00:00:00Z" } };
    answers["GET /v1/local"] = json(state);
    answers["PUT /v1/local/share"] = json(state);
    answers["DELETE /v1/local/share"] = json({ ...state, share: null });
    expect(await gw.local.state()).toEqual(state);
    await gw.local.share({ forSeconds: 59.5, shell: true });
    await gw.local.share({ until: new Date("2026-10-07T00:00:00Z"), files: true });
    expect((await gw.local.unshare()).share).toBeNull();
    expect(JSON.parse(seen[1]!.body)).toEqual({ for_s: 60, shell: true, files: false });
    expect(JSON.parse(seen[2]!.body)).toEqual({ until: "2026-10-07T00:00:00.000Z", shell: false, files: true });
  });
});

describe("errors", () => {
  test("a refusal is a GatewayError with the gateway's own words", async () => {
    answers["GET /v1/desks"] = json({ error: "an embed token is for watching one desk; this needs the master token" }, 403);
    const err = await gw.desks().catch((e) => e);
    expect(err).toBeInstanceOf(GatewayError);
    expect(err).toBeInstanceOf(Error);
    expect(err.name).toBe("GatewayError");
    expect(err.status).toBe(403);
    expect(err.message).toBe("an embed token is for watching one desk; this needs the master token");
  });

  test("an answer that is not the gateway's says its status", async () => {
    answers["GET /v1/hosts"] = () => new Response("<html>bad gateway</html>", { status: 502, statusText: "Bad Gateway" });
    const err = await gw.hosts.list().catch((e) => e);
    expect(err).toBeInstanceOf(GatewayError);
    expect(err.status).toBe(502);
    expect(err.message).toBe("502 Bad Gateway");
  });

  test("a gateway that is not there is status 0", async () => {
    const dead = Bun.serve({ port: 0, hostname: "127.0.0.1", fetch: () => new Response() });
    const url = `http://127.0.0.1:${dead.port}`;
    dead.stop(true);
    const err = await new Gateway({ url, token: "t" }).version().catch((e) => e);
    expect(err).toBeInstanceOf(GatewayError);
    expect(err.status).toBe(0);
    expect(err.message).toContain(`could not reach the gateway at ${url}`);
  });

  test("an abort stays an abort", async () => {
    answers["POST /v1/call/slow"] = () => new Response(new ReadableStream({ start() {} }));
    const ac = new AbortController();
    const p = gw.call("slow", {}, { signal: ac.signal });
    setTimeout(() => ac.abort(), 20);
    const err = await p.catch((e) => e);
    expect(err).not.toBeInstanceOf(GatewayError);
    expect(err.name).toBe("AbortError");
  });

  test("a client needs a URL and a token", () => {
    expect(() => new Gateway({ url: "", token: "t" })).toThrow(/url/);
    expect(() => new Gateway({ url: base, token: "" })).toThrow(/token/);
  });

  test("a fetch of one's own is used", async () => {
    const calls: string[] = [];
    const g = new Gateway({
      url: "http://gateway.invalid",
      token: "t",
      fetch: async (input) => {
        calls.push(input);
        return Response.json({ bangboo: "v", os: "o", arch: "a" });
      },
    });
    await g.version();
    expect(calls).toEqual(["http://gateway.invalid/v1/version"]);
  });
});
