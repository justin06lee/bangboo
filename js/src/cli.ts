#!/usr/bin/env node
// phaethon-sdk: what a build script wants of the SDK from a shell, chiefly
// putting bangboo where a Tauri app's bundler looks for it.

import { spawnSync } from "node:child_process";
import { chmodSync, copyFileSync, mkdirSync } from "node:fs";
import { createRequire } from "node:module";
import { join, resolve } from "node:path";
import { parseArgs } from "node:util";
import { binaryPath, findBinary, ownPackage, platformOfTriple, rustTriple } from "./engine.js";

const usage = `phaethon-sdk — the bangboo binary this SDK runs

  phaethon-sdk path                 print where it is
  phaethon-sdk sidecar --out DIR [--triple T]
                                    copy it to DIR/bangboo-<triple>, the name Tauri's
                                    externalBin ["binaries/bangboo"] looks for
                                    (--out src-tauri/binaries). The triple is this
                                    machine's unless --triple names another, whose
                                    platform package then has to be installed.
  phaethon-sdk version              this SDK's version, and bangboo's

PHAETHON_BANGBOO, when set, is the binary to use.
`;

function main(argv: string[]): number {
  const [cmd, ...rest] = argv;
  switch (cmd) {
    case "path":
      noArgs(rest);
      console.log(binaryPath());
      return 0;
    case "sidecar":
      return sidecar(rest);
    case "version":
    case "--version":
    case "-v":
      return version();
    case "help":
    case "-h":
    case "--help":
      process.stdout.write(usage);
      return 0;
    case undefined:
      process.stderr.write(usage);
      return 2;
  }
  process.stderr.write(`phaethon-sdk: unknown command ${JSON.stringify(cmd)}\n\n${usage}`);
  return 2;
}

function noArgs(rest: string[]): void {
  if (rest.length) throw new Error(`unexpected ${JSON.stringify(rest[0])}`);
}

function sidecar(args: string[]): number {
  const { values } = parseArgs({ args, options: { out: { type: "string" }, triple: { type: "string" } }, strict: true });
  if (!values.out) throw new Error("sidecar needs --out DIR, such as --out src-tauri/binaries");
  const here = rustTriple();
  const triple = values.triple ?? here;
  if (!triple) throw new Error(`bangboo is not built for ${process.platform}-${process.arch}; name a target with --triple`);
  const target = platformOfTriple(triple);
  if (!target) {
    throw new Error(`no bangboo for ${triple}; there is one for aarch64-apple-darwin, x86_64-apple-darwin, x86_64-unknown-linux-gnu and aarch64-unknown-linux-gnu`);
  }
  // Another machine's binary can only come from its own platform package:
  // PHAETHON_BANGBOO and the files beside this executable are this machine's.
  const src =
    triple === here
      ? binaryPath()
      : findBinary({
          env: {},
          execPath: process.execPath,
          platform: target.platform,
          arch: target.arch,
          electron: false,
          resolve: (id) => createRequire(import.meta.url).resolve(id),
          packageOnly: true,
        });
  const out = resolve(values.out);
  mkdirSync(out, { recursive: true });
  const dest = join(out, `bangboo-${triple}`);
  copyFileSync(src, dest);
  chmodSync(dest, 0o755);
  console.log(dest);
  return 0;
}

function version(): number {
  const pkg = ownPackage();
  console.log(`${pkg.name ?? "phaethon-sdk"} ${pkg.version ?? "unknown"}`);
  let bin: string;
  try {
    bin = binaryPath();
  } catch (err) {
    console.log(`bangboo: ${(err as Error).message}`);
    return 1;
  }
  const r = spawnSync(bin, ["version"], { encoding: "utf8" });
  if (r.error || r.status !== 0) {
    console.log(`bangboo at ${bin} did not run: ${r.error?.message ?? r.stderr.trim()}`);
    return 1;
  }
  console.log(`${r.stdout.trim()} (${bin})`);
  return 0;
}

try {
  process.exitCode = main(process.argv.slice(2));
} catch (err) {
  process.stderr.write(`phaethon-sdk: ${(err as Error).message}\n`);
  process.exitCode = 1;
}
