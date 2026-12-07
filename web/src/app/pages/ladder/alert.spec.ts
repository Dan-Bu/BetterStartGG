import { describe, expect, it } from 'vitest';
import { scoreOptions } from './alert';

describe('scoreOptions', () => {
  it('lists wins then losses for a best of 5', () => {
    expect(scoreOptions(5).map((o) => o.label)).toEqual(['3–0', '3–1', '3–2', '2–3', '1–3', '0–3']);
    expect(scoreOptions(5)[3]).toEqual({ label: '2–3', mine: 2, theirs: 3 });
  });

  it('has one win and one loss for a best of 1', () => {
    expect(scoreOptions(1).map((o) => [o.mine, o.theirs])).toEqual([
      [1, 0],
      [0, 1],
    ]);
  });
});
