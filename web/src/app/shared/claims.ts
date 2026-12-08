import { SetClaim, SetData } from '../core/models';

/** "Ann wins 2–1" for a player's report on a set. */
export function describeClaim(c: SetClaim, set: SetData): string {
  const slots = set.slots ?? [];
  const name = (id: string) => slots.find((s) => String(s.entrant?.id) === id)?.entrant?.name ?? '?';
  const sc = c.report.scores;
  const loser = slots.map((s) => String(s.entrant?.id)).find((id) => id !== c.report.winnerId);
  const score = sc && loser && sc[c.report.winnerId] != null && sc[loser] != null ? ` ${sc[c.report.winnerId]}–${sc[loser]}` : '';
  return `${name(c.report.winnerId)} wins${score}`;
}
