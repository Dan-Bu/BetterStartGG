# start.gg API: verified behaviour

Observed against a private test tournament (bracket: 6 entrants, double elimination) on 2026-12-06.
These findings drive the sync and the offline bracket design.
Re-check them if start.gg changes its API.

## IDs
- IDs come back as **JSON numbers** (`"id": 11327`), although the GraphQL type is `ID`. This is handled by `startgg.ID`.
- Sets in a group that has **not started** have IDs of the form `preview_<groupId>_<round>_<index>`, e.g. `preview_3556788_-2_1`.
- Mutations accept preview IDs. `markSetCalled` on a preview set **starts the group** (state 1 → 2) and returns the real numeric ID.
- **Set identifiers (A, B, C… "AT") are stable** across the preview → real switch. Map old to new IDs via `phaseGroup + identifier`.

## Set state (`Set.state`)
| value | meaning | seen after |
|---|---|---|
| 1 | not started / created | initial, `resetSet` |
| 6 | called | `markSetCalled` |
| 2 | in progress | `markSetInProgress` |
| 3 | completed | `reportBracketSet`, bye auto-complete |

Phase group state: 1 = not started, 2 = started. It **stays 2 after resetting all sets**.

## Bracket links (`SetSlot`)
- `prereqType: "seed"` means `prereqId` is a seed ID (first-round slot).
- `prereqType: "set"` means `prereqId` is a set ID, and `prereqPlacement` 1 = winner, 2 = loser of that set.
- `prereqType: "bye"` means an empty slot (`prereqId` may point at the bye set it came from).
- Sets with a bye are auto-completed (state 3, `displayScore: "Bye"`). Bye sets are hidden unless `filters: {showByes: true}` and `slots(includeByes: true)`.
- `winnerId` is an **entrant** ID.

## Reporting
- `reportBracketSet(setId, winnerId, gameData)` returns the reported set **plus every dependent set it changed**. That includes chains of auto-completed bye sets: the loser of A went A → S (bye) → V (bye) → H in one response.
- `isDQ: true` gives `displayScore: "DQ"`. Game data gives e.g. `"Gryphon 2 - Rat 1"`.
- `resetSet(setId, resetDependentSets: true)` cleanly undoes the set and its dependents, including the bye chain.

## Seeding
- `swapSeeds(phaseId, seed1Id, seed2Id)` works with a personal token. The bracket reflects it immediately.
- After the phase has started, the API answers **`"Cannot modify seeds on started phases."`**, even if every set has been reset.

## Read lag (important for sync)
- After the group started, `phaseGroup.sets` returned **0 sets for ~50 s**, then all 23 with real IDs.
- `filters: {updatedAfter: T}` returned nothing for T a few seconds before a change. With T ≥ 60 s back, it returned everything. **The filter is unreliable for incremental polling.**
- `Cache-Control: private, max-age=0`, so this is not HTTP caching. It is likely an index that lags behind writes.
- Consequences:
  - **Mutation responses are authoritative.** The poller must not overwrite local state with remote data whose `Set.updatedAt` is older than what a mutation already returned.
  - The poller fetches full phase groups and diffs them locally.

## Creating tournaments / events (checked 2026-12-07)
- The public API has **no mutation to create a tournament or an event** (schema introspection: the only mutations are
  assignStation, assignStream, deletePhase, deleteStation, deleteWave, generateRegistrationToken, markSetCalled,
  markSetInProgress, registerForTournament, reportBracketSet, resetSet, resolveScheduleConflicts, swapSeeds,
  updateBracketSet, updatePhaseGroups, updatePhaseSeeding, updateVodUrl, upsertPhase, upsertStation, upsertWave).
- So tournaments and events are created on start.gg; BetterStartGG can then add phases
  (`upsertPhase`) and stations (`upsertStation`).
- `upsertPhase(eventId, payload: {name, groupCount, bracketType})` works on an existing event (verified with
  2 pools, then `deletePhase`); deleting a phase also deletes its groups. Without `phaseId` it appends a phase.
