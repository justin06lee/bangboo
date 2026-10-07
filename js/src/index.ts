// The whole SDK, for a backend: Node, Bun, or Electron's main process. A page
// imports @phaethon/sdk/client and @phaethon/sdk/element instead, which never
// reach for node: modules.

export { Gateway, GatewayError, deskPath } from "./client.js";
export type {
  CallOptions,
  Embed,
  EmbedOptions,
  Fetch,
  GatewayOptions,
  HostAdd,
  Hosts,
  Local,
  Screenshot,
  ScreenshotOptions,
  ShareOptions,
} from "./client.js";

export {
  PLATFORMS,
  asarUnpacked,
  binaryPath,
  mcpServer,
  platformOfTriple,
  platformPackage,
  run,
  rustTriple,
  serveDesktop,
  startGateway,
} from "./engine.js";
export type {
  BinaryOptions,
  DesktopOptions,
  EngineOptions,
  GatewayStartOptions,
  McpServer,
  Platform,
  RunOptions,
  RunResult,
  Running,
  RunningGateway,
  ServedDesktop,
  StartOptions,
  StopOptions,
} from "./engine.js";

export { createProxy, proxyFetch } from "./proxy.js";
export type { Proxy, ProxyOptions } from "./proxy.js";

export type * from "./types.js";
