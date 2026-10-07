// What the gateway sends, as the Go side writes it: gateway/http.go,
// gateway/admin.go, gateway/stream.go, local/share.go and tools/tools.go.
// Field names are the JSON ones and times are the RFC 3339 strings the
// gateway sends, so a row here is the row on the wire. Where the client turns
// an answer into something friendlier (embed), it says so.

/** How a desk is: a VM's own states, and "unavailable" for this machine's desktop when it cannot be driven from here. */
export type DeskState = "ready" | "booting" | "stopped" | "failed" | "unavailable" | (string & {});

/** One desk in the gateway's list (DeskRow). */
export interface DeskRow {
  /** host/id, or local/desktop: what every call that takes a desk wants. */
  handle: string;
  host: string;
  id: string;
  name: string;
  state: DeskState;
  os: string;
  width: number;
  height: number;
  /** A person has taken the desk over; agents wait until it is handed back. */
  paused: boolean;
  watchers: number;
  /** Whether the desk can be driven now. */
  available: boolean;
  error?: string;
}

/** GET /v1/desks: every desk, and why a host's desks are missing when it did not answer. */
export interface DeskList {
  desks: DeskRow[];
  /** Host name to what went wrong reaching it. Absent when every host answered. */
  errors?: Record<string, string>;
}

/** GET /v1/version. */
export interface Version {
  bangboo: string;
  os: string;
  arch: string;
}

/** A host as the API shows it: never its token (HostRow). */
export interface HostRow {
  name: string;
  urls: string[];
  /** RFC 3339. */
  added: string;
  /** Kept in the gateway's memory only, never written to hosts.json. */
  temporary?: boolean;
  /** How the gateway set the machine up over ssh (hosts.setup), and upgrades it. */
  ssh?: string;
}

/** One thing done while setting a machine up (provision.Step). */
export interface SetupStep {
  /** reach, check, send, install, register or image. */
  stage: string;
  message: string;
}

/** A machine set up as a host (provision.Result). */
export interface SetupResult {
  /** Its name in the hosts. */
  host: string;
  /** How it was reached over ssh, and will be to upgrade it. */
  ssh?: string;
  urls: string[];
  reachable_at?: string;
  /** The hollow it runs now. */
  hollow: string;
  port: number;
  /** The Linux image desks boot from: ready, building, or as it was left. */
  image: string;
  image_error?: string;
}

/** What check() found of a machine (provision.Machine). */
export interface Machine {
  /** How it was reached; empty for the machine the gateway runs on. */
  ssh: string;
  os: string;
  arch: string;
  /** Logged in as root, so setting it up needs no sudo. */
  root: boolean;
  kvm: boolean;
  systemd: boolean;
  /** The hollow it runs now, if any. */
  hollow?: string;
  port: number;
  /** Why it cannot be a host; absent when it can. */
  problem?: string;
}

/** What the user has handed to agents of the desktop the gateway runs on (local.Share). */
export interface Share {
  /** RFC 3339: when the share ends. */
  until: string;
  shell?: boolean;
  files?: boolean;
}

/** GET /v1/local: the desktop the gateway runs on (LocalState). */
export interface LocalState {
  desk: DeskRow;
  /** A person has used the desk in the last minute, so agents wait. */
  person: boolean;
  share: Share | null;
}

/** A tool, as GET /v1/tools and MCP list it (tools.Tool). */
export interface Tool {
  name: string;
  title?: string;
  description: string;
  inputSchema: Record<string, unknown>;
  annotations?: Record<string, unknown>;
}

/** One piece of a tool's answer (tools.Content). */
export interface ToolContent {
  type: "text" | "image";
  text?: string;
  /** base64, for an image. */
  data?: string;
  mimeType?: string;
}

/** A tool's whole answer (tools.Result). isError is the tool failing, which is still a 200. */
export interface ToolResult {
  content: ToolContent[];
  isError?: boolean;
}

/** POST /v1/embed as it comes back. Gateway.embed turns it into an Embed. */
export interface EmbedResponse {
  /** The player page for this desk and token: what a plain iframe opens. */
  url: string;
  token: string;
  /** RFC 3339. */
  expires: string;
  /** The handle the token is for, spelled the one way the gateway checks it. */
  desk: string;
  ttl_s: number;
  view_only: boolean;
}

/** The line `bangboo gateway --embedded` prints on stdout when it is ready. */
export interface GatewayReady {
  url: string;
  token: string;
  /** Where the gateway serves the <phaethon-desk> script. */
  component: string;
  version: string;
  pid: number;
}

/** The line `bangboo local serve --embedded` prints on stdout when it is ready. */
export interface DesktopReady {
  name: string;
  /** A connect code: another gateway adds the desktop with it (POST /v1/hosts {code}). */
  code: string;
  urls: string[];
  listening: string[];
  view_only: boolean;
  trust: string[] | null;
  version: string;
  pid: number;
}

// The live stream, GET /v1/desks/{handle}/stream: a WebSocket. The gateway
// sends a hello as JSON whenever the geometry changes, then the screen as
// binary JPEG messages; the viewer sends StreamInput as JSON. <phaethon-desk>
// speaks all of it; these are for a program that opens the socket itself.

/** The first message on a stream, and again whenever the screen changes size. */
export interface StreamHello {
  type: "hello";
  screen_w: number;
  screen_h: number;
  frame_w: number;
  frame_h: number;
  os?: string;
  desk: string;
  /** Whether this view may send input. */
  input: boolean;
  /** Whether this view holds the desk. */
  held: boolean;
}

/** Every JSON message a stream sends. */
export type StreamMessage =
  | StreamHello
  | { type: "takeover"; held: boolean; error?: string }
  | { type: "error"; error: string }
  | { type: "notice"; message: string };

/**
 * One thing a viewer did. Coordinates are the desk's screen pixels, whatever
 * size the frames are. takeover and handback are the gateway's own: taking the
 * desk from agents, and giving it back.
 */
export type StreamInput =
  | { t: "move"; x: number; y: number }
  | { t: "down" | "up"; b: 1 | 2 | 3; x: number; y: number }
  | { t: "wheel"; dx: number; dy: number; x: number; y: number }
  | { t: "key"; keys: string }
  | { t: "type" | "paste"; text: string }
  | { t: "takeover" | "handback" };