- A new event made in start.gg's UI already has one phase ("Bracket"), so templates only add phases missing by name.
- Cloudflare quick tunnels (checked 2026-12-07, cloudflared 2026.12.0): no account, random
  `https://<words>.trycloudflare.com` address per start, printed on cloudflared's stderr. They do not pass
  Server-Sent Events (Cloudflare docs), so tunnel clients long-poll `/api/updates`; a held request of 25 s
  passed fine, and an event reached a waiting client about 0.1 s after it happened. cloudflared forwards the
  visitor address in `Cf-Connecting-Ip`. GitHub's release API gives each asset a `digest` (`sha256:…`), used
  to check the download.
- `https://www.start.gg/create` answers 200. Admin pages answer 200 without a login when the route exists and 404
  when it does not (checked 2026-12-07): `admin/tournament/<slug>/event-create` (create-event wizard), `/event-setup`
  (events list), `/attendees`, `/dashboard`, `/brackets` exist; `/events`, `/settings/events`, `/details` do not.
- Unpublished tournaments are missing from `currentUser.tournaments`; finding a just-created one also tries the slug
  start.gg derives from the name (`tournament/<lowercase-name-with-dashes>`) and requires owner/admin rights.

## Matching players to entrants (checked 2026-12-07)
- `event.entrants.nodes.participants.user.id` is visible with a TO token: 12 of 13 entrants of a real event had it.
  Entrants added by name only (no start.gg account, like the 6 in the test tournament) have no user.
- Still open: whether `reportBracketSet` with a **player's** token (`tournament.reporter`) succeeds for their own set.
  If start.gg refuses it, the action is marked failed and the TO can retry it with their own login.

## OAuth login (verified 2026-12-07)
- start.gg accepts the GitHub Pages relay `https://dan-bu.github.io/BetterStartGG/callback.html` as redirect URI;
  the full flow (authorize → relay → `/auth/callback` on the LAN address → token exchange → `currentUser` → TO check) works.

## Adding entrants / starting brackets (checked 2026-12-07)
- **No user search.** The only lookups are `user(id)` and `user(slug)`; `slug` is the profile slug (`user/<hash>`).
  `user(slug: "<gamerTag>")` returns *some* account, usually not the player with that tag. Never use it as search.
- **No email lookup** (only `Participant.email`, for participants already in your tournament).
- **No mutation for name-only (anonymous) attendees.** start.gg's web admin can add those; the public API can't.
- `generateRegistrationToken(registration: {eventIds}, userId)` works with a TO token and returns a 16-character
  opaque token.
- `registerForTournament` **only** works with such a token ("Only `registrationToken` based registration is supported
  via GQL API as of now"). Verified 2026-12-07 with the TO's own user on the test tournament: it registers the token's
  user **even while registration is closed**, and for someone already registered it returns the existing participant
  (no duplicate).
- A player's own login (no admin rights) **cannot** generate a token: `generateRegistrationToken` answers
  "You do not have permission to edit this entity" (seen 2026-12-08 with a real player). `/api/join` therefore
  falls back to the TO's login; through the internet tunnel only while `tournament.isRegistrationOpen` is true
  (and `registrationClosesAt` / `eventRegistrationClosesAt` have not passed).
- Not verified: a token generated by the TO for *another* user (needs a second account to test).
- **No "start bracket" mutation.** Verified earlier: `markSetCalled` on a set of an unstarted group starts the group
  (preview IDs become real).

## OAuth on phones with the start.gg app installed (2026-12-08)

The start.gg app can take over the login link: the player confirms in the app, and the app opens the
redirect (our relay → `/auth/callback`) in the phone's default browser, not in the browser that started
the login. That browser has no nonce cookie. `/auth/callback` then finishes the code exchange but asks
"Log in as <tag>?" before creating the session (`POST /auth/finish`), so a login link alone can't log
someone into another person's account. The signed state carries its start time; logins older than
10 minutes are refused either way.
