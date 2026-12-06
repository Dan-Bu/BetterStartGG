# BetterStartGG

A portable tournament-organizer tool for local FGC events, built on the [start.gg API](https://developer.start.gg/docs/intro/).
It runs from a USB stick on the venue laptop and serves the venue network:

- **TO dashboard**: call, start, report, DQ and reset sets, all from one screen.
- **Live brackets** for stream and projector screens.
- **Phone reporting**: players log in with their own start.gg account.

Every action is written back to start.gg, so the official bracket stays correct. When venue internet drops, actions queue locally and sync later.

## Layout

| Path | What |
|---|---|
| `cmd/betterstartgg` | Entry point: data folder, LAN server, opens browser |
| `internal/startgg` | start.gg API client library (rate limiting, errors, pagination) |
| `internal/store` | SQLite file in the data folder: settings, cached bracket sets |
| `internal/syncer` | Poller: start.gg → store → devices (stale-read safe) |
| `internal/actions` | Outbox: call/start/report/DQ/reset applied locally first, sent to start.gg in order, conflicts flagged |
| `internal/auth` | start.gg OAuth login per device (via the GitHub Pages relay), sessions, TO check |
| `internal/live` | Server-Sent Events hub (live updates to every device) |
| `internal/api` | HTTP API + embedded UI serving |
| `internal/webdist` | `go:embed` of the built Angular app |
| `web/` | Angular UI |
| `notes/` | Verified start.gg API behaviour (read before touching sync) |
| `schema/` | Introspected start.gg schema (`cd scripts && npm run introspect`) |
| `docs/` | GitHub Pages: info page + OAuth redirect relay (`callback.html`) |
| `scripts/build.mjs` | Builds the UI + binaries for all OSes into `dist/usb/BetterStartGG` |

## Development

Requires Go ≥ 1.24 and Node ≥ 22.

```sh
go test ./...                       # library + server tests (live tests need .env)
go generate ./internal/startgg      # regenerate typed queries after editing queries/*.graphql
go run ./cmd/betterstartgg          # server on :8420 (data in ./data)
cd web && npm start                 # UI dev server on :4200, proxies /api to :8420
node scripts/build.mjs [--local]    # USB build → dist/usb/BetterStartGG
```

For schema introspection and live tests, copy `.env.example` to `.env` and add a start.gg personal token.
Only use a **private test tournament**.

### Login

TOs and players log in with their own start.gg account (OAuth). Register an OAuth app on start.gg with the
redirect URI `https://dan-bu.github.io/BetterStartGG/callback.html`, then enter client ID and secret on the
setup page (on the laptop) or put `STARTGG_CLIENT_ID` / `STARTGG_CLIENT_SECRET` in `.env`.
With `STARTGG_TOKEN` set, the laptop itself counts as TO without logging in (development only).
The TO dashboard is at `/to`.
