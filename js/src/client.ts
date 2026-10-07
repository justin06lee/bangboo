// A client for a bangboo gateway. It uses fetch and nothing else, so the same
// code runs in a backend (Node, Bun, Electron's main process) and in a page.
//
// With the master token it can do everything, and the master token belongs in
// a backend only. A page gets an embed token from embed() instead, and with
// that it can watch its one desk and, unless the token is view-only, take it
// over and hand it back; every other call answers 403.

import type {
  DeskList,
  DeskRow,
  EmbedResponse,
  HostRow,
  LocalState,
  Machine,
  SetupResult,
  SetupStep,
  Tool,
  ToolResult,
  Version,
} from "./types.js";

// The client is the whole of what a page imports, so the types come with it.
export type * from "./types.js";

/** The part of fetch the client uses: any fetch will do. */
export type Fetch = (input: string, init?: RequestInit) => Promise<Response>;

export interface GatewayOptions {
  /** The gateway's base URL, such as http://127.0.0.1:7077. */
  url: string;
  /** The master token, or an embed token for the one desk it is for. */
  token: string;
  /** The tools session calls run in (X-Bangboo-Session): where "the current desk" lives. Default: the gateway's "default". */
  session?: string;
  /** A fetch to use instead of the global one. */
  fetch?: Fetch;
}

export interface CallOptions {
  /** Overrides the client's session for this call. */
  session?: string;
  signal?: AbortSignal;
}

export interface ScreenshotOptions {
  format?: "png" | "jpeg";
  /** JPEG quality, 1-100. */
  quality?: number;
  /** Scale the picture down to at most this wide. */
  maxWidth?: number;
  signal?: AbortSignal;
}

export interface Screenshot {
  data: Uint8Array;
  mime: string;
  /** The desk's screen, which the picture may be scaled down from. 0 when the gateway did not say (a page on another origin cannot read these headers). */
  screenWidth: number;
  screenHeight: number;
}

export interface EmbedOptions {
  /** How long the token lasts: 15 minutes by default, 12 hours at most. */
  ttlSeconds?: number;
  /** Watch only: no input, no take-over. */
  viewOnly?: boolean;
}

/** An embed token: what a page needs to show one desk, for a while. */
export interface Embed {
  /** The gateway's player page for this desk and token, for a plain iframe. */
  url: string;
  token: string;
  expires: Date;
  /** The handle the token is for: give the element this, not what was asked for. */
  desk: string;
  ttlSeconds: number;
  viewOnly: boolean;
}

/** A host to add: from a connect code, or from its parts. */
export type HostAdd =
  | {
      /** From `hollow connect`, or from serveDesktop() on another machine. */
      code: string;
      /** What to call it here. Default: the name in the code. */
      name?: string;
    }
  | {
      name: string;
      urls: string[];
      token?: string;
      /** Keep it in the gateway's memory only. */
      temporary?: boolean;
    };

/** How long agents may use the desktop the gateway runs on, and what of it. */
export type ShareOptions = (
  | { forSeconds: number; until?: undefined }
  | { until: Date; forSeconds?: undefined }
) & {
  /** Also commands, as the user. */
  shell?: boolean;
  /** Also files. */
  files?: boolean;
};

/** How to make a machine a host. */
export interface SetupOptions {
  /** Anything ssh reaches with a key (tenet, tenet.makima, root@100.x.y.z), "local" for the gateway's own machine, or the name of a host set up before, to upgrade it. */
  machine: string;
  /** What to call it. Default: its own name. */
  name?: string;
  /** The port hollow listens on there. Default: what it has, 7070 on a new host. */
  port?: number;
  /** Stop desks unused this long; 0 is never. Default: what it has. */
  idleSeconds?: number;
  /** The Linux image desks boot from: start building it (default), wait for it, or skip it. */
  image?: "start" | "wait" | "skip";
  /** For a login whose sudo wants one. It goes to sudo on the machine and nowhere else. */
  sudoPassword?: string;
  /** An ssh private key to log in with, besides ssh's own. */
  identity?: string;
  /** Hears each step, for a person watching. */
  onProgress?: (step: SetupStep) => void;
  /** Stops listening. The setup itself goes on: a machine half set up is worse than one finished with nobody watching. */
  signal?: AbortSignal;
}

