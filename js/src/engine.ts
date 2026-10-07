// Running bangboo from a backend: Node, Bun, or Electron's main process.
//
// It finds the binary the app ships, and starts the gateway or a served
// desktop the way the engine is meant to be started by an app (--embedded):
// one JSON line on stdout when it is ready, logs on stderr, and a stop when
// its stdin closes. stdin is a pipe this process holds, and a pipe closes by
// itself when the process that holds it ends, so bangboo never outlives the
// app, however the app ends.

import { spawn, type ChildProcess } from "node:child_process";
import { readFileSync, statSync } from "node:fs";
import { createRequire } from "node:module";
import { basename, dirname, join, resolve } from "node:path";
import type { Readable } from "node:stream";
import { Gateway } from "./client.js";
import type { DesktopReady, GatewayReady } from "./types.js";

// ---- finding the binary -------------------------------------------------------

/** The platforms bangboo is built for, as Node names them. */
export const PLATFORMS = ["darwin-arm64", "darwin-x64", "linux-x64", "linux-arm64"] as const;
export type Platform = (typeof PLATFORMS)[number];

// What Rust, and so Tauri, calls each: a sidecar is named after it.
const TRIPLES: Record<Platform, string> = {
  "darwin-arm64": "aarch64-apple-darwin",
  "darwin-x64": "x86_64-apple-darwin",
  "linux-x64": "x86_64-unknown-linux-gnu",
  "linux-arm64": "aarch64-unknown-linux-gnu",
};

/** The Rust target triple for a platform, as Tauri names sidecars; undefined for one bangboo is not built for. */
export function rustTriple(platform: string = process.platform, arch: string = process.arch): string | undefined {
  return TRIPLES[`${platform}-${arch}` as Platform];
}

/** The platform a Rust target triple names. */
export function platformOfTriple(triple: string): { platform: string; arch: string } | undefined {
  for (const [key, t] of Object.entries(TRIPLES)) {
    if (t === triple) {
      const [platform, arch] = key.split("-") as [string, string];
      return { platform, arch };
    }
  }
  return undefined;
}

let own: { name?: string; version?: string } | undefined;

/**
 * This package's own package.json. It cannot be read from inside a bundle or
 * a compiled executable, and then it is empty.
 */
export function ownPackage(): { name?: string; version?: string } {
  if (!own) {
    try {
      own = JSON.parse(readFileSync(new URL("../package.json", import.meta.url), "utf8")) as { name?: string; version?: string };
    } catch {
      own = {};
    }
  }
  return own;
}

/**
 * The npm package that carries bangboo for a platform. Its scope is this
 * package's own: whoever publishes the SDK under another scope publishes the
 * binaries beside it, so it is read from the name rather than written here.
 */
export function platformPackage(platform: string = process.platform, arch: string = process.arch): string {
  const m = /^(@[^/]+)\/sdk$/.exec(ownPackage().name ?? "");
  return `${m ? m[1] : "@phaethon"}/bangboo-${platform}-${arch}`;
}

/** Where findBinary looks. binaryPath fills it in from this process. */
export interface Lookup {
  binary?: string;
  env: Record<string, string | undefined>;
  execPath: string;
  platform: string;
  arch: string;
  electron: boolean;
  resolve: (id: string) => string;
  /** Look in the platform package only: for a binary of another platform than this one. */
  packageOnly?: boolean;
}

// A runtime lives in a shared bin directory (/usr/local/bin), where a bangboo
// may be installed that has nothing to do with this app. An app's own
// executable (bun build --compile, a Tauri sidecar) lives where the app put
// its files, and that is where it would have put bangboo too.
const RUNTIMES = new Set(["node", "nodejs", "bun", "deno"]);

/**
 * Finds bangboo: the binary option, then PHAETHON_BANGBOO, then a file next
 * to the executable called bangboo or bangboo-<rust triple>, then the
 * platform package. In Electron, a path inside app.asar is read from
 * app.asar.unpacked, since nothing inside an archive can be run.
 */
