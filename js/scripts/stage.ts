// Makes the directories npm publishes from: the SDK, and one package per
// platform that holds that platform's bangboo. The SDK names the platform
// packages as optional dependencies, each with "os" and "cpu", so an install
// fetches the one for the machine it runs on and skips the rest.
//
//   bun scripts/stage.ts --version 0.3.0 --dist ../dist [--scope @phaethon] [--out out] [--build dist]
//
// --dist holds the release binaries, named bangboo-<goos>-<goarch>. A
// platform whose binary is not there is left out, with a warning. --build is
// the SDK as `bun run build` made it, copied as it is: js/dist unless said.
//
// The scope is the publisher's to choose, and this is the one place it is
// said. The SDK reads it back from its own name at run time, to find the
// platform packages.

import { chmodSync, copyFileSync, cpSync, existsSync, mkdirSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { parseArgs } from "node:util";

// The README is written for this scope, and says the packages' names in it.
const DEFAULT_SCOPE = "@phaethon";

const { values } = parseArgs({
  args: Bun.argv.slice(2),
  options: {
    version: { type: "string" },
    dist: { type: "string" },
    scope: { type: "string", default: DEFAULT_SCOPE },
    out: { type: "string", default: "out" },
    build: { type: "string" },
  },
  strict: true,
});

const die = (msg: string): never => {
  console.error(`stage: ${msg}`);
  process.exit(1);
};

// A tag is v0.3.0; npm wants 0.3.0.
const version = (values.version ?? die("--version is needed, such as --version 0.3.0")).replace(/^v/, "");
if (!/^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$/.test(version)) die(`--version ${version} is not a semver version`);
const scope = values.scope!;
if (!/^@[a-z0-9][a-z0-9._~-]*$/.test(scope)) die(`--scope ${scope} is not an npm scope, such as ${DEFAULT_SCOPE}`);
const dist = resolve(values.dist ?? die("--dist is needed: the directory with bangboo-<goos>-<goarch> binaries"));
if (!existsSync(dist)) die(`--dist ${dist} does not exist`);

const js = resolve(import.meta.dir, "..");
const repo = resolve(js, "..");
const out = resolve(values.out!);
const build = values.build ? resolve(values.build) : join(js, "dist");
if (!existsSync(join(build, "index.js"))) die(`${build} is not a build of the SDK: run \`bun run build\` first`);

// Go's names for what npm calls os and cpu.
const PLATFORMS = [
  { goos: "darwin", goarch: "arm64", os: "darwin", cpu: "arm64" },
  { goos: "darwin", goarch: "amd64", os: "darwin", cpu: "x64" },
  { goos: "linux", goarch: "amd64", os: "linux", cpu: "x64" },
  { goos: "linux", goarch: "arm64", os: "linux", cpu: "arm64" },
];

const dev = JSON.parse(readFileSync(join(js, "package.json"), "utf8"));
const common = {
  license: dev.license,
  repository: dev.repository,
  homepage: dev.homepage,
};

// Only what this script makes is cleared: --out may be a directory with
// other things in it.
mkdirSync(out, { recursive: true });
for (const d of readdirSync(out)) {
  if (d === "sdk" || /^bangboo-[a-z0-9]+-[a-z0-9]+$/.test(d)) rmSync(join(out, d), { recursive: true, force: true });
}

const writeJSON = (path: string, v: unknown) => writeFileSync(path, JSON.stringify(v, null, 2) + "\n");

const staged: string[] = [];
for (const p of PLATFORMS) {
  const bin = join(dist, `bangboo-${p.goos}-${p.goarch}`);
  if (!existsSync(bin)) {
    console.warn(`stage: warning: no ${bin}, so no package for ${p.os}-${p.cpu}`);
    continue;
  }
  const name = `${scope}/bangboo-${p.os}-${p.cpu}`;
  const dir = join(out, `bangboo-${p.os}-${p.cpu}`);
  mkdirSync(join(dir, "bin"), { recursive: true });
  copyFileSync(bin, join(dir, "bin/bangboo"));
  chmodSync(join(dir, "bin/bangboo"), 0o755);
  copyFileSync(join(repo, "LICENSE"), join(dir, "LICENSE"));
  writeFileSync(
    join(dir, "README.md"),
    `# ${name}\n\nThe bangboo binary for ${p.os}-${p.cpu}. Install ${scope}/sdk, which depends on this and finds it.\n`,
  );
  writeJSON(join(dir, "package.json"), {
    name,
    version,
    description: `The bangboo binary for ${p.os}-${p.cpu}, for ${scope}/sdk.`,
    ...common,
    os: [p.os],
    cpu: [p.cpu],
    files: ["bin"],
    // Yarn's Plug'n'Play would otherwise keep it in a zip, where it cannot run.
    preferUnplugged: true,
  });
  staged.push(name);
  console.log(`staged ${name}@${version}`);
}
if (staged.length === 0) die(`no bangboo-<goos>-<goarch> binaries in ${dist}`);

// The SDK's manifest is the one in js/, published: its exports, bin and the
// rest, under the scope's name, with the platform packages it can use.
const sdk = join(out, "sdk");
mkdirSync(sdk, { recursive: true });
cpSync(build, join(sdk, "dist"), { recursive: true });
chmodSync(join(sdk, "dist/cli.js"), 0o755);
copyFileSync(join(repo, "LICENSE"), join(sdk, "LICENSE"));
// The README speaks of the packages by name, and the names follow the scope.
writeFileSync(join(sdk, "README.md"), readFileSync(join(js, "README.md"), "utf8").replaceAll(`${DEFAULT_SCOPE}/`, `${scope}/`));
writeJSON(join(sdk, "package.json"), {
  name: `${scope}/sdk`,
  version,
  description: dev.description,
  keywords: dev.keywords,
  ...common,
  type: dev.type,
  exports: dev.exports,
  bin: dev.bin,
  files: dev.files,
  engines: dev.engines,
  optionalDependencies: Object.fromEntries(staged.map((n) => [n, version])),
});
console.log(`staged ${scope}/sdk@${version} in ${out}`);