export interface Hosts {
  list(): Promise<HostRow[]>;
  add(host: HostAdd): Promise<HostRow>;
  remove(name: string): Promise<void>;
  /**
   * Makes a Linux machine (x86_64, KVM, systemd) a host over ssh: sends it
   * the hollow this gateway carries, installs it as a service (QEMU too, if
   * it is missing), adds it, and starts building its image. Doing it again
   * upgrades it. A sudo that wants a password and was given none throws a
   * GatewayError with code "sudo_password": ask the person, and call again.
   */
  setup(options: SetupOptions): Promise<SetupResult>;
  /** Whether a machine can be a host, changing nothing on it. */
  check(machine: string, options?: { identity?: string }): Promise<Machine>;
  /** Stops hollow on a host set up with setup() and removes its service (purge: its images and token too), then forgets it. */
  uninstall(name: string, options?: { purge?: boolean; sudoPassword?: string; identity?: string }): Promise<void>;
}

export interface Local {
  state(): Promise<LocalState>;
  /** Lets agents use this desktop until the share ends (24 hours at most). */
  share(options: ShareOptions): Promise<LocalState>;
  /** Takes it back. */
  unshare(): Promise<LocalState>;
}

/** A gateway's refusal, with the status it answered and the reason it gave. Status 0 is a gateway that could not be reached. */
export class GatewayError extends Error {
  readonly status: number;
  /** What kind of refusal it is, when an app can do something about it: "sudo_password" when sudo on a machine wants one. */
  readonly code: string | undefined;

  constructor(message: string, status: number, options?: { cause?: unknown; code?: string }) {
    super(message, options);
    this.name = "GatewayError";
    this.status = status;
    this.code = options?.code;
  }
}

/**
 * The path of a desk under /v1/desks. A handle is host/id, two path segments,
 * each escaped on its own: the gateway splits on the slash between them.
 * "local" is the machine's own desk, local/desktop, as the gateway also says.
 */
export function deskPath(handle: string): string {
  const h = handle === "local" ? "local/desktop" : handle;
  const parts = h.split("/");
  if (parts.length !== 2 || parts.some((p) => p === "" || p === "." || p === "..")) {
    throw new TypeError(`${JSON.stringify(handle)} is not a desk handle: host/id as desks() lists it, or local/desktop`);
  }
  return "/v1/desks/" + parts.map(encodeURIComponent).join("/");
}

interface SetupEvent {
  step?: SetupStep;
  done?: boolean;
  result?: SetupResult;
  error?: string;
  code?: string;
}

interface Send {
  body?: unknown;
  query?: Record<string, string | number | undefined>;
  headers?: Record<string, string>;
  signal?: AbortSignal;
}

export class Gateway {
  readonly url: string;
  readonly session: string | undefined;
  readonly hosts: Hosts;
  readonly local: Local;
  // Private, so that logging the client does not print the token.
  readonly #token: string;
  readonly #fetch: Fetch;