export function findBinary(l: Lookup): string {
  const fix = (p: string) => (l.electron ? asarUnpacked(p) : p);
  const exe = l.platform === "win32" ? ".exe" : "";
  const appExe = !RUNTIMES.has(basename(l.execPath).toLowerCase().replace(/\.exe$/, ""));
  if (!l.packageOnly) {
    if (l.binary) return mustBeFile(fix(l.binary), "the binary option", l.binary);
    const env = l.env.PHAETHON_BANGBOO;
    if (env) return mustBeFile(fix(env), "PHAETHON_BANGBOO", env);
    if (appExe) {
      const dir = dirname(l.execPath);
      const triple = rustTriple(l.platform, l.arch);
      for (const name of triple ? ["bangboo", `bangboo-${triple}`] : ["bangboo"]) {
        const p = join(dir, name + exe);
        if (isFile(p)) return p;
      }
    }
  }
  const key = `${l.platform}-${l.arch}`;
  const supported = PLATFORMS.join(", ");
  if (!(PLATFORMS as readonly string[]).includes(key)) {
    throw new Error(
      `bangboo is not built for ${key}; it is built for ${supported}. ` +
        `Set PHAETHON_BANGBOO to a bangboo built for this machine, or pass {binary}.`,
    );
  }
  const pkg = platformPackage(l.platform, l.arch);
  let found: string | undefined;
  try {
    found = l.resolve(`${pkg}/bin/bangboo`);
  } catch {
    // not installed
  }
  if (found) {
    const p = fix(found);
    if (isFile(p)) return p;
    if (p !== found) {
      throw new Error(
        `bangboo is in ${found}, inside the app's archive, where it cannot be run. ` +
          `Unpack it: electron-builder's asarUnpack: ["node_modules/${pkg}/**"].`,
      );
    }
  }
  if (l.packageOnly) {
    throw new Error(
      `bangboo for ${key} was not found. Install ${pkg}; package managers skip a package built for ` +
        `another platform unless told to (npm install --force ${pkg}).`,
    );
  }
  // An app built into one executable cannot carry packages; its bangboo goes beside it.
  const beside = appExe ? `, put it next to ${l.execPath} as bangboo` : "";
  throw new Error(
    `bangboo for ${key} was not found. Install ${pkg} (the SDK lists it as an optional dependency, ` +
      `so it is missing only when optional dependencies were left out)${beside}, set PHAETHON_BANGBOO to the binary, ` +
      `or pass {binary}. bangboo is built for ${supported}.`,
  );
}

/** A path inside an Electron app's archive, moved to where electron-builder unpacks what asarUnpack names. */
export function asarUnpacked(p: string): string {
  return p.replace(/([\\/])app\.asar([\\/])/, "$1app.asar.unpacked$2");
}

function isFile(p: string): boolean {
  try {
    return statSync(p).isFile();
  } catch {
    return false;
  }
}

function mustBeFile(p: string, from: string, given: string): string {
  if (isFile(p)) return resolve(p);
  throw new Error(`${from} says bangboo is at ${given}, and there is no file there`);
}

export interface BinaryOptions {
  /** The binary to run, which then has to exist. Otherwise it is looked for (see binaryPath). */
  binary?: string;
}

/**
 * Where bangboo is, in this order: options.binary; the PHAETHON_BANGBOO
 * environment variable; a file next to process.execPath called bangboo or
 * bangboo-<rust triple> (a Tauri sidecar, or an app built with bun build
 * --compile); the platform package, such as @phaethon/bangboo-darwin-arm64.
 * In Electron, app.asar in the path becomes app.asar.unpacked. It throws,
 * saying what to install, when there is none.
 */
