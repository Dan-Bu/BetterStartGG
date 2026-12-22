import { SetData, SlotData } from '../core/models';

export interface Column {
  key: string;
  title: string;
  sets: SetData[];
}

export interface BracketLayout {
  winners: Column[];
  losers: Column[];
}

/** start.gg hides sets involving a bye; so do we. */
export function isByeSet(s: SetData): boolean {
  return (s.slots ?? []).some((sl) => sl.prereqType === 'bye');
}

/**
 * Lays out an elimination bracket: winners side (round > 0) and losers side
 * (round < 0), one column per round, top-to-bottom order derived from the
 * bracket links (slot prereqs), walking back from each side's final.
 */
export function layoutElimination(all: SetData[]): BracketLayout {
  const byId = new Map(all.map((s) => [String(s.id), s]));
  const order = new Map<string, number>();
  let n = 0;

  const visit = (s: SetData, side: 1 | -1, seen: Set<string>) => {
    const id = String(s.id);
    if (seen.has(id)) return;
    seen.add(id);
    for (const sl of s.slots ?? []) {
      if ((sl.prereqType === 'set' || sl.prereqType === 'bye') && sl.prereqId) {
        const prev = byId.get(String(sl.prereqId));
        // Follow only feeds from the same side (winner of the previous set).
        if (prev && Math.sign(prev.round ?? 0) === side && (sl.prereqPlacement ?? 1) === 1) {
          visit(prev, side, seen);
        }
      }
    }
    order.set(id, n++);
  };

  for (const side of [1, -1] as const) {
    const sideSets = all.filter((s) => Math.sign(s.round ?? 0) === side);
    if (!sideSets.length) continue;
    // Roots: furthest round first (grand final / losers final).
    const roots = [...sideSets].sort((a, b) => Math.abs(b.round ?? 0) - Math.abs(a.round ?? 0) || cmpIdent(a, b));
    const seen = new Set<string>();
    for (const r of roots) visit(r, side, seen);
  }

  const columns = (side: 1 | -1): Column[] => {
    const visible = all.filter((s) => Math.sign(s.round ?? 0) === side && !isByeSet(s));
    const rounds = [...new Set(visible.map((s) => s.round ?? 0))].sort((a, b) => Math.abs(a) - Math.abs(b));
    const out: Column[] = [];
    for (const r of rounds) {
      const inRound = visible
        .filter((s) => s.round === r)
        .sort((a, b) => (order.get(String(a.id)) ?? 1e9) - (order.get(String(b.id)) ?? 1e9) || cmpIdent(a, b));
      // Same round number, different titles (Grand Final / Grand Final Reset) → separate columns.
      const titles = [...new Set(inRound.map((s) => s.fullRoundText ?? ''))];
      for (const t of titles) {
        out.push({ key: `${r}:${t}`, title: t || `Round ${r}`, sets: inRound.filter((s) => (s.fullRoundText ?? '') === t) });
      }
    }
    return out;
  };

  return { winners: columns(1), losers: columns(-1) };
}

/** Round-robin / other formats: sets grouped by round, in identifier order. */
export function layoutByRound(all: SetData[]): Column[] {
  const visible = all.filter((s) => !isByeSet(s));
  const rounds = [...new Set(visible.map((s) => s.round ?? 0))].sort((a, b) => a - b);
  return rounds.map((r) => {
    const sets = visible.filter((s) => s.round === r).sort(cmpIdent);
    return { key: String(r), title: sets[0]?.fullRoundText || `Round ${r}`, sets };
  });
}

function cmpIdent(a: SetData, b: SetData): number {
  const x = a.identifier ?? '';
  const y = b.identifier ?? '';
  return x.length - y.length || x.localeCompare(y);
}

/**
 * Describes who will fill an empty slot ("Winner of C", "Loser of A"),
 * looking through hidden bye sets to the real source set.
 */
export function describeSlot(slot: SlotData, byId: Map<string, SetData>, depth = 0): string {
  if (slot.prereqType !== 'set' || !slot.prereqId || depth > 10) return '—';
  const src = byId.get(String(slot.prereqId));
  if (!src) return '—';
  const placement = slot.prereqPlacement ?? 1;
  if (isByeSet(src) && placement === 1) {
    // The "winner" of a bye set is whoever enters it from its non-bye slot.
    const feed = (src.slots ?? []).find((s) => s.prereqType === 'set');
    if (feed) return describeSlot(feed, byId, depth + 1);
    return '—'; // an empty placeholder (players arrive from an earlier phase)
  }
  return `${placement === 2 ? 'Loser' : 'Winner'} of ${src.identifier ?? '?'}`;
}