  constructor(options: GatewayOptions) {
    if (!options?.url) throw new TypeError("Gateway: url is needed");
    if (!options.token) throw new TypeError("Gateway: token is needed (the master token, or an embed token)");
    this.url = options.url.replace(/\/+$/, "");
    this.session = options.session;
    this.#token = options.token;
    // Looked up on each call, not bound once: a page may wrap fetch later, and
    // a fetch called off its window throws in some browsers.
    this.#fetch = options.fetch ?? ((input, init) => globalThis.fetch(input, init));

    this.hosts = {
      list: () => this.#json<HostRow[]>("GET", "/v1/hosts"),
      add: (host) => this.#json<HostRow>("POST", "/v1/hosts", { body: host }),
      remove: async (name) => {
        await this.#send("DELETE", "/v1/hosts/" + encodeURIComponent(name));
      },
      setup: (o) => this.#setup(o),
      check: (machine, o = {}) => this.#json<Machine>("POST", "/v1/hosts/check", { body: { machine, identity: o.identity } }),
      uninstall: async (name, o = {}) => {
        await this.#send("POST", "/v1/hosts/" + encodeURIComponent(name) + "/uninstall", {
          body: { purge: !!o.purge, sudo_password: o.sudoPassword, identity: o.identity },
        });
      },
    };
    this.local = {
      state: () => this.#json<LocalState>("GET", "/v1/local"),
      share: (o) => {
        const body: Record<string, unknown> = { shell: !!o.shell, files: !!o.files };
        // for_s is whole seconds on the Go side; a fraction would not decode.
        if (o.forSeconds !== undefined) body.for_s = Math.ceil(o.forSeconds);
        if (o.until !== undefined) body.until = o.until.toISOString();
        return this.#json<LocalState>("PUT", "/v1/local/share", { body });
      },
      unshare: () => this.#json<LocalState>("DELETE", "/v1/local/share"),
    };
  }

  /** The gateway's version, and the OS and architecture it runs on. */
  version(): Promise<Version> {
    return this.#json("GET", "/v1/version");
  }

  /** Every tool, with the JSON schema of what it takes. */
  tools(): Promise<Tool[]> {
    return this.#json("GET", "/v1/tools");
  }

  /**
   * Runs a tool. A tool that fails answers with isError and words an agent
   * can act on; that is a result, not a thrown error.
   */
  call(tool: string, args: Record<string, unknown> = {}, options: CallOptions = {}): Promise<ToolResult> {
    const session = options.session ?? this.session;
    return this.#json("POST", "/v1/call/" + encodeURIComponent(tool), {
      body: args,
      headers: session ? { "X-Bangboo-Session": session } : undefined,
      signal: options.signal,
    });
  }

  /** Every desk on every host, and the machine's own. */
  desks(): Promise<DeskList> {
    return this.#json("GET", "/v1/desks");
  }

  desk(handle: string): Promise<DeskRow> {
    return this.#json("GET", deskPath(handle));
  }

  async screenshot(handle: string, options: ScreenshotOptions = {}): Promise<Screenshot> {
    const res = await this.#send("GET", deskPath(handle) + "/screenshot", {
      query: { format: options.format, quality: options.quality, max_w: options.maxWidth },
      signal: options.signal,
    });
    const num = (h: string) => Number(res.headers.get(h)) || 0;
    return {
      data: new Uint8Array(await res.arrayBuffer()),
      mime: res.headers.get("Content-Type") ?? "application/octet-stream",
      screenWidth: num("X-Screen-Width"),
      screenHeight: num("X-Screen-Height"),
    };
  }

  /** Takes the desk from agents: they wait until it is handed back. */
  takeOver(handle: string): Promise<DeskRow> {
    return this.#json("POST", deskPath(handle) + "/pause", { body: { paused: true } });
  }

  handBack(handle: string): Promise<DeskRow> {
    return this.#json("POST", deskPath(handle) + "/pause", { body: { paused: false } });
  }

  /**
   * Mints an embed token for one desk: host/id, "local", or a desk's id or
   * name when only one host has it. This is what a page gets in place of the
   * master token.
   */
  async embed(desk: string, options: EmbedOptions = {}): Promise<Embed> {
    const body: Record<string, unknown> = { desk, view_only: !!options.viewOnly };
    if (options.ttlSeconds !== undefined) body.ttl_s = Math.ceil(options.ttlSeconds);
    const r = await this.#json<EmbedResponse>("POST", "/v1/embed", { body });
    return {
      url: r.url,
      token: r.token,
      expires: new Date(r.expires),
      desk: r.desk,
      ttlSeconds: r.ttl_s,
      viewOnly: r.view_only,
    };
  }

  // The answer to a setup is a line of JSON per step, then one with the
  // result or the error.
  async #setup(o: SetupOptions): Promise<SetupResult> {
    const body: Record<string, unknown> = {
      machine: o.machine,
      name: o.name,
      port: o.port,
      image: o.image,
      sudo_password: o.sudoPassword,
      identity: o.identity,
    };
    if (o.idleSeconds !== undefined) body.idle_s = Math.ceil(o.idleSeconds);
    const res = await this.#send("POST", "/v1/hosts/setup", { body, signal: o.signal });
    if (!res.body) throw new GatewayError("the gateway answered the setup with nothing", res.status);
    const reader = res.body.getReader();
    const decoder = new TextDecoder();
    let buf = "";
    for (;;) {
      const { value, done } = await reader.read();
      buf += decoder.decode(value ?? new Uint8Array(), { stream: !done });
      let nl: number;
      while ((nl = buf.indexOf("\n")) >= 0) {
        const line = buf.slice(0, nl).trim();
        buf = buf.slice(nl + 1);
        if (!line) continue;
        const ev = JSON.parse(line) as SetupEvent;
        if (ev.step) o.onProgress?.(ev.step);
        if (!ev.done) continue;
        reader.cancel().catch(() => {});
        if (ev.error) throw new GatewayError(ev.error, 502, { code: ev.code });
        if (!ev.result) throw new GatewayError("the setup ended with no result", 502);
        return ev.result;
      }
      if (done) throw new GatewayError("the setup's answer ended before it said how it went", 502);
    }
  }

  async #json<T>(method: string, path: string, init?: Send): Promise<T> {
    const res = await this.#send(method, path, init);
    return (await res.json()) as T;
  }

  async #send(method: string, path: string, init: Send = {}): Promise<Response> {
    const headers: Record<string, string> = { Authorization: `Bearer ${this.#token}`, ...init.headers };
    let body: string | undefined;
    if (init.body !== undefined) {
      headers["Content-Type"] = "application/json";
      body = JSON.stringify(init.body);
    }
    let url = this.url + path;
    if (init.query) {
      const q = new URLSearchParams();
      for (const [k, v] of Object.entries(init.query)) if (v !== undefined) q.set(k, String(v));
      const qs = q.toString();
      if (qs) url += "?" + qs;
    }
    let res: Response;
    try {
      res = await this.#fetch(url, { method, headers, body, signal: init.signal });
    } catch (err) {
      if (isAbort(err)) throw err;
      throw new GatewayError(`could not reach the gateway at ${this.url}: ${messageOf(err)}`, 0, { cause: err });
    }
    if (!res.ok) throw await errorOf(res);
    return res;
  }
}

// The gateway answers every refusal as {"error": "..."}; anything else in
// front of it (a proxy, a crash) gets its status line.
async function errorOf(res: Response): Promise<GatewayError> {
  let msg = "";
  let code: string | undefined;
  try {
    const j = (await res.json()) as { error?: unknown; code?: unknown } | null;
    if (j && typeof j.error === "string") msg = j.error;
    if (j && typeof j.code === "string") code = j.code;
  } catch {
    // not JSON
  }
  return new GatewayError(msg || `${res.status} ${res.statusText}`.trim(), res.status, { code });
}

function isAbort(err: unknown): boolean {
  return typeof err === "object" && err !== null && (err as { name?: string }).name === "AbortError";
}

function messageOf(err: unknown): string {
  if (err instanceof Error) {
    // undici says "fetch failed" and keeps the reason in cause.
    const cause = (err as { cause?: unknown }).cause;
    return cause instanceof Error ? `${err.message} (${cause.message})` : err.message;
  }
  return String(err);
}
