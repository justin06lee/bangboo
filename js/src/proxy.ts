// A gateway behind the app's own origin, for apps whose pages may talk to that
// origin only (a CSP with connect-src 'self').
//
// The app served the page, so the app has already decided the page may be
// there. The proxy passes on what a desk viewer needs and nothing else, and
// adds no credential of its own: a page gets no more through it than the
// embed token it holds gives it.
//
// It drops the Origin header. The gateway answers only the origins it was
// told about, and to it the page's origin is the app's, which it was not; here
// it is the app that vouches for its pages. An app that takes WebSockets from
// pages on other origins checks Origin itself, before it hands one over.

import * as http from "node:http";
import * as https from "node:https";
import * as net from "node:net";
import type { Duplex } from "node:stream";
import * as tls from "node:tls";

export interface ProxyOptions {
  /** The gateway's URL, or a function that says it at each request, for a gateway that may come back on another port. */
  target: string | (() => string);
  /** Where the gateway appears in the app, such as "/phaethon". */
  prefix: string;
  /**
   * "viewer", the default, passes on a desk's stream and the files under
   * /embed, which is all <phaethon-desk> needs. "all" passes on every route;
   * the gateway's own checks still apply.
   */
  allow?: "viewer" | "all";
}

export interface Proxy {
  /** Answers a request under the prefix and says true; says false for any other, which is the app's. */
  handleRequest(req: http.IncomingMessage, res: http.ServerResponse): boolean;
  /** The same for a server's "upgrade" event: a WebSocket under the prefix is piped through to the gateway. */
  handleUpgrade(req: http.IncomingMessage, socket: Duplex, head: Buffer): boolean;
}

// Hop-by-hop headers belong to one connection, not to the request.
const HOP = new Set(["connection", "keep-alive", "proxy-connection", "proxy-authorization", "te", "trailer", "transfer-encoding", "upgrade"]);
// Host is the gateway's to have; Origin, see above; cookies are the app's,
// and the gateway has no use for them.
const DROP = new Set(["host", "origin", "cookie"]);

const NOT_HERE = "not here: this passes on a desk's stream and the files under /embed, and nothing else";

type Route = { to: string } | "outside" | "refused";

function normPrefix(p: string): string {
  let s = p.trim();
  if (!s.startsWith("/")) s = "/" + s;
  return s.replace(/\/+$/, "");
}

const STREAM = /^\/v1\/desks\/[^/]+\/[^/]+\/stream$/;
const EMBED = /^\/embed\/[^/]+$/;

// viewerMay is the allowlist: the stream of a desk (a plain GET too, which is
// how the element learns why a socket would not open) and the element's files.
function viewerMay(path: string, method: string, upgrade: boolean): boolean {
  if (method !== "GET" && method !== "HEAD") return false;
  // Nothing that the gateway, cleaning the path, could read as another path.
  if (/%2e|%2f|%5c|\\/i.test(path) || path.split("/").some((s) => s === "." || s === "..")) return false;
  if (STREAM.test(path)) return method === "GET";
  return !upgrade && EMBED.test(path);
}

function route(pathname: string, search: string, method: string, upgrade: boolean, prefix: string, allow: "viewer" | "all"): Route {
  if (pathname !== prefix && !pathname.startsWith(prefix + "/")) return "outside";
  const rest = pathname.slice(prefix.length) || "/";
  if (allow === "all" || viewerMay(rest, method, upgrade)) return { to: rest + search };
  return "refused";
}

function targetOf(t: ProxyOptions["target"]): URL {
  const u = new URL(typeof t === "function" ? t() : t);
  if (u.protocol !== "http:" && u.protocol !== "https:") throw new TypeError(`${u.href} is not an http(s) URL`);
  return u;
}

// The path the gateway is at on its host: usually nothing.
const basePath = (u: URL) => u.pathname.replace(/\/+$/, "");
const hostOf = (u: URL) => u.hostname.replace(/^\[|\]$/g, "");
const portOf = (u: URL) => Number(u.port) || (u.protocol === "https:" ? 443 : 80);

function splitURL(raw: string): { pathname: string; search: string } {
  const q = raw.indexOf("?");
  return q < 0 ? { pathname: raw, search: "" } : { pathname: raw.slice(0, q), search: raw.slice(q) };
}

const errorBody = (msg: string) => JSON.stringify({ error: msg });

function answer(res: http.ServerResponse, status: number, msg: string): void {
  const body = errorBody(msg);
  res.writeHead(status, { "Content-Type": "application/json", "Content-Length": Buffer.byteLength(body), "Cache-Control": "no-store" });
  res.end(body);
}

function answerSocket(socket: Duplex, status: number, msg: string): void {
  const body = errorBody(msg);
  socket.end(
    `HTTP/1.1 ${status} ${http.STATUS_CODES[status] ?? ""}\r\nContent-Type: application/json\r\n` +
      `Content-Length: ${Buffer.byteLength(body)}\r\nConnection: close\r\n\r\n${body}`,
  );
}

const messageOf = (err: unknown) => (err instanceof Error ? err.message : String(err));

/**
 * A proxy for a node:http server (Express, Electron's main process, Next's
 * custom server): call handleRequest from the request handler and
 * handleUpgrade from the "upgrade" event, and carry on with your own routing
 * when they say false.
 */
