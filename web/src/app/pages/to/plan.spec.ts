import { planStations } from './plan';

const st = (n: number, busy = false) => ({ station: { id: `s${n}`, number: n }, busy });
const nums = (m: Map<string, { number: number | null } | null>) => Object.fromEntries([...m].map(([k, v]) => [k, v?.number ?? null]));

describe('planStations', () => {
  it('gives free stations in call order, none when they run out', () => {
    const plan = planStations([{ key: 'a' }, { key: 'b' }, { key: 'c' }], [st(2), st(1, true), st(3)], new Map());
    expect(nums(plan)).toEqual({ a: 2, b: 3, c: null });
  });

  it('follows stations freeing up', () => {
    const ready = [{ key: 'a' }, { key: 'b' }];
    expect(nums(planStations(ready, [st(1, true), st(2, true)], new Map()))).toEqual({ a: null, b: null });
    expect(nums(planStations(ready, [st(1, true), st(2)], new Map()))).toEqual({ a: 2, b: null });
  });

  it('keeps own stations and honours picks while free', () => {
    const ready = [{ key: 'a' }, { key: 'b', ownStation: 's1' }, { key: 'c' }];
    const picks = new Map([['c', 's2']]);
    expect(nums(planStations(ready, [st(1), st(2), st(3)], picks))).toEqual({ a: 3, b: 1, c: 2 });
    // Picked station busy now: back to automatic.
    expect(nums(planStations(ready, [st(1), st(2, true), st(3)], picks))).toEqual({ a: 3, b: 1, c: null });
    // "No station" stays none.
    expect(nums(planStations([{ key: 'a' }], [st(1)], new Map([['a', '']])))).toEqual({ a: null });
  });

  it("uses the event's own stations before shared ones", () => {
    const stations = [{ ...st(1), rank: 1 }, { ...st(5), rank: 0 }];
    expect(nums(planStations([{ key: 'a' }, { key: 'b' }], stations, new Map()))).toEqual({ a: 5, b: 1 });
  });

  it('is empty without stations', () => {
    expect(planStations([{ key: 'a' }], [], new Map()).size).toBe(0);
  });
});