export function binaryPath(options: BinaryOptions = {}): string {
  return findBinary({
    binary: options.binary,
    env: process.env,
    execPath: process.execPath,
    platform: process.platform,
    arch: process.arch,
    electron: !!process.versions.electron,
    resolve: (id) => createRequire(import.meta.url).resolve(id),
  });
}

// ---- running it ---------------------------------------------------------------

export interface EngineOptions extends BinaryOptions {
  /**
   * Where bangboo keeps its state (BANGBOO_HOME): hosts, the share of this
   * desktop, the served desktop's token. Default: the bangboo command's own,
   * ~/.config/bangboo, so the app and the command see the same hosts.
   */
  home?: string;
  /** Added to the environment it runs in. */
  env?: Record<string, string>;
}

export interface StartOptions extends EngineOptions {
  /** Hears each line bangboo logs. Nothing is logged otherwise. */
  onLog?: (line: string) => void;
  /** How long to wait for the ready line. Default 30 seconds: the first start of a new binary can be slow while the OS checks it. */
  timeoutMs?: number;
}

export interface StopOptions {
  /** How long to wait after closing stdin before SIGTERM. Default 8 seconds: live streams hand back the desks they held as they end. */
  timeoutMs?: number;
}

export interface Running {
  pid: number;
  /** Closes stdin, which is how bangboo is asked to stop; SIGTERM if it has not within the timeout, then SIGKILL. Resolves once it has exited. */
  stop(options?: StopOptions): Promise<void>;
  /** Resolves with the exit status when it exits (null when a signal ended it). */
  exited: Promise<number | null>;
}

export interface GatewayStartOptions extends StartOptions {
  /** Page origins, besides the gateway's own, that may call it and embed the player: scheme://host[:port], exactly. */
  allowOrigins?: string[];
  /** Where to listen. Default: a free port on 127.0.0.1. */
  addr?: string;
}

export interface RunningGateway extends Running {
  url: string;
  /** The master token, made fresh for this gateway and kept in its memory only. Logging this object does not print it. */
  readonly token: string;
  /** Where the gateway serves the <phaethon-desk> script. */
  component: string;
  version: string;
  /** A client with the master token. */
  client: Gateway;
}

/**
 * Starts a gateway for this app: on a free loopback port, with a master token
 * no one else is told, until stop() or until this process ends.
 */
export async function startGateway(options: GatewayStartOptions = {}): Promise<RunningGateway> {
  const args = ["gateway", "--embedded"];
  if (options.addr) args.push("--addr", options.addr);
  for (const o of options.allowOrigins ?? []) args.push("--allow-origin", o);
  const p = await launch<GatewayReady>("gateway", args, options);
  const r = p.ready;
  if (typeof r.url !== "string" || typeof r.token !== "string") {
    await p.stop({ timeoutMs: 0 });
    throw new Error("bangboo gateway's ready line has no url or token: is this binary older than the SDK?");
  }
  const gw = {
    url: r.url,
    component: r.component,
    version: r.version,
    pid: p.pid,
    client: new Gateway({ url: r.url, token: r.token }),
    stop: p.stop,
    exited: p.exited,
  };
  // A getter that is not enumerable: neither JSON nor Node's or Bun's
  // inspectors print it.
  const token = r.token;
  Object.defineProperty(gw, "token", { get: () => token, enumerable: false });
  return gw as RunningGateway;
}

export interface DesktopOptions extends StartOptions {
  /** Listen on exactly these host:port addresses (127.0.0.1:0 picks a free port) instead of loopback and the mesh. */
  addrs?: string[];
  /** The port on loopback and every mesh address. Default 7078. */
  port?: number;
  /** Networks (CIDR) whose machines get in without the token, because the network proves who they are: 100.64.0.0/10 for Tailscale. */
  trust?: string[];
  /** Host names trusted machines may reach the desktop by, such as studio.makima. */
  trustNames?: string[];
  /** What the desktop calls itself. Default: this machine's name. */
  name?: string;
  /** The screen only: no input, commands, files or clipboard, for anyone. */
  viewOnly?: boolean;
  /** A new token, turning away every machine that added the old one. */
  newToken?: boolean;
}

