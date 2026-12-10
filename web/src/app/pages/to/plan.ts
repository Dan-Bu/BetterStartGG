import { StationInfo } from '../../core/models';

/** A ready set as the station plan sees it. */
export interface PlanRow {
  key: string;
  ownStation?: string | null; // station the set already has on start.gg
}

/**
 * Station each ready set (in call order) would be called to: the TO's pick
 * while that station is free, else the set's own station, else the lowest
 * free one (own stations before shared). null: none free, or the TO chose
 * none ('' in picks).
 * Empty when there are no stations at all.
 */
export function planStations(
  ready: PlanRow[],
  stations: { station: StationInfo; busy: boolean; rank?: number }[],
  picks: ReadonlyMap<string, string>,
): Map<string, StationInfo | null> {
  const plan = new Map<string, StationInfo | null>();
  if (!stations.length) return plan;
  const free = new Map(
    [...stations]
      .filter((s) => !s.busy)
      // The event's own stations (rank 0) before shared ones, then by number.
      .sort((a, b) => (a.rank ?? 0) - (b.rank ?? 0) || (a.station.number ?? 0) - (b.station.number ?? 0))
      .map((s) => [String(s.station.id), s.station]),
  );
  const take = (key: string, id: string) => {
    const s = free.get(id);
    if (s) {
      free.delete(id);
      plan.set(key, s);
    }
  };
  for (const r of ready) {
    const p = picks.get(r.key);
    if (p === '') plan.set(r.key, null);
    else if (p) take(r.key, p);
  }
  for (const r of ready) if (!plan.has(r.key) && r.ownStation != null) take(r.key, String(r.ownStation));
  for (const r of ready) {
    if (plan.has(r.key)) continue;
    const next = free.keys().next();
    if (next.done) plan.set(r.key, null);
    else take(r.key, next.value);
  }
  return plan;
}