export function createProxy(options: ProxyOptions): Proxy {
  const prefix = normPrefix(options.prefix);
  const allow = options.allow ?? "viewer";

  return {
    handleRequest(req, res) {
      const { pathname, search } = splitURL(req.url ?? "/");
      const r = route(pathname, search, req.method ?? "GET", false, prefix, allow);
      if (r === "outside") return false;
      if (r === "refused") {
        answer(res, 404, NOT_HERE);
        return true;
      }
      let target: URL;
      try {
        target = targetOf(options.target);
      } catch (err) {
        answer(res, 502, `no gateway to pass this to: ${messageOf(err)}`);
        return true;
      }
      const headers: http.OutgoingHttpHeaders = {};
      for (const [k, v] of Object.entries(req.headers)) {
        if (v !== undefined && !DROP.has(k) && !HOP.has(k)) headers[k] = v;
      }
      headers.host = target.host;
      const up = (target.protocol === "https:" ? https : http).request(
        { host: hostOf(target), port: portOf(target), method: req.method, path: basePath(target) + r.to, headers },
        (ur) => {
          const out: http.OutgoingHttpHeaders = {};
          for (const [k, v] of Object.entries(ur.headers)) if (v !== undefined && !HOP.has(k)) out[k] = v;
          res.writeHead(ur.statusCode ?? 502, ur.statusMessage, out);
          ur.pipe(res);
        },
      );
      up.on("error", (err) => {
        if (!res.headersSent) answer(res, 502, `the gateway did not answer: ${err.message}`);
        else res.destroy(err);
      });
      // A viewer that goes away mid-answer takes the request to the gateway with it.
      res.on("close", () => {
        if (!res.writableFinished) up.destroy();
      });
      req.pipe(up);
      return true;
    },

    handleUpgrade(req, socket, head) {
      const { pathname, search } = splitURL(req.url ?? "/");
      const r = route(pathname, search, req.method ?? "GET", true, prefix, allow);
      if (r === "outside") return false;
      if (r === "refused") {
        answerSocket(socket, 404, NOT_HERE);
        return true;
      }
      let target: URL;
      try {
        target = targetOf(options.target);
      } catch (err) {
        answerSocket(socket, 502, `no gateway to pass this to: ${messageOf(err)}`);
        return true;
      }
      const host = hostOf(target);
      const secure = target.protocol === "https:";
      const up: net.Socket = secure
        ? tls.connect({ host, port: portOf(target), servername: net.isIP(host) ? undefined : host })
        : net.connect({ host, port: portOf(target) });

      // The upgrade goes on as it came, headers in their order and case, but
      // for the ones dropped above and a Host that names the gateway.
      const lines = [`${req.method} ${basePath(target)}${r.to} HTTP/1.1`, `Host: ${target.host}`];
      for (let i = 0; i + 1 < req.rawHeaders.length; i += 2) {
        const k = req.rawHeaders[i]!;
        if (!DROP.has(k.toLowerCase())) lines.push(`${k}: ${req.rawHeaders[i + 1]}`);
      }
      up.write(lines.join("\r\n") + "\r\n\r\n");
      if (head?.length) up.write(head);

      let connected = false;
      up.once(secure ? "secureConnect" : "connect", () => {
        connected = true;
        up.setNoDelay(true);
      });
      if (socket instanceof net.Socket) {
        socket.setTimeout(0);
        socket.setNoDelay(true);
      }
      up.on("error", (err: Error) => {
        if (!connected && socket.writable) answerSocket(socket, 502, `the gateway did not answer: ${err.message}`);
      });
      up.on("close", () => {
        if (!socket.destroyed) socket.end();
      });
      socket.on("error", () => up.destroy());
      socket.on("close", () => up.destroy());
      up.pipe(socket);
      socket.pipe(up);
      return true;
    },
  };
}

/**
 * The same for a fetch-style server (Bun.serve, Hono, a Next route handler):
 * the gateway's answer for a request under the prefix, or null for the app's
 * own. A WebSocket cannot be passed on with fetch: upgrade it with the
 * server's own API (the README shows Bun.serve), or serve the app with
 * node:http and createProxy.
 */
export async function proxyFetch(request: Request, options: ProxyOptions): Promise<Response | null> {
  const url = new URL(request.url);
  const upgrade = (request.headers.get("upgrade") ?? "").toLowerCase() === "websocket";
  const r = route(url.pathname, url.search, request.method, upgrade, normPrefix(options.prefix), options.allow ?? "viewer");
  if (r === "outside") return null;
  if (r === "refused") return refusal(404, NOT_HERE);
  if (upgrade) {
    return refusal(501, "a WebSocket cannot be passed on with fetch: upgrade it with the server's own API, or use createProxy with a node:http server");
  }
  let target: URL;
  try {
    target = targetOf(options.target);
  } catch (err) {
    return refusal(502, `no gateway to pass this to: ${messageOf(err)}`);
  }
  const headers = new Headers();
  request.headers.forEach((v: string, k: string) => {
    if (!DROP.has(k) && !HOP.has(k) && k !== "content-length") headers.set(k, v);
  });
  const init: RequestInit = { method: request.method, headers, redirect: "manual", signal: request.signal };
  // Bodies to the gateway are small; read whole, they need no streaming upload.
  if (request.method !== "GET" && request.method !== "HEAD") init.body = await request.arrayBuffer();
  let res: Response;
  try {
    res = await fetch(target.origin + basePath(target) + r.to, init);
  } catch (err) {
    if (err instanceof Error && err.name === "AbortError") throw err;
    return refusal(502, `the gateway did not answer: ${messageOf(err)}`);
  }
  const out = new Headers(res.headers);
  // fetch has already decoded the body and framed it its own way.
  for (const k of ["content-encoding", "content-length", "transfer-encoding", "connection", "keep-alive"]) out.delete(k);
  const empty = [101, 204, 205, 304].includes(res.status);
  return new Response(empty ? null : res.body, { status: res.status, statusText: res.statusText, headers: out });
}

function refusal(status: number, msg: string): Response {
  return new Response(errorBody(msg), { status, headers: { "Content-Type": "application/json", "Cache-Control": "no-store" } });
}