export interface ServedDesktop extends Running {
  name: string;
  /** The connect code another gateway adds this desktop with. Whoever has it has the desktop as you do. Logging this object does not print it. */
  readonly code: string;
  urls: string[];
  listening: string[];
  viewOnly: boolean;
  trust: string[];
  version: string;
}

/**
 * Serves this machine's desktop to other machines, as a host another
 * gateway adds with the code (hosts.add({code})) and finds as NAME/desktop.
 */
export async function serveDesktop(options: DesktopOptions = {}): Promise<ServedDesktop> {
  const args = ["local", "serve", "--embedded"];
  for (const a of options.addrs ?? []) args.push("--addr", a);
  if (options.port !== undefined) args.push("--port", String(options.port));
  for (const t of options.trust ?? []) args.push("--trust", t);
  for (const n of options.trustNames ?? []) args.push("--trust-name", n);
  if (options.name) args.push("--name", options.name);
  if (options.viewOnly) args.push("--view-only");
  if (options.newToken) args.push("--new-token");
  const p = await launch<DesktopReady>("local serve", args, options);
  const r = p.ready;
  if (typeof r.code !== "string") {
    await p.stop({ timeoutMs: 0 });
    throw new Error("bangboo local serve's ready line has no code: is this binary older than the SDK?");
  }
  const d = {
    name: r.name,
    urls: r.urls ?? [],
    listening: r.listening ?? [],
    viewOnly: !!r.view_only,
    trust: r.trust ?? [],
    version: r.version,
    pid: p.pid,
    stop: p.stop,
    exited: p.exited,
  };
  const code = r.code;
  Object.defineProperty(d, "code", { get: () => code, enumerable: false });
  return d as ServedDesktop;
}

/** A stdio MCP server, as the Claude Agent SDK (options.mcpServers), `claude mcp add-json` and ACP clients take one. */
export interface McpServer {
  command: string;
  args: string[];
  env: Record<string, string>;
}

/**
 * bangboo as an MCP server for an agent: the agent then has bangboo's tools
 * (desks, the browser, the computer, shell and files on a desk), with the
 * hosts in options.home. Give it to the harness as is; for ACP, which wants
 * env as a list, map it to [{name, value}].
 */
export function mcpServer(options: EngineOptions = {}): McpServer {
  const env: Record<string, string> = { ...options.env };
  if (options.home) env.BANGBOO_HOME = options.home;
  return { command: binaryPath(options), args: ["mcp"], env };
}

export interface RunOptions extends EngineOptions {
  /** Written to its stdin, which is then closed. */
  input?: string;
  signal?: AbortSignal;
}

export interface RunResult {
  /** The exit status; null when a signal ended it. */
  code: number | null;
  stdout: string;
  stderr: string;
}

/** Runs any other bangboo command to its end, such as run(["host", "ls", "--json"]). */
export async function run(args: string[], options: RunOptions = {}): Promise<RunResult> {
  const binary = binaryPath(options);
  return new Promise((resolve, reject) => {
    const child = spawn(binary, args, { env: envOf(options), stdio: ["pipe", "pipe", "pipe"], windowsHide: true, signal: options.signal });
    let stdout = "";
    let stderr = "";
    child.stdout.setEncoding("utf8").on("data", (d: string) => (stdout += d));
    child.stderr.setEncoding("utf8").on("data", (d: string) => (stderr += d));
    child.stdin.on("error", () => {});
    child.stdin.end(options.input ?? "");
    child.once("error", reject);
    child.once("close", (code) => resolve({ code, stdout, stderr }));
  });
}

function envOf(o: EngineOptions): NodeJS.ProcessEnv {
  const env: NodeJS.ProcessEnv = { ...process.env, ...o.env };
  if (o.home) env.BANGBOO_HOME = o.home;
  return env;
}

