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
