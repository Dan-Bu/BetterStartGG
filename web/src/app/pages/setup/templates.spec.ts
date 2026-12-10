import { describe, expect, it } from 'vitest';
import { EventInfo, PhaseInfo } from '../../core/models';
import { builtIn, diffPhases, phasesOf } from './templates';

const phase = (name: string, bracketType: string, groupCount = 1, phaseOrder = 1): PhaseInfo => ({
  id: name,
  name,
  state: 'CREATED',
  bracketType,
  phaseOrder,
  groupCount,
  phaseGroups: null,
});

const event = (name: string, phases: PhaseInfo[]): EventInfo => ({
  id: name,
  slug: null,
  name,
  state: null,
  numEntrants: 0,
  startAt: null,
  videogame: null,
  phases,
});


describe('templates', () => {
  it('orders phases by phaseOrder', () => {
    const e = event('SF6', [phase('Top 8', 'DOUBLE_ELIMINATION', 1, 2), phase('Pools', 'DOUBLE_ELIMINATION', 4, 1)]);
    expect(phasesOf(e).map((p) => p.name)).toEqual(['Pools', 'Top 8']);
  });

  it('adds only missing phases and notes differences', () => {
    const d = diffPhases(builtIn('pools', 4), [phase('pools', 'ROUND_ROBIN', 2), phase('Bracket', 'DOUBLE_ELIMINATION')]);
    expect(d.add.map((p) => p.name)).toEqual(['Top 8']);
    expect(d.notes.length).toBe(3); // type, pool count, extra "Bracket"
  });

});