// ---------------------------------------------------------------------------
// Tree layout with connector lines (elimination brackets)
// ---------------------------------------------------------------------------

/** Geometry in px. Set cards are rendered at exactly this size. */
export const TREE = {
  cardW: 208,
  metaH: 20,
  rowH: 28,
  get cardH() {
    return this.metaH + 2 * this.rowH;
  },
  /** Where connector lines meet a card: the divider between its two players. */
  get lineY() {
    return this.metaH + this.rowH;
  },
  colGap: 44,
  rowGap: 14,
  titleH: 26,
};

export interface PlacedSet {
  set: SetData;
  x: number;
  y: number;
}

export interface Edge {
  /** SVG path from the feeding set to the slot it feeds. */
  d: string;
  /** Feeding set is decided (its winner is known). */
  done: boolean;
}

export interface TreeSide {
  name: string;
  width: number;
  height: number;
  titles: { text: string; x: number }[];
  sets: PlacedSet[];
  edges: Edge[];
}

/**
 * Positions an elimination bracket as two trees (winners, losers) and
 * computes the connector lines. Each first-round set gets its own row; a
 * later set sits midway between the sets feeding it. Only same-side winner
 * feeds get lines (losers dropping from winners side don't, as on start.gg).
 */
export function layoutTree(all: SetData[]): TreeSide[] {
  const cols = layoutElimination(all);
  const byId = new Map(all.map((s) => [String(s.id), s]));
  const sides: TreeSide[] = [];

  for (const [name, columns] of [
    ['Winners', cols.winners],
    ['Losers', cols.losers],
  ] as const) {
    if (!columns.length) continue;
    const colOf = new Map<string, number>();
    columns.forEach((c, i) => c.sets.forEach((s) => colOf.set(String(s.id), i)));

    // feeders[target] = [{ source, slotIndex }]
    const feeders = new Map<string, { src: SetData; slot: number }[]>();
    const feedsSomething = new Set<string>();
    for (const c of columns) {
      for (const s of c.sets) {
        const list: { src: SetData; slot: number }[] = [];
        (s.slots ?? []).forEach((sl, i) => {
          const src = resolveFeeder(sl, byId);
          if (src && colOf.has(String(src.id)) && !list.some((f) => f.src === src)) {
            list.push({ src, slot: i });
            feedsSomething.add(String(src.id));
          }
        });
        feeders.set(String(s.id), list);
      }
    }

    // Post-order placement: leaves take the next row, parents the mean of their feeders.
    const row = new Map<string, number>();
    let nextLeaf = 0;
    const place = (s: SetData): number => {
      const id = String(s.id);
      const known = row.get(id);
      if (known !== undefined) return known;
      const fs = feeders.get(id) ?? [];
      const r = fs.length ? fs.map((f) => place(f.src)).reduce((a, b) => a + b, 0) / fs.length : nextLeaf++;
      row.set(id, r);
      return r;
    };
    const roots = columns
      .flatMap((c, i) => c.sets.map((s) => ({ s, i })))
      .filter(({ s }) => !feedsSomething.has(String(s.id)))
      .sort((a, b) => b.i - a.i);
    for (const { s } of roots) place(s);
    for (const c of columns) for (const s of c.sets) place(s); // anything left over

    const unit = TREE.cardH + TREE.rowGap;
    const xOf = (col: number) => col * (TREE.cardW + TREE.colGap);
    const yOf = (r: number) => TREE.titleH + r * unit;
    const placed = new Map<string, PlacedSet>();
    for (const c of columns) {
      for (const s of c.sets) {
        const id = String(s.id);
        placed.set(id, { set: s, x: xOf(colOf.get(id)!), y: yOf(row.get(id)!) });
      }
    }

    const edges: Edge[] = [];
    for (const [targetId, fs] of feeders) {
      const t = placed.get(targetId)!;
      for (const f of fs) {
        const p = placed.get(String(f.src.id))!;
        const x1 = p.x + TREE.cardW;
        const y1 = p.y + TREE.lineY;
        const x2 = t.x;
        const y2 = t.y + TREE.lineY;
        edges.push({ d: elbow(x1, y1, x2, y2), done: f.src.winnerId != null });
      }
    }

    const maxRow = Math.max(0, ...row.values());
    sides.push({
      name,
      width: xOf(columns.length - 1) + TREE.cardW,
      height: yOf(maxRow) + TREE.cardH,
      titles: columns.map((c, i) => ({ text: c.title, x: xOf(i) })),
      sets: [...placed.values()],
      edges,
    });
  }
  return sides;
}

