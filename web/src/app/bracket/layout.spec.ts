import { SetData } from '../core/models';
import { describeSlot, elbow, isByeSet, layoutElimination, layoutTree, poolStandings } from './layout';
import fixture from './fixtures/double-elim-6.json';

// Real start.gg data: 6 entrants, double elimination (23 sets incl. byes).
const sets = fixture as unknown as SetData[];
const idents = (cols: { sets: SetData[] }[]) => cols.map((c) => c.sets.map((s) => s.identifier).join(''));

describe('layoutElimination', () => {
  const layout = layoutElimination(sets);

  it('hides bye sets', () => {
    const shown = [...layout.winners, ...layout.losers].flatMap((c) => c.sets);
    expect(shown.some(isByeSet)).toBe(false);
    expect(shown.length).toBe(11); // 23 sets − 12 involving byes
  });

  it('orders winners columns by round, splitting grand final and reset', () => {
    expect(layout.winners.map((c) => c.title)).toEqual([
      'Winners Quarter-Final',
      'Winners Semi-Final',
      'Winners Final',
      'Grand Final',
      'Grand Final Reset',
    ]);
    expect(idents(layout.winners)).toEqual(['AB', 'CD', 'E', 'F', 'G']);
  });

  it('orders losers columns from first to last round', () => {
    expect(layout.losers.map((c) => c.title)).toEqual(['Losers Quarter-Final', 'Losers Semi-Final', 'Losers Final']);
    expect(idents(layout.losers)).toEqual(['HI', 'J', 'K']);
  });

  it('keeps feeder sets aligned with the sets they feed', () => {
    // C is fed by L (bye) and A; D by M (bye) and B → A above B.
    const r1 = layout.winners[0].sets.map((s) => s.identifier);
    expect(r1.indexOf('A')).toBeLessThan(r1.indexOf('B'));
  });
});

describe('describeSlot', () => {
  const byId = new Map(sets.map((s) => [String(s.id), s]));
  const slotsOf = (ident: string) => sets.find((s) => s.identifier === ident)!.slots!;

  it('names the source set', () => {
    expect(describeSlot(slotsOf('E')[0], byId)).toBe('Winner of C');
    expect(describeSlot(slotsOf('G')[1], byId)).toBe('Loser of F');
  });

  it('looks through hidden bye sets', () => {
    // H's second slot is fed by bye sets V ← S ← loser of A.
    expect(describeSlot(slotsOf('H')[1], byId)).toBe('Loser of A');
  });

  it('shows an empty placeholder set (players from an earlier phase) as —', () => {
    const empty = { id: 'p', identifier: 'P', slots: [{ prereqType: 'bye' }, { prereqType: 'bye' }] } as unknown as SetData;
    const m = new Map([['p', empty]]);
    expect(describeSlot({ prereqType: 'set', prereqId: 'p', prereqPlacement: 1 } as never, m)).toBe('—');
  });
});

describe('layoutTree', () => {
  const [winners, losers] = layoutTree(sets);
  const at = (side: typeof winners, ident: string) => side.sets.find((p) => p.set.identifier === ident)!;

  it('builds winners and losers trees', () => {
    expect(winners.name).toBe('Winners');
    expect(losers.name).toBe('Losers');
    expect(winners.sets.length).toBe(7);
    expect(losers.sets.length).toBe(4);
  });

  it('draws one line per same-side winner feed (no lines for losers dropping down)', () => {
    // C←A, D←B, E←C, E←D, F←E, G←F
    expect(winners.edges.length).toBe(6);
    // J←H, J←I, K←J
    expect(losers.edges.length).toBe(3);
  });

  it('puts a set midway between its feeders', () => {
    const c = at(winners, 'C').y;
    const d = at(winners, 'D').y;
    expect(at(winners, 'E').y).toBe((c + d) / 2);
    expect(at(losers, 'J').y).toBe((at(losers, 'H').y + at(losers, 'I').y) / 2);
  });

  it('keeps a single-feeder set level with its feeder', () => {
    expect(at(winners, 'C').y).toBe(at(winners, 'A').y);
    expect(at(winners, 'F').y).toBe(at(winners, 'E').y);
  });
});

describe('elbow', () => {
  it('is a straight line when both ends are level', () => {
    expect(elbow(0, 50, 40, 50)).toBe('M0 50H40');
  });

  it('turns with rounded corners, vertical part midway', () => {
    const d = elbow(0, 0, 40, 100);
    expect(d).toBe('M0 0H6Q20 0 20 14V86Q20 100 34 100H40');
  });

  it('shrinks the radius for small offsets', () => {
    expect(elbow(0, 0, 40, 6)).toBe('M0 0H17Q20 0 20 3V3Q20 6 23 6H40');
  });
});

describe('layoutTree lines', () => {
  const [winners] = layoutTree(sets);
  it('connects single-feeder matches with straight, centered lines', () => {
    // E → F (Winners Final → Grand Final) is level: straight line.
    expect(winners.edges.filter((e) => !e.d.includes('Q')).length).toBeGreaterThanOrEqual(3);
  });
});

describe('poolStandings', () => {
  const p = (id: number, name: string, score: number | null = null) =>
    ({ entrant: { id, name }, standing: score == null ? null : { placement: null, stats: { score: { value: score } } } }) as never;
  const set = (ident: string, a: unknown, b: unknown, winnerId: number | null) =>
    ({ id: ident, identifier: ident, round: 1, winnerId, slots: [a, b] }) as unknown as SetData;

  it('ranks by sets, then game difference, and counts sets left', () => {
    const t = poolStandings([
      set('A', p(1, 'Ann', 2), p(2, 'Bob', 0), 1),
      set('B', p(3, 'Cid', 2), p(4, 'Dee', 1), 3),
      set('C', p(1, 'Ann', 1), p(3, 'Cid', 2), 3),
      set('D', p(2, 'Bob', 2), p(4, 'Dee', 0), 2),
      set('E', p(1, 'Ann'), p(4, 'Dee'), null),
      set('F', p(2, 'Bob', -1), p(3, 'Cid', 0), 2), // DQ: counts the set, not the games
    ]);
    expect(t.map((r) => `${r.name} ${r.setsWon}-${r.setsLost}`)).toEqual(['Cid 2-1', 'Bob 2-1', 'Ann 1-1', 'Dee 0-2']);
    expect(t.find((r) => r.name === 'Ann')!.left).toBe(1);
  });
});
