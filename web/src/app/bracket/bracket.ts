import { Component, computed, input, output } from '@angular/core';
import { SetData } from '../core/models';
import { SetCard } from './set-card';
import { TREE, layoutByRound, layoutTree, poolStandings } from './layout';

@Component({
  selector: 'app-bracket',
  imports: [SetCard],
  templateUrl: './bracket.html',
  styleUrl: './bracket.scss',
})
export class Bracket {
  readonly sets = input.required<SetData[]>();
  readonly bracketType = input<string | null>(null);
  /** Allow dragging first-round players onto each other (before the phase starts). */
  readonly seedEdit = input(false);
  readonly seedSwap = output<{ from: string; to: string }>();
  /** Sets can be clicked (TO: report them). */
  readonly pickable = input(false);
  readonly pick = output<SetData>();

  protected readonly tree = TREE;
  /** CSS variables so set cards render at exactly the size the layout assumes. */
  protected readonly cardVars = {
    '--card-w': `${TREE.cardW}px`,
    '--card-h': `${TREE.cardH}px`,
    '--meta-h': `${TREE.metaH}px`,
    '--row-h': `${TREE.rowH}px`,
  };

  protected readonly elimination = computed(() => {
    const t = this.bracketType();
    return !t || t === 'SINGLE_ELIMINATION' || t === 'DOUBLE_ELIMINATION';
  });

  protected readonly sides = computed(() => (this.elimination() ? layoutTree(this.sets()) : []));
  protected readonly rounds = computed(() => (this.elimination() ? [] : layoutByRound(this.sets())));
  protected readonly roundRobin = computed(() => this.bracketType() === 'ROUND_ROBIN');
  protected readonly standings = computed(() => (this.roundRobin() ? poolStandings(this.sets()) : []));
  protected readonly byId = computed(() => new Map(this.sets().map((s) => [String(s.id), s])));
}
