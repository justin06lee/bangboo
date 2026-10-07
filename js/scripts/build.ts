// Builds dist/.
//
// Each source file becomes one module, and the imports between them stay
// imports: the Gateway that index.js exports is the one client.js exports, so
// an app that imports both has one class, and instanceof works across them.
// What a page loads is built for the browser and the rest for Node, and a
// page's module that reaches for node: anyway fails the build. Declarations
// come from tsc. The element's script is copied from the gateway, where it
// lives, not kept here.
//
//   bun scripts/build.ts [--out DIR]

import type { BunPlugin } from "bun";
import { chmodSync, copyFileSync, mkdirSync, readFileSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { parseArgs } from "node:util";

const root = resolve(import.meta.dir, "..");
const { values } = parseArgs({ args: Bun.argv.slice(2), options: { out: { type: "string" } }, strict: true });
const out = resolve(root, values.out ?? "dist");
const src = join(root, "src");

// Keeps every import of another file in src/ as an import.
const keepImports: BunPlugin = {
  name: "keep-imports",
  setup(b) {
    b.onResolve({ filter: /^\.\.?\// }, (args) => (args.kind === "entry-point-build" ? undefined : { path: args.path, external: true }));
  },
};

async function build(target: "browser" | "node", entries: string[]): Promise<void> {
  const r = await Bun.build({
    entrypoints: entries.map((e) => join(src, e)),
    root: src,
    outdir: out,
    target,
    format: "esm",
    plugins: [keepImports],
  });
  if (!r.success) {
    for (const log of r.logs) console.error(log);
    throw new Error(`the ${target} build failed`);
  }
}

rmSync(out, { recursive: true, force: true });
mkdirSync(out, { recursive: true });

await build("browser", ["client.ts", "element.ts"]);
await build("node", ["index.ts", "engine.ts", "proxy.ts", "cli.ts"]);

copyFileSync(join(root, "../gateway/web/phaethon-desk.js"), join(out, "phaethon-desk.js"));
copyFileSync(join(src, "phaethon-desk.d.ts"), join(out, "phaethon-desk.d.ts"));
chmodSync(join(out, "cli.js"), 0o755);

const tsc = Bun.spawnSync([join(root, "node_modules/.bin/tsc"), "-p", join(root, "tsconfig.build.json"), "--outDir", out], {
  cwd: root,
  stdout: "inherit",
  stderr: "inherit",
});
if (tsc.exitCode !== 0) throw new Error("tsc failed");

for (const f of ["client.js", "element.js", "phaethon-desk.js"]) {
  const code = readFileSync(join(out, f), "utf8");
  if (/\bfrom\s*["']node:|\bimport\s*\(?\s*["']node:|\brequire\s*\(/.test(code)) {
    throw new Error(`${f} is for pages, and it reaches for Node`);
  }
}

// Bun's bundler has dropped re-exports of kept imports before (when
// package.json had a sideEffects field): the build would succeed, and the
// package would export nothing. Load what was built and see.
const built = await import(join(out, "index.js"));
for (const name of ["Gateway", "GatewayError", "startGateway", "serveDesktop", "binaryPath", "createProxy", "proxyFetch"]) {
  if (typeof built[name] !== "function") throw new Error(`dist/index.js does not export ${name}`);
}

console.log(`built ${out}`);
