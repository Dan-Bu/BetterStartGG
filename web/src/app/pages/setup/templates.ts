import { EventInfo, Overview, PhaseInfo } from '../../core/models';

/** A phase to create on start.gg (what upsertPhase can set). */
export interface PhaseSpec {
  name: string;
  bracketType: string;
  groupCount: number;
}

export const norm = (s: string | null | undefined) => (s ?? '').toLowerCase().split(/\s+/).filter(Boolean).join(' ');

/** The phases of an event, in bracket order. */
export function phasesOf(e: EventInfo): PhaseSpec[] {
  return [...(e.phases ?? [])]
    .sort((a, b) => (a.phaseOrder ?? 0) - (b.phaseOrder ?? 0))
    .map((p) => ({
      name: p.name ?? 'Bracket',
      bracketType: p.bracketType ?? 'DOUBLE_ELIMINATION',
      groupCount: p.groupCount ?? 1,
    }));
}

export type BuiltIn = 'double' | 'single' | 'pools';

export function builtIn(kind: BuiltIn, pools = 4): PhaseSpec[] {
  switch (kind) {
    case 'single':
      return [{ name: 'Bracket', bracketType: 'SINGLE_ELIMINATION', groupCount: 1 }];
    case 'pools':
      return [
        { name: 'Pools', bracketType: 'DOUBLE_ELIMINATION', groupCount: Math.max(2, pools) },
        { name: 'Top 8', bracketType: 'DOUBLE_ELIMINATION', groupCount: 1 },
      ];
    default:
      return [{ name: 'Bracket', bracketType: 'DOUBLE_ELIMINATION', groupCount: 1 }];
  }
}

export interface PhaseDiff {
  /** Template phases the event lacks (matched by name). */
  add: PhaseSpec[];
  /** Things to check by hand on start.gg. */
  notes: string[];
}

/** What the event needs to match the template. Never removes anything. */
export function diffPhases(want: PhaseSpec[], have: PhaseInfo[] | null): PhaseDiff {
  const byName = new Map((have ?? []).map((p) => [norm(p.name), p]));
  const add: PhaseSpec[] = [];
  const notes: string[] = [];
  for (const w of want) {
    const h = byName.get(norm(w.name));
    if (!h) {
      add.push(w);
      continue;
    }
    if (h.bracketType && h.bracketType !== w.bracketType) {
      notes.push(`"${w.name}" is ${label(h.bracketType)}, the template uses ${label(w.bracketType)}.`);
    }
    if ((h.groupCount ?? 1) !== w.groupCount) {
      notes.push(`"${w.name}" has ${h.groupCount ?? 1} pool(s), the template ${w.groupCount}.`);
    }
  }
  const wanted = new Set(want.map((w) => norm(w.name)));
  for (const h of have ?? []) {
    if (!wanted.has(norm(h.name))) {
      notes.push(`"${h.name}" is not in the template; delete it on start.gg if you don't need it.`);
    }
  }
  return { add, notes };
}

export function label(bracketType: string | null | undefined): string {
  return (bracketType ?? '').toLowerCase().replace(/_/g, ' ');
}

export interface EventPlan extends PhaseDiff {
  template: EventInfo;
  /** The matching event of the new tournament; null = create it on start.gg. */
  target: EventInfo | null;
}

export interface PresetPlan {
  events: EventPlan[];
  /** Station numbers to create. */
  stations: number[];
}

/** Compares a series' latest tournament with the new one. */
export function planPreset(template: Overview, target: Overview): PresetPlan {
  const targets = new Map((target.events ?? []).map((e) => [norm(e.name), e]));
  const events = (template.events ?? []).map((t) => {
    const match = targets.get(norm(t.name)) ?? null;
    const diff = match ? diffPhases(phasesOf(t), match.phases) : { add: phasesOf(t), notes: [] };
    return { template: t, target: match, ...diff };
  });
  const have = new Set((target.stations?.nodes ?? []).map((s) => s.number));
  const stations = (template.stations?.nodes ?? [])
    .map((s) => s.number)
    .filter((n): n is number => n != null && !have.has(n))
    .sort((a, b) => a - b);
  return { events, stations };
}
