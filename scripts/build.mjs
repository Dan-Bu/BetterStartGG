#!/usr/bin/env node
// Builds Callout:
//   1. Angular UI (web/) → copied into internal/webdist/dist for go:embed
//   2. Go binaries → dist/usb/Callout/ (ready to copy onto a USB stick)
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
  { goos: 'windows', goarch: 'amd64', name: 'Callout-windows.exe' },
  { goos: 'darwin', goarch: 'arm64', name: 'Callout-macos-apple' },
  { goos: 'darwin', goarch: 'amd64', name: 'Callout-macos-intel' },
  { goos: 'linux', goarch: 'amd64', name: 'Callout-linux' },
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

const outDir = join(root, 'dist', 'usb', 'Callout');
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
    `go build -trimpath -ldflags "-s -w -X main.version=${version}" -o "${join(outDir, t.name)}" ./cmd/callout`,
    { env: { ...process.env, CGO_ENABLED: '0', GOOS: t.goos, GOARCH: t.goarch } },
  );
}

// Cloudflare's cloudflared for "Players from anywhere": bundled for Windows
// when this machine has it already (data/tools), so the stick does not have
// to download ~60 MB at the venue. Other systems download it on first use.
const cloudflared = join(root, 'data', 'tools', 'cloudflared.exe');
if (selected.some((t) => t.goos === 'windows') && existsSync(cloudflared)) {
  cpSync(cloudflared, join(outDir, 'cloudflared.exe'));
  console.log('bundled cloudflared.exe (Windows)');
}

writeFileSync(
  join(outDir, 'README.txt'),
  `Callout ${version}
==========================================================================

A faster way to run your start.gg brackets at the venue. Everything you
do here is sent to start.gg, so the official bracket page and the
start.gg app stay correct.

Copy this whole folder onto a USB stick.


START IT
--------
  Windows : double-click Callout-windows.exe
            When Windows Firewall asks, allow "Private networks", so phones
            and screens on the venue Wi-Fi can connect.
  macOS   : right-click Callout-macos-apple (Apple chip) or
            Callout-macos-intel, choose Open, then Open again
            (first time only; the app is not signed).
  Linux   : run ./Callout-linux

Your browser opens automatically. Keep the black window open while the
event runs; closing it stops Callout.


FIRST TIME ONLY: connect to start.gg
------------------------------------
1. On start.gg, open your profile -> Developer settings -> OAuth apps and
   create an app. Redirect URI:
     https://dan-bu.github.io/BetterStartGG/callback.html
2. In Callout open "Event setup", expand "start.gg OAuth app"
   and paste the client ID and secret. They stay in the data folder.


BEFORE THE EVENT
----------------
1. Event setup -> "Log in with start.gg as TO".
2. Pick your tournament and the events to run, then "Save and start syncing".
3. Seeding (before brackets start): open an event -> "Seeding list", or drag
   players onto each other in the bracket.
4. TO dashboard (/to) -> Stations tab -> add your setups.
5. Players join themselves: the QR code on the home page -> log in -> Join.
   Or add them on the seeding list: search players from your earlier
   tournaments, or paste their start.gg profile link.
6. Seeding done: "Start bracket" (event page or seeding list). The first
   matches are called onto free stations.

New event: Event setup -> "Add an event". Create it on start.gg (the
name is copied for you); Callout finds it and adds the brackets.


DURING THE EVENT
----------------
- TO dashboard (/to): Call (puts the set on the next free station), Start,
  Report, Reset. Search players with "/".
- Projector: "Projector mode" on the home page, F for fullscreen. Move
  the mouse to pick a view: Overview (all brackets on one screen) or one
  bracket. Arrow keys switch too; bookmark the address to keep a view.
- Players: the QR code on the home page and projector opens the ladder.
  "My matches" on the home page: players join events and report their
  sets. A report waits until the opponent confirms it (or a TO does: TO
  dashboard or click the set in the bracket). Disagreements go to the TO.

LADDER (optional)
----------------
Ladders (home page, on the laptop) -> create one per game: best of 5 by
default, and a mode:
  Season           one rating per player until you end the season
  Season of events fresh ratings each event; pick a season (or add one,
                   e.g. "Winter 2026/27"), press "Award points" at the
                   end of the night; points add up over that season
  Event only       fresh ratings each event, nothing kept
Open the queue. Players open /ladder (QR code on the projector), log in,
tap Queue; when a match is found their phone rings and both have 30
seconds to accept. One player reports the score, the other confirms
(or it counts by itself after 3 minutes). Disputes show up on the
Ladders page for you to decide. The projector lists ladder matches in
their own column.


PLAYERS FROM ANYWHERE (optional)
--------------------------------
Event setup -> "Players from anywhere" -> On. Callout starts a
free Cloudflare tunnel (no account; the Windows version brings
cloudflared.exe along, other systems download it once, about 60 MB,
into the data folder) and shows
an https address and QR code on the home page and projector. Players
can then play the ladder over mobile data. TO tools stay on
the venue Wi-Fi. The address changes on every start; it stays on until
you switch it off.


No internet? Keep going. Results are saved here, the bracket advances,
and everything is sent to start.gg in order once the internet is back.
The dot top right is green when start.gg is reachable; the "Sync" panel
on the TO dashboard shows what is still waiting. If start.gg disagrees
with a result (e.g. someone reported differently in the start.gg app),
it appears there for you to decide.


SAFETY
------
Treat the stick like a key: the "data" folder holds start.gg logins.
If you lose it, remove the app under start.gg -> Developer settings, and
everyone's logins from this stick stop working.
`,
);
console.log(`\nDone: ${outDir}`);
