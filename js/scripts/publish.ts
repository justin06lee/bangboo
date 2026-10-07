// Publishes what stage.ts made: every platform package first, then the SDK,
// so the SDK never names a version of a package that is not there yet.
//
//   bun scripts/publish.ts --dir out [--dry-run] [--tag latest]
//
// A package whose version is already on the registry is skipped, so a release
// that failed half way can be run again. --dry-run packs and reports without
// publishing, and needs no npm login.

import { existsSync, readdirSync, readFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { parseArgs } from "node:util";

const { values } = parseArgs({
  args: Bun.argv.slice(2),
  options: {
    dir: { type: "string", default: "out" },
    "dry-run": { type: "boolean", default: false },
    tag: { type: "string" },
  },
  strict: true,
});

const die = (msg: string): never => {
  console.error(`publish: ${msg}`);
  process.exit(1);
};

const dir = resolve(values.dir!);
const dry = values["dry-run"]!;
const platforms = existsSync(dir) ? readdirSync(dir).filter((d) => /^bangboo-[a-z0-9]+-[a-z0-9]+$/.test(d)).sort() : [];
if (!existsSync(join(dir, "sdk/package.json"))) die(`${dir}/sdk is not staged: run scripts/stage.ts first`);
if (platforms.length === 0) die(`no platform packages in ${dir}`);

const read = (d: string) => JSON.parse(readFileSync(join(dir, d, "package.json"), "utf8")) as { name: string; version: string };

// npm will not publish a prerelease as latest without being told which tag.
const sdkVersion = read("sdk").version;
const tag = values.tag ?? (sdkVersion.includes("-") ? "next" : "latest");

function published(name: string, version: string): boolean {
  const r = Bun.spawnSync(["npm", "view", `${name}@${version}`, "version", "--json"], { stdout: "pipe", stderr: "pipe" });
  return r.exitCode === 0 && r.stdout.toString().includes(JSON.stringify(version));
}

for (const d of [...platforms, "sdk"]) {
  const { name, version } = read(d);
  if (version !== sdkVersion) die(`${name} is ${version} but the SDK is ${sdkVersion}: stage them together`);
  if (!dry && published(name, version)) {
    console.log(`${name}@${version} is already published; skipping`);
    continue;
  }
  const args = ["npm", "publish", "--access", "public", "--tag", tag];
  if (dry) args.push("--dry-run");
  console.log(`$ ${args.join(" ")}   (${name}@${version})`);
  const r = Bun.spawnSync(args, { cwd: join(dir, d), stdout: "inherit", stderr: "inherit" });
  if (r.exitCode !== 0) die(`publishing ${name}@${version} failed`);
}
console.log(dry ? "dry run: nothing was published" : `published ${platforms.length + 1} packages as ${tag}`);