interface Launched<T> extends Running {
  ready: T;
}

// launch starts bangboo with --embedded and waits for its ready line. A
// failure before then says why in bangboo's own words: the last of what it
// wrote on stderr. The ready line itself is never repeated, since it may hold
// a token.
async function launch<T>(what: string, args: string[], o: StartOptions): Promise<Launched<T>> {
  const binary = binaryPath(o);
  const child = spawn(binary, args, { env: envOf(o), stdio: ["pipe", "pipe", "pipe"], windowsHide: true });
  const life = watch(child);
  const tail: string[] = [];
  eachLine(child.stderr!, (line) => {
    tail.push(line);
    if (tail.length > 20) tail.shift();
    o.onLog?.(line);
  });
  const timeoutMs = o.timeoutMs ?? 30_000;

  return new Promise((resolve, reject) => {
    let settled = false;
    let buf = "";
    const fail = (why: string) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      void life.stop({ timeoutMs: 0 });
      reject(new Error(`bangboo ${what} ${why}` + (tail.length ? `:\n${tail.join("\n")}` : "")));
    };
    const within = timeoutMs < 1000 ? `${timeoutMs}ms` : `${Math.round(timeoutMs / 1000)}s`;
    const timer = setTimeout(() => fail(`did not say it was ready within ${within}`), timeoutMs);
    child.stdout!.setEncoding("utf8");
    child.stdout!.on("data", (chunk: string) => {
      // After the ready line stdout is read and dropped, so it never fills.
      if (settled) return;
      buf += chunk;
      const nl = buf.indexOf("\n");
      if (nl < 0) return;
      let ready: T;
      try {
        ready = JSON.parse(buf.slice(0, nl)) as T;
      } catch {
        fail("wrote something other than its ready line on stdout");
        return;
      }
      settled = true;
      clearTimeout(timer);
      resolve({ ready, pid: child.pid!, stop: life.stop, exited: life.exited });
    });
    child.once("error", (err) => fail(`could not be started from ${binary}: ${err.message}`));
    child.once("close", (code, signal) => fail(`exited ${signal ? `on ${signal}` : `with status ${code}`} before it was ready`));
  });
}

// watch is a child's life: when it ends, and how to end it.
function watch(child: ChildProcess): Pick<Running, "stop" | "exited"> {
  // EPIPE once it has gone; its exit says why.
  child.stdin?.on("error", () => {});
  const exited = new Promise<number | null>((resolve) => {
    child.once("exit", (code) => resolve(code));
    // A process that never started has no exit to wait for.
    child.once("error", () => {
      if (child.pid === undefined) resolve(null);
    });
  });
  const gone = () => child.pid === undefined || child.exitCode !== null || child.signalCode !== null;
  let stopping: Promise<void> | undefined;
  const stop = (o: StopOptions = {}) =>
    (stopping ??= (async () => {
      if (gone()) return;
      child.stdin?.end();
      if (await settles(exited, o.timeoutMs ?? 8000)) return;
      child.kill("SIGTERM");
      if (await settles(exited, 3000)) return;
      child.kill("SIGKILL");
      await exited;
    })());
  return { stop, exited };
}

function settles(p: Promise<unknown>, ms: number): Promise<boolean> {
  return new Promise((resolve) => {
    const t = setTimeout(() => resolve(false), ms);
    void p.then(() => {
      clearTimeout(t);
      resolve(true);
    });
  });
}

function eachLine(stream: Readable, fn: (line: string) => void): void {
  let rest = "";
  stream.setEncoding("utf8");
  stream.on("data", (chunk: string) => {
    rest += chunk;
    let i: number;
    while ((i = rest.indexOf("\n")) >= 0) {
      fn(rest.slice(0, i).replace(/\r$/, ""));
      rest = rest.slice(i + 1);
    }
  });
  stream.on("end", () => {
    if (rest) fn(rest);
    rest = "";
  });
}
