# Callout

A portable tournament-organizer tool for local FGC events, built on the [start.gg API](https://developer.start.gg/docs/intro/).
It runs from a USB stick on the venue laptop and serves the venue network:

- **TO dashboard**, one tab per event: call, start, report, DQ and reset sets. Stations can be given to one event or
  shared. **Automatic mode** calls sets to free stations by itself, most urgent first (longest chain of sets still to
  come, so the losers side keeps moving), never a player who is still in another set.
- **Live brackets** for stream and projector screens.
- **Players on phones**: log in with their own start.gg account; report bracket sets (the opponent or a TO confirms
  before it goes to start.gg) and queue, play and report ladder matches.

Every action is written back to start.gg, so the official bracket stays correct. When venue internet drops, actions queue locally and sync later.

## Layout

| Path | What |
|---|---|
| `cmd/callout` | Entry point: data folder, LAN server, opens browser |
| `internal/startgg` | start.gg API client library (rate limiting, errors, pagination) |
| `internal/store` | SQLite file in the data folder: settings, cached bracket sets |
| `internal/syncer` | Poller: start.gg → store → devices (stale-read safe) |
| `internal/actions` | Outbox: call/start/report/DQ/reset applied locally first, sent to start.gg in order, conflicts flagged |
| `internal/schedule` | Call order (critical path + waiting time), stations per event, automatic mode |
| `internal/auth` | start.gg OAuth login per device (via the GitHub Pages relay), sessions, TO check |
| `internal/bracket` | Local bracket progression (winners/losers advance, byes, grand final reset), so play continues offline |
| `internal/seeding` | Seeding before a phase starts: full reorder or swap, applied to the bracket preview at once |
| `internal/syncer` (players) | Known-player directory from the TO's earlier tournaments (start.gg has no user search) |
| `internal/live` | Event hub: Server-Sent Events on the LAN, long-polling (`/api/updates`) through the tunnel |
| `internal/ladder` | Ladder: queue, Elo matchmaking, accept window, report/confirm, season and event points |
| `internal/tunnel` | Cloudflare quick tunnel (`cloudflared`, no account) so players can connect from anywhere |
| `internal/public` | Marks requests that came through the tunnel (never "the laptop", never TO) |
| `internal/api` | HTTP API + embedded UI serving |
| `internal/webdist` | `go:embed` of the built Angular app |
| `web/` | Angular UI |
| `notes/` | Verified start.gg API behaviour (read before touching sync) |
| `schema/` | Introspected start.gg schema (`cd scripts && npm run introspect`) |
| `docs/` | GitHub Pages: info page + OAuth redirect relay (`callback.html`) |
| `scripts/build.mjs` | Builds the UI + binaries for all OSes into `dist/usb/Callout` |

## Development

Requires Go ≥ 1.24 and Node ≥ 22.

```sh
go test ./...                       # library + server tests (live tests need .env)
go generate ./internal/startgg      # regenerate typed queries after editing queries/*.graphql
go run ./cmd/callout          # server on :8420 (data in ./data)
cd web && npm start                 # UI dev server on :4200, proxies /api to :8420
node scripts/build.mjs [--local]    # USB build → dist/usb/Callout
```

For schema introspection and live tests, copy `.env.example` to `.env` and add a start.gg personal token.
Only use a **private test tournament**.

### Login

TOs and players log in with their own start.gg account (OAuth). Register an OAuth app on start.gg with the
redirect URI `https://dan-bu.github.io/BetterStartGG/callback.html`, then enter client ID and secret on the
setup page (on the laptop) or put `STARTGG_CLIENT_ID` / `STARTGG_CLIENT_SECRET` in `.env`.
With `STARTGG_TOKEN` set, the laptop itself counts as TO without logging in (development only).
The TO dashboard is at `/to`. The QR code on the home page and projector screen opens the ladder (`/ladder`).
At `/join` (My matches) players see their matches and report them, and get a "Register here!" link to the tournament's start.gg sign-up page: the result waits until the
opponent confirms it (or reports the same) or a TO confirms it on the dashboard or in the bracket; a disagreement goes to the TO.