/** Corner radius of connector lines. */
const LINE_RADIUS = 14;

/**
 * Connector from (x1,y1) to (x2,y2): horizontal, rounded turn, vertical,
 * rounded turn, horizontal; the vertical part sits midway between the columns.
 */
export function elbow(x1: number, y1: number, x2: number, y2: number): string {
  const dy = y2 - y1;
  if (Math.abs(dy) < 0.5) return `M${x1} ${y1}H${x2}`;
  const xm = (x1 + x2) / 2;
  const r = Math.min(LINE_RADIUS, Math.abs(dy) / 2, (x2 - x1) / 2);
  const s = Math.sign(dy);
  return (
    `M${x1} ${y1}H${xm - r}` +
    `Q${xm} ${y1} ${xm} ${y1 + s * r}` +
    `V${y2 - s * r}` +
    `Q${xm} ${y2} ${xm + r} ${y2}` +
    `H${x2}`
  );
}

/**
 * The visible set whose *winner* fills this slot, looking through hidden bye
 * sets; null for seeds, byes and losers dropping in.
 */
function resolveFeeder(slot: SlotData, byId: Map<string, SetData>, depth = 0): SetData | null {
  if (slot.prereqType !== 'set' || !slot.prereqId || depth > 10) return null;
  const src = byId.get(String(slot.prereqId));
  if (!src || (slot.prereqPlacement ?? 1) !== 1) return null;
  if (!isByeSet(src)) return src;
  const feed = (src.slots ?? []).find((s) => s.prereqType === 'set');
  return feed ? resolveFeeder(feed, byId, depth + 1) : null;
}

export interface PoolStanding {
  entrantId: string;
  name: string;
  setsWon: number;
  setsLost: number;
  gamesWon: number;
  gamesLost: number;
  /** Sets still to play. */
  left: number;
}

/**
 * Round-robin table from the sets alone: most sets won first, then game
 * difference, then games won. start.gg's own tiebreakers (head-to-head and
 * so on) decide the final placing; this is the live picture.
 */
export function poolStandings(all: SetData[]): PoolStanding[] {
  const rows = new Map<string, PoolStanding>();
  const row = (e: { id: unknown; name: string | null }) => {
    const id = String(e.id);
    let r = rows.get(id);
    if (!r) {
      r = { entrantId: id, name: e.name ?? '?', setsWon: 0, setsLost: 0, gamesWon: 0, gamesLost: 0, left: 0 };
      rows.set(id, r);
    }
    return r;
  };
  for (const s of all) {
    if (isByeSet(s)) continue;
    const slots = (s.slots ?? []).filter((sl) => sl.entrant);
    for (const sl of slots) row(sl.entrant!);
    if (slots.length !== 2) continue;
    const [a, b] = slots.map((sl) => row(sl.entrant!));
    if (s.winnerId == null) {
      a.left++;
      b.left++;
      continue;
    }
    const aWon = String(slots[0].entrant!.id) === String(s.winnerId);
    (aWon ? a : b).setsWon++;
    (aWon ? b : a).setsLost++;
    const ga = slots[0].standing?.stats?.score?.value;
    const gb = slots[1].standing?.stats?.score?.value;
    if (ga != null && gb != null && ga >= 0 && gb >= 0) {
      a.gamesWon += ga;
      a.gamesLost += gb;
      b.gamesWon += gb;
      b.gamesLost += ga;
    }
  }
  return [...rows.values()].sort(
    (x, y) =>
      y.setsWon - x.setsWon ||
      x.setsLost - y.setsLost ||
      y.gamesWon - y.gamesLost - (x.gamesWon - x.gamesLost) ||
      y.gamesWon - x.gamesWon ||
      x.name.localeCompare(y.name),
  );
}
