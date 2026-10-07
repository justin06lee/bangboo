import { describe, expect, test } from "bun:test";
import { mkdirSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { join } from "node:path";
import { Gateway } from "../src/client.js";
import {
  asarUnpacked,
  binaryPath,
  findBinary,
  mcpServer,
  platformOfTriple,
  platformPackage,
  run,
  rustTriple,
  serveDesktop,
  startGateway,
  type Lookup,
} from "../src/engine.js";
import { alive, eventually, script, tmp } from "./helpers.js";

const notInstalled = (id: string): string => {
  throw new Error(`Cannot find module '${id}'`);
};

function lookup(over: Partial<Lookup>): Lookup {
  return { env: {}, execPath: "/usr/local/bin/node", platform: "darwin", arch: "arm64", electron: false, resolve: notInstalled, ...over };
}

function file(path: string): string {
  mkdirSync(join(path, ".."), { recursive: true });
  writeFileSync(path, "#!/bin/sh\n");
  return path;
}

// A node_modules with the platform package in it, and a resolver that looks there.
function withPackage(root: string, platform = "darwin", arch = "arm64") {
  const pkg = platformPackage(platform, arch);
  const dir = join(root, "node_modules", pkg);
  file(join(dir, "package.json"));
  writeFileSync(join(dir, "package.json"), JSON.stringify({ name: pkg, version: "0.0.0" }));
  const bin = file(join(dir, "bin/bangboo"));
  return { bin, resolve: (id: string) => createRequire(join(root, "index.js")).resolve(id) };
}

describe("binaryPath", () => {
  test("the platform package is named after this package's scope", () => {
    expect(platformPackage("darwin", "arm64")).toBe("@phaethon/bangboo-darwin-arm64");
    expect(platformPackage("linux", "x64")).toBe("@phaethon/bangboo-linux-x64");
  });

  test("the binary option comes first", () => {
    const d = tmp();
    const mine = file(join(d, "mine"));
    const env = file(join(d, "env"));
    const app = join(d, "app/MyApp");
    file(join(d, "app/bangboo"));
    const { resolve } = withPackage(d);
    expect(findBinary(lookup({ binary: mine, env: { PHAETHON_BANGBOO: env }, execPath: app, resolve }))).toBe(mine);
  });

  test("a binary option naming nothing is an error, not a fallback", () => {
    const d = tmp();
    const { resolve } = withPackage(d);
    expect(() => findBinary(lookup({ binary: join(d, "missing"), resolve }))).toThrow(/the binary option says bangboo is at/);
  });

  test("then PHAETHON_BANGBOO", () => {
    const d = tmp();
    const env = file(join(d, "env"));
    file(join(d, "app/bangboo"));
    const { resolve } = withPackage(d);
    expect(findBinary(lookup({ env: { PHAETHON_BANGBOO: env }, execPath: join(d, "app/MyApp"), resolve }))).toBe(env);
    expect(() => findBinary(lookup({ env: { PHAETHON_BANGBOO: join(d, "nope") }, resolve }))).toThrow(/PHAETHON_BANGBOO says/);
  });

  test("then a file next to the app's executable: bangboo, or bangboo-<triple>", () => {
    const d = tmp();
    const { resolve } = withPackage(d);
    const exe = join(d, "Contents/MacOS/MyApp");
    const triple = file(join(d, "Contents/MacOS/bangboo-aarch64-apple-darwin"));
    expect(findBinary(lookup({ execPath: exe, resolve }))).toBe(triple);
    const plain = file(join(d, "Contents/MacOS/bangboo"));
    expect(findBinary(lookup({ execPath: exe, resolve }))).toBe(plain);
  });

  test("but not next to a runtime, whose directory is everybody's", () => {
    const d = tmp();
    const { bin, resolve } = withPackage(d);
    file(join(d, "bin/bangboo"));
    for (const runtime of ["node", "bun", "node.exe"]) {
      expect(findBinary(lookup({ execPath: join(d, "bin", runtime), resolve }))).toBe(bin);
    }
  });

  test("then the platform package", () => {
    const d = tmp();
    const { bin, resolve } = withPackage(d);
    expect(findBinary(lookup({ resolve }))).toBe(bin);
  });

  test("in Electron, a path inside app.asar is run from app.asar.unpacked", () => {
    const d = tmp();
    const pkg = platformPackage("darwin", "arm64");
    const packed = join(d, "MyApp.app/Contents/Resources/app.asar/node_modules", pkg, "bin/bangboo");
    const unpacked = file(join(d, "MyApp.app/Contents/Resources/app.asar.unpacked/node_modules", pkg, "bin/bangboo"));
    const resolve = () => packed;
    expect(findBinary(lookup({ electron: true, resolve }))).toBe(unpacked);
    // Outside Electron there is no archive, and the path is what it says.
    expect(() => findBinary(lookup({ electron: false, resolve }))).toThrow(/was not found/);
  });

  test("in Electron, a binary left in the archive says to unpack it", () => {
    const d = tmp();
    const packed = join(d, "Resources/app.asar/node_modules/x/bin/bangboo");
    expect(() => findBinary(lookup({ electron: true, resolve: () => packed }))).toThrow(/asarUnpack/);
  });

  test("asarUnpacked rewrites the archive's directory once, on either separator", () => {
    expect(asarUnpacked("/A/Resources/app.asar/node_modules/x")).toBe("/A/Resources/app.asar.unpacked/node_modules/x");
    expect(asarUnpacked("C:\\A\\resources\\app.asar\\node_modules\\x")).toBe("C:\\A\\resources\\app.asar.unpacked\\node_modules\\x");
    expect(asarUnpacked("/A/app.asar.unpacked/x")).toBe("/A/app.asar.unpacked/x");
    expect(asarUnpacked("/A/myapp.asar/x")).toBe("/A/myapp.asar/x");
  });

  test("nothing found says which package to install, and where bangboo runs", () => {
    let msg = "";
    try {
      findBinary(lookup({ platform: "linux", arch: "arm64" }));
    } catch (err) {
      msg = (err as Error).message;
    }
    expect(msg).toContain("@phaethon/bangboo-linux-arm64");
    expect(msg).toContain("darwin-arm64, darwin-x64, linux-x64, linux-arm64");
    expect(msg).not.toContain("next to");
  });

  test("an app's own executable is told it can carry bangboo beside it", () => {
    expect(() => findBinary(lookup({ execPath: "/opt/myapp/myapp" }))).toThrow(/put it next to \/opt\/myapp\/myapp as bangboo/);
  });

  test("a platform bangboo is not built for says so", () => {
    expect(() => findBinary(lookup({ platform: "win32", arch: "x64" }))).toThrow(
      /not built for win32-x64; it is built for darwin-arm64, darwin-x64, linux-x64, linux-arm64/,
    );
  });

  test("packageOnly, for another platform's binary, looks nowhere else", () => {
    const d = tmp();
    const env = file(join(d, "env"));
    const { bin, resolve } = withPackage(d, "linux", "x64");
    expect(findBinary(lookup({ env: { PHAETHON_BANGBOO: env }, platform: "linux", arch: "x64", resolve, packageOnly: true }))).toBe(bin);
    expect(() => findBinary(lookup({ env: { PHAETHON_BANGBOO: env }, packageOnly: true }))).toThrow(/npm install --force/);
  });

  test("binaryPath reads PHAETHON_BANGBOO from the environment", () => {
    const d = tmp();
    const env = file(join(d, "bangboo"));
    const before = process.env.PHAETHON_BANGBOO;
    process.env.PHAETHON_BANGBOO = env;
    try {
      expect(binaryPath()).toBe(env);
    } finally {
      if (before === undefined) delete process.env.PHAETHON_BANGBOO;
      else process.env.PHAETHON_BANGBOO = before;
    }
  });

  test("Rust triples, both ways", () => {
    expect(rustTriple("darwin", "arm64")).toBe("aarch64-apple-darwin");
    expect(rustTriple("darwin", "x64")).toBe("x86_64-apple-darwin");
    expect(rustTriple("linux", "x64")).toBe("x86_64-unknown-linux-gnu");
    expect(rustTriple("linux", "arm64")).toBe("aarch64-unknown-linux-gnu");
    expect(rustTriple("win32", "x64")).toBeUndefined();
    expect(platformOfTriple("aarch64-unknown-linux-gnu")).toEqual({ platform: "linux", arch: "arm64" });
    expect(platformOfTriple("nope")).toBeUndefined();
  });
});

// Fake engines: sh scripts that behave the way bangboo --embedded does, or
// the ways it could go wrong.
const READY = `printf '{"url":"http://127.0.0.1:9","token":"t0ken","component":"http://127.0.0.1:9/embed/phaethon-desk.js","version":"v9","pid":%d}\\n' $$`;

describe("startGateway", () => {
  test("waits for the ready line, passes the flags and home, and stops when stdin closes", async () => {
    const d = tmp();
    const bin = script(d, "bangboo", `echo "args: $*" >&2\necho "home: $BANGBOO_HOME" >&2\necho "extra: $EXTRA" >&2\n${READY}\ncat >/dev/null\necho "stdin closed" >&2`);
    const logs: string[] = [];
    const gw = await startGateway({
      binary: bin,
      home: join(d, "state"),
      env: { EXTRA: "yes" },
      allowOrigins: ["http://localhost:5173", "tauri://localhost"],
      addr: "127.0.0.1:0",
      onLog: (l) => logs.push(l),
    });
    expect(gw.url).toBe("http://127.0.0.1:9");
    expect(gw.token).toBe("t0ken");
    expect(gw.component).toBe("http://127.0.0.1:9/embed/phaethon-desk.js");
    expect(gw.version).toBe("v9");
    expect(alive(gw.pid)).toBe(true);
    expect(gw.client).toBeInstanceOf(Gateway);
    expect(gw.client.url).toBe("http://127.0.0.1:9");
    // The token does not come out of the object by accident.
    expect(Object.keys(gw)).not.toContain("token");
    expect(JSON.stringify(gw)).not.toContain("t0ken");
    expect(Bun.inspect(gw)).not.toContain("t0ken");

    await gw.stop();
    expect(await gw.exited).toBe(0);
    expect(alive(gw.pid)).toBe(false);
    expect(logs).toContain("args: gateway --embedded --addr 127.0.0.1:0 --allow-origin http://localhost:5173 --allow-origin tauri://localhost");
    expect(logs).toContain(`home: ${join(d, "state")}`);
    expect(logs).toContain("extra: yes");
    expect(logs).toContain("stdin closed");
    // Stopping again is the same stop.
    await gw.stop();
  });

  test("an engine that exits first is an error with what it said", async () => {
    const d = tmp();
    const bin = script(d, "bangboo", `echo "bangboo: flag provided but not defined: -embedded" >&2\nexit 3`);
    await expect(startGateway({ binary: bin })).rejects.toThrow(/exited with status 3 before it was ready:\nbangboo: flag provided but not defined/);
  });

  test("a line that is not the ready line is an error that does not repeat it", async () => {
    const d = tmp();
    const bin = script(d, "bangboo", `echo $$ > "${d}/pid"\necho "secret-ish garbage"\nexec sleep 30`);
    let msg = "";
    try {
      await startGateway({ binary: bin });
    } catch (err) {
      msg = (err as Error).message;
    }
    expect(msg).toContain("wrote something other than its ready line");
    expect(msg).not.toContain("secret-ish");
    const pid = Number(await Bun.file(join(d, "pid")).text());
    expect(await eventually(() => !alive(pid), 5000)).toBe(true);
  });

  test("an engine that never says it is ready is stopped and reported", async () => {
    const d = tmp();
    const bin = script(d, "bangboo", `echo $$ > "${d}/pid"\necho "still starting" >&2\nexec sleep 30`);
    const started = Date.now();
    await expect(startGateway({ binary: bin, timeoutMs: 400 })).rejects.toThrow(/did not say it was ready within 400ms:\nstill starting/);
    await Bun.sleep(450);
    expect(Date.now() - started).toBeLessThan(3000);
    const pid = Number(await Bun.file(join(d, "pid")).text());
    expect(await eventually(() => !alive(pid), 5000)).toBe(true);
  });

  test("an engine that will not stop is sent SIGTERM, then SIGKILL", async () => {
    const d = tmp();
    const bin = script(d, "bangboo", `trap 'echo "got TERM" >&2' TERM\n${READY}\nwhile true; do sleep 0.1; done`);
    const logs: string[] = [];
    const gw = await startGateway({ binary: bin, onLog: (l) => logs.push(l) });
    const t0 = Date.now();
    await gw.stop({ timeoutMs: 200 });
    expect(Date.now() - t0).toBeGreaterThanOrEqual(3000);
    expect(await gw.exited).toBeNull();
    expect(alive(gw.pid)).toBe(false);
    expect(logs).toContain("got TERM");
  }, 15_000);

  test("a binary that cannot be started is an error", async () => {
    const d = tmp();
    writeFileSync(join(d, "bangboo"), "not executable");
    await expect(startGateway({ binary: join(d, "bangboo") })).rejects.toThrow(/could not be started|exited/);
  });
});

describe("serveDesktop", () => {
  test("passes its flags and reads the ready line", async () => {
    const d = tmp();
    const bin = script(
      d,
      "bangboo",
      `echo "args: $*" >&2\nprintf '{"name":"studio","code":"hollow1-abc","urls":["http://127.0.0.1:7078"],"listening":["127.0.0.1:7078"],"view_only":true,"trust":["100.64.0.0/10"],"version":"v9","pid":%d}\\n' $$\ncat >/dev/null`,
    );
    const logs: string[] = [];
    const desk = await serveDesktop({
      binary: bin,
      addrs: ["127.0.0.1:0", "10.0.0.1:7078"],
      port: 7079,
      trust: ["100.64.0.0/10"],
      trustNames: ["studio.makima"],
      name: "studio",
      viewOnly: true,
      newToken: true,
      onLog: (l) => logs.push(l),
    });
    expect(desk.name).toBe("studio");
    expect(desk.code).toBe("hollow1-abc");
    expect(Object.keys(desk)).not.toContain("code");
    expect(Bun.inspect(desk)).not.toContain("hollow1-abc");
    expect(desk.urls).toEqual(["http://127.0.0.1:7078"]);
    expect(desk.listening).toEqual(["127.0.0.1:7078"]);
    expect(desk.viewOnly).toBe(true);
    expect(desk.trust).toEqual(["100.64.0.0/10"]);
    await desk.stop();
    expect(await desk.exited).toBe(0);
    expect(logs[0]).toBe(
      "args: local serve --embedded --addr 127.0.0.1:0 --addr 10.0.0.1:7078 --port 7079 --trust 100.64.0.0/10 " +
        "--trust-name studio.makima --name studio --view-only --new-token",
    );
  });
});

describe("mcpServer and run", () => {
  test("mcpServer is a stdio server config with the home in its env", () => {
    const d = tmp();
    const bin = script(d, "bangboo", "true");
    expect(mcpServer({ binary: bin, home: "/state", env: { A: "1" } })).toEqual({
      command: bin,
      args: ["mcp"],
      env: { A: "1", BANGBOO_HOME: "/state" },
    });
    expect(mcpServer({ binary: bin })).toEqual({ command: bin, args: ["mcp"], env: {} });
  });

  test("run gives back the status and both outputs", async () => {
    const d = tmp();
    const bin = script(d, "bangboo", `echo "out: $* $BANGBOO_HOME"\nread line\necho "in: $line"\necho oops >&2\nexit 4`);
    expect(await run(["host", "ls"], { binary: bin, home: "/h", input: "hello\n" })).toEqual({
      code: 4,
      stdout: "out: host ls /h\nin: hello\n",
      stderr: "oops\n",
    });
  });
});
