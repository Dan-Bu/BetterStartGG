#!/usr/bin/env node
// Builds BetterStartGG:
//   1. Angular UI (web/) → copied into internal/webdist/dist for go:embed
//   2. Go binaries → dist/usb/BetterStartGG/ (ready to copy onto a USB stick)
//
// Usage:
//   node scripts/build.mjs          # all platforms
//   node scripts/build.mjs --local  # only this machine's platform (faster)
//   node scripts/build.mjs --no-ui  # skip the Angular build (reuse last one)

import { execSync } from 'node:child_process';
import { cpSync, mkdirSync, readdirSync, rmSync, writeFileSync, existsSync } from 'node:fs';
import { join, resolve, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';
import os from 'node:os';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const args = new Set(process.argv.slice(2));
const run = (cmd, opts = {}) => execSync(cmd, { stdio: 'inherit', cwd: root, ...opts });

const targets = [
  { goos: 'windows', goarch: 'amd64', name: 'BetterStartGG-windows.exe' },
  { goos: 'darwin', goarch: 'arm64', name: 'BetterStartGG-macos-apple' },
  { goos: 'darwin', goarch: 'amd64', name: 'BetterStartGG-macos-intel' },
  { goos: 'linux', goarch: 'amd64', name: 'BetterStartGG-linux' },
];

// 1. UI
const webDir = join(root, 'web');
const embedDir = join(root, 'internal', 'webdist', 'dist');
if (!args.has('--no-ui')) {
  if (!existsSync(join(webDir, 'node_modules'))) run('npm ci', { cwd: webDir });
  run('npx ng build --configuration production', { cwd: webDir });
  for (const f of readdirSync(embedDir)) {
    if (f !== '.gitkeep') rmSync(join(embedDir, f), { recursive: true, force: true });
  }
  cpSync(join(webDir, 'dist', 'web', 'browser'), embedDir, { recursive: true });
}

// 2. Go binaries
let version = 'dev';
try {
  version = execSync('git describe --tags --always --dirty', { cwd: root }).toString().trim();
} catch {}

const outDir = join(root, 'dist', 'usb', 'BetterStartGG');
rmSync(join(root, 'dist', 'usb'), { recursive: true, force: true });
mkdirSync(outDir, { recursive: true });

const goosMap = { win32: 'windows', darwin: 'darwin', linux: 'linux' };
const goarchMap = { x64: 'amd64', arm64: 'arm64' };
const selected = args.has('--local')
  ? targets.filter((t) => t.goos === goosMap[os.platform()] && t.goarch === goarchMap[os.arch()])
  : targets;

for (const t of selected) {
  console.log(`go build ${t.goos}/${t.goarch} → ${t.name}`);
  run(
    `go build -trimpath -ldflags "-s -w -X main.version=${version}" -o "${join(outDir, t.name)}" ./cmd/betterstartgg`,
    { env: { ...process.env, CGO_ENABLED: '0', GOOS: t.goos, GOARCH: t.goarch } },
  );
}

writeFileSync(
  join(outDir, 'README.txt'),
  `BetterStartGG ${version}

Copy this whole folder onto a USB stick. At the venue:

  Windows : double-click BetterStartGG-windows.exe
            (allow access for "Private networks" when Windows Firewall asks,
             so phones on the venue Wi-Fi can connect)
  macOS   : right-click BetterStartGG-macos-apple (Apple chip) or
            BetterStartGG-macos-intel → Open → Open (first time only)
  Linux   : run ./BetterStartGG-linux

Your browser opens automatically. Data (login sessions, cached brackets,
reports waiting to be sent) is kept in the "data" folder here.

Treat the stick like a key: the data folder holds start.gg login tokens.
If you lose it, revoke the app's access in your start.gg settings.
`,
);
console.log(`\nDone: ${outDir}`);
