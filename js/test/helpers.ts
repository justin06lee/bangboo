// What the tests share: temporary directories, fake engines, and just enough
// of HTTP and WebSocket by hand to see exactly what goes over the wire.

import { afterAll } from "bun:test";
import { chmodSync, mkdirSync, mkdtempSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import * as http from "node:http";
import type { AddressInfo } from "node:net";
import * as net from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";

const made: string[] = [];
afterAll(() => {
  for (const d of made) rmSync(d, { recursive: true, force: true });
});

/** A fresh directory, removed when the file's tests end. */
export function tmp(): string {
  // Real, so paths compare equal to what resolvers give back (/var is /private/var on a Mac).
  const d = realpathSync(mkdtempSync(join(tmpdir(), "phaethon-sdk-")));
  made.push(d);
  return d;
}

/** An executable sh script standing in for bangboo. */
export function script(dir: string, name: string, body: string): string {
  mkdirSync(dir, { recursive: true });
  const p = join(dir, name);
  writeFileSync(p, "#!/bin/sh\n" + body + "\n");
  chmodSync(p, 0o755);
  return p;
}

export function listen(server: http.Server | net.Server): Promise<number> {
  return new Promise((resolve) => server.listen(0, "127.0.0.1", () => resolve((server.address() as AddressInfo).port)));
}

export function close(server: http.Server | net.Server): Promise<void> {
  if (server instanceof http.Server) server.closeAllConnections();
  return new Promise((resolve) => server.close(() => resolve()));
}

export interface Answer {
  status: number;
  headers: http.IncomingHttpHeaders;
  body: string;
}

/** A request with exactly these headers: fetch would add and drop some of its own. */
export function request(port: number, method: string, path: string, headers: Record<string, string> = {}, body?: string): Promise<Answer> {
  return new Promise((resolve, reject) => {
    const req = http.request({ host: "127.0.0.1", port, method, path, headers }, (res) => {
      let b = "";
      res.setEncoding("utf8");
      res.on("data", (d) => (b += d));
      res.on("end", () => resolve({ status: res.statusCode ?? 0, headers: res.headers, body: b }));
    });
    req.on("error", reject);
    req.end(body);
  });
}

/** A client's text frame: clients mask what they send. */
export function maskedText(text: string): Buffer {
  const payload = Buffer.from(text);
  if (payload.length > 125) throw new Error("short frames only");
  const mask = Buffer.from([1, 2, 3, 4]);
  const out = Buffer.alloc(6 + payload.length);
  out[0] = 0x81;
  out[1] = 0x80 | payload.length;
  mask.copy(out, 2);
  for (let i = 0; i < payload.length; i++) out[6 + i] = payload[i]! ^ mask[i % 4]!;
  return out;
}

export interface Frame {
  opcode: number;
  data: Buffer;
}

/** A server's text frame: servers do not mask. */
export function textFrame(text: string): Buffer {
  const payload = Buffer.from(text);
  if (payload.length > 0xffff) throw new Error("short frames only");
  const head =
    payload.length < 126
      ? Buffer.from([0x81, payload.length])
      : Buffer.from([0x81, 126, payload.length >> 8, payload.length & 0xff]);
  return Buffer.concat([head, payload]);
}

/** The whole frames at the front of buf, unmasked if they were masked, and what is left over. */
export function readFrames(buf: Buffer): { frames: Frame[]; rest: Buffer } {
  const frames: Frame[] = [];
  let i = 0;
  for (;;) {
    if (buf.length - i < 2) break;
    const opcode = buf[i]! & 0x0f;
    const masked = (buf[i + 1]! & 0x80) !== 0;
    let len = buf[i + 1]! & 0x7f;
    let at = i + 2;
    if (len === 126) {
      if (buf.length - i < 4) break;
      len = buf.readUInt16BE(i + 2);
      at = i + 4;
    } else if (len === 127) {
      if (buf.length - i < 10) break;
      len = Number(buf.readBigUInt64BE(i + 2));
      at = i + 10;
    }
    const mask = masked ? buf.subarray(at, at + 4) : undefined;
    if (masked) at += 4;
    if (buf.length < at + len) break;
    const data = Buffer.from(buf.subarray(at, at + len));
    if (mask) for (let j = 0; j < data.length; j++) data[j]! ^= mask[j % 4]!;
    frames.push({ opcode, data });
    i = at + len;
  }
  return { frames, rest: buf.subarray(i) };
}

/**
 * Opens a WebSocket by hand: the upgrade request, then extra bytes in the
 * same write (they reach the server as the upgrade's head). Resolves with the
 * status line and headers, and reads frames as they come.
 */
export function rawUpgrade(port: number, path: string, extraHeaders: string[] = [], head?: Buffer) {
  const sock = net.connect({ host: "127.0.0.1", port });
  let buf: Buffer = Buffer.alloc(0);
  let headerDone = false;
  const frames: Frame[] = [];
  const waiters: Array<() => void> = [];
  let resolveHead!: (v: { status: number; head: string; body: string }) => void;
  const answered = new Promise<{ status: number; head: string; body: string }>((r) => (resolveHead = r));
  let refused: { status: number; head: string; length: number } | undefined;
  sock.on("end", () => {
    if (refused) resolveHead({ status: refused.status, head: refused.head, body: buf.toString() });
  });
  sock.on("data", (d: Buffer) => {
    buf = Buffer.concat([buf, d]);
    if (refused) {
      if (buf.length >= refused.length) resolveHead({ status: refused.status, head: refused.head, body: buf.toString() });
      return;
    }
    if (!headerDone) {
      const end = buf.indexOf("\r\n\r\n");
      if (end < 0) return;
      const head = buf.subarray(0, end).toString();
      buf = buf.subarray(end + 4);
      headerDone = true;
      const status = Number(/^HTTP\/1\.1 (\d+)/.exec(head)?.[1] ?? 0);
      if (status !== 101) {
        // A refusal: its body, by its length, or up to the close.
        const length = Number(/\r\ncontent-length:\s*(\d+)/i.exec(head)?.[1] ?? Infinity);
        refused = { status, head, length };
        if (buf.length >= length) resolveHead({ status, head, body: buf.toString() });
        return;
      }
      resolveHead({ status, head, body: "" });
    }
    const r = readFrames(buf);
    buf = r.rest;
    frames.push(...r.frames);
    for (const w of waiters.splice(0)) w();
  });
  sock.on("connect", () => {
    const req = [
      `GET ${path} HTTP/1.1`,
      `Host: 127.0.0.1:${port}`,
      "Upgrade: websocket",
      "Connection: Upgrade",
      "Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==",
      "Sec-WebSocket-Version: 13",
      ...extraHeaders,
    ].join("\r\n");
    const bytes = Buffer.from(req + "\r\n\r\n");
    sock.write(head ? Buffer.concat([bytes, head]) : bytes);
  });
  return {
    answered,
    /** Waits until at least n frames have come. */
    async frames(n: number, ms = 5000): Promise<Frame[]> {
      const until = Date.now() + ms;
      while (frames.length < n) {
        if (Date.now() > until) throw new Error(`only ${frames.length} of ${n} frames came`);
        await new Promise<void>((r) => {
          waiters.push(r);
          setTimeout(r, 50);
        });
      }
      return frames.slice(0, n);
    },
    send(b: Buffer) {
      sock.write(b);
    },
    close() {
      sock.destroy();
    },
  };
}

/** Bun's WebSocket, which takes headers as a page's cannot; the DOM's type does not know that. */
export const BunWebSocket = WebSocket as unknown as new (url: string, options: { headers: Record<string, string> }) => WebSocket;

/** Whether a process is still there. */
export function alive(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}

export async function eventually(check: () => boolean, ms = 3000): Promise<boolean> {
  const until = Date.now() + ms;
  while (Date.now() < until) {
    if (check()) return true;
    await new Promise((r) => setTimeout(r, 25));
  }
  return check();
}
