import { Component, computed, input } from '@angular/core';
import { SetData, SetState, SlotData } from '../core/models';
import { describeSlot } from './layout';

@Component({
  selector: 'app-set-card',
  template: `
    <div class="card" [class]="stateClass()">
      <div class="meta">
        <span class="ident">{{ set().identifier }}</span>
        @if (set().station?.number) {
          <span class="station">Station {{ set().station?.number }}</span>
        }
        <span class="badge">{{ stateLabel() }}</span>
      </div>
      @for (sl of slots(); track $index) {
        <div class="row" [class.winner]="isWinner(sl)" [class.loser]="isLoser(sl)">
          <span class="seed">{{ sl.seed?.seedNum ?? '' }}</span>
          <span class="name">{{ sl.entrant?.name ?? placeholder(sl) }}</span>
          <span class="score">{{ score(sl) }}</span>
        </div>
      }
    </div>
  `,
  styleUrl: './set-card.scss',
})
export class SetCard {
  readonly set = input.required<SetData>();
  /** All sets of the group, to name where empty slots come from. */
  readonly setsById = input<Map<string, SetData>>(new Map());

  protected readonly slots = computed(() => {
    const s = this.set().slots ?? [];
    return s.length ? s : [null, null].map(() => ({}) as SlotData);
  });

  protected readonly stateClass = computed(() => {
    switch (this.set().state) {
      case SetState.Called:
        return 'called';
      case SetState.InProgress:
        return 'live';
      case SetState.Completed:
        return 'done';
      default:
        return 'waiting';
    }
  });

  protected readonly stateLabel = computed(() => {
    switch (this.set().state) {
      case SetState.Called:
        return 'Called';
      case SetState.InProgress:
        return 'Playing';
      default:
        return '';
    }
  });

  protected isWinner(sl: SlotData) {
    const w = this.set().winnerId;
    return w != null && sl.entrant != null && String(sl.entrant.id) === String(w);
  }

  protected isLoser(sl: SlotData) {
    return this.set().winnerId != null && sl.entrant != null && !this.isWinner(sl);
  }

  protected score(sl: SlotData) {
    if (this.set().state !== SetState.Completed && this.set().state !== SetState.InProgress) return '';
    if (this.set().displayScore === 'DQ') return this.isWinner(sl) ? '✓' : 'DQ';
    const v = sl.standing?.stats?.score?.value;
    if (v != null && v >= 0) return String(v);
    return this.isWinner(sl) ? 'W' : this.isLoser(sl) ? 'L' : '';
  }

  protected placeholder(sl: SlotData) {
    return describeSlot(sl, this.setsById());
  }
}
