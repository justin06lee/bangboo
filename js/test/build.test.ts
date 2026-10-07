// The build and the staging, done into temporary directories: what ships is
// what these look at.

import { beforeAll, describe, expect, test } from "bun:test";
import { existsSync, readFileSync, statSync } from "node:fs";
import { join, resolve } from "node:path";
import { script, tmp } from "./helpers.js";

const js = resolve(import.meta.dir, "..");
const out = join(tmp(), "dist");

function bun(args: string[]) {
  const r = Bun.spawnSync([process.execPath, ...args], { cwd: js, stdout: "pipe", stderr: "pipe" });
  return { code: r.exitCode, stdout: r.stdout.toString(), stderr: r.stderr.toString() };
}

beforeAll(() => {
  const r = bun(["scripts/build.ts", "--out", out]);
  if (r.code !== 0) throw new Error(`the build failed:\n${r.stdout}\n${r.stderr}`);
}, 120_000);

const read = (f: string) => readFileSync(join(out, f), "utf8");

describe("build", () => {
  test("makes every entry and its declarations", () => {
    for (const f of ["index", "client", "element", "engine", "proxy", "cli"]) {
      expect(existsSync(join(out, `${f}.js`))).toBe(true);
      expect(existsSync(join(out, `${f}.d.ts`))).toBe(true);
    }
    expect(existsSync(join(out, "types.d.ts"))).toBe(true);
    expect(existsSync(join(out, "phaethon-desk.d.ts"))).toBe(true);
  });

  test("ships the gateway's own <phaethon-desk>, byte for byte", () => {
    expect(read("phaethon-desk.js")).toBe(readFileSync(join(js, "../gateway/web/phaethon-desk.js"), "utf8"));
    expect(read("element.js")).toContain('import"./phaethon-desk.js"');
  });

  test("what a page imports never reaches for Node", () => {
    for (const f of ["client.js", "element.js", "client.d.ts", "element.d.ts", "types.d.ts"]) {
      expect([f, /["']node:|\brequire\(|\bBuffer\b|\bprocess\./.test(read(f))]).toEqual([f, false]);
    }
  });

  test("the element's types: the tag, and no React", () => {
    const d = read("element.d.ts");
    expect(d).toContain('"phaethon-desk": PhaethonDeskElement');
    expect(d).toContain("PhaethonDeskAttributes");
    // Consumers may not have React's types: nothing may point at them.
    expect(d).not.toMatch(/["']react["']|@types\/react|JSX\./);
  });

  test("the node entry imports the client rather than carrying a copy", () => {
    expect(read("index.js")).toContain('from "./client.js"');
    expect(read("engine.js")).toContain('from "./client.js"');
    expect(read("index.js")).not.toContain("class Gateway");
  });

  test("the CLI is executable, for node", () => {
    expect(read("cli.js").startsWith("#!/usr/bin/env node\n")).toBe(true);
    expect(statSync(join(out, "cli.js")).mode & 0o111).not.toBe(0);
  });

  test("runs on Node: imports, the element on a server, an engine started and stopped, the proxy", () => {
    const engine = script(
      tmp(),
      "bangboo",
      `printf '{"url":"http://127.0.0.1:9","token":"t0ken","component":"c","version":"v","pid":%d}\\n' $$\ncat >/dev/null`,
    );
    const r = Bun.spawnSync(["node", join(import.meta.dir, "fixtures/node-check.mjs"), out, engine], { stdout: "pipe", stderr: "pipe" });
    expect(r.stderr.toString()).toBe("");
    expect(r.stdout.toString().trim()).toBe("node ok");
    expect(r.exitCode).toBe(0);
  }, 30_000);
});

describe("stage", () => {
  test("makes the SDK and a package per binary, under the scope given", () => {
    const d = tmp();
    const bins = join(d, "dist");
    script(bins, "bangboo-darwin-arm64", "echo darwin-arm64");
    script(bins, "bangboo-linux-amd64", "echo linux-amd64");
    const staged = join(d, "out");
    const r = bun(["scripts/stage.ts", "--version", "v1.2.3", "--dist", bins, "--scope", "@acme", "--out", staged, "--build", out]);
    expect(r.code).toBe(0);
    // The missing ones are said, not fatal.
    expect(r.stderr).toContain("no package for darwin-x64");
    expect(r.stderr).toContain("no package for linux-arm64");

    const pkg = (p: string) => JSON.parse(readFileSync(join(staged, p, "package.json"), "utf8"));
    const linux = pkg("bangboo-linux-x64");
    expect(linux).toMatchObject({ name: "@acme/bangboo-linux-x64", version: "1.2.3", os: ["linux"], cpu: ["x64"], files: ["bin"] });
    expect(linux.bin).toBeUndefined();
    const bin = join(staged, "bangboo-linux-x64/bin/bangboo");
    expect(statSync(bin).mode & 0o777).toBe(0o755);
    expect(readFileSync(bin, "utf8")).toContain("linux-amd64");
    expect(pkg("bangboo-darwin-arm64")).toMatchObject({ os: ["darwin"], cpu: ["arm64"] });
    expect(existsSync(join(staged, "bangboo-darwin-x64"))).toBe(false);

    const sdk = pkg("sdk");
    expect(sdk.name).toBe("@acme/sdk");
    expect(sdk.version).toBe("1.2.3");
    expect(sdk.private).toBeUndefined();
    expect(sdk.scripts).toBeUndefined();
    expect(sdk.devDependencies).toBeUndefined();
    expect(sdk.optionalDependencies).toEqual({ "@acme/bangboo-darwin-arm64": "1.2.3", "@acme/bangboo-linux-x64": "1.2.3" });
    expect(Object.keys(sdk.exports)).toEqual([".", "./client", "./element", "./phaethon-desk.js", "./package.json"]);
    expect(sdk.bin).toEqual({ "phaethon-sdk": "dist/cli.js" });
    expect(existsSync(join(staged, "sdk/dist/phaethon-desk.js"))).toBe(true);
    expect(existsSync(join(staged, "sdk/LICENSE"))).toBe(true);
    const readme = readFileSync(join(staged, "sdk/README.md"), "utf8");
    expect(readme).not.toContain("@phaethon/");
    expect(readme).toContain("@acme/sdk");
  });

  test("refuses to stage nothing", () => {
    const d = tmp();
    script(d, "unrelated", "true");
    const r = bun(["scripts/stage.ts", "--version", "1.0.0", "--dist", d, "--out", join(d, "out"), "--build", out]);
    expect(r.code).toBe(1);
    expect(r.stderr).toContain("no bangboo-<goos>-<goarch> binaries");
  });

  test("refuses a version that is not one", () => {
    const r = bun(["scripts/stage.ts", "--version", "latest", "--dist", tmp(), "--build", out]);
    expect(r.code).toBe(1);
    expect(r.stderr).toContain("not a semver version");
  });
});
