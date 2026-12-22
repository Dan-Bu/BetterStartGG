import { Component, computed, input, output, signal } from '@angular/core';
import { SetData, SetState, SlotData } from '../core/models';
import { describeSlot } from './layout';

@Component({
  selector: 'app-set-card',
  template: `
    <div
      class="card"
      [class]="stateClass()"
      [class.pickable]="canPick()"
      [attr.role]="canPick() ? 'button' : null"
      [attr.tabindex]="canPick() ? 0 : null"
      [attr.title]="canPick() ? 'Report or change this set' : null"
      (click)="canPick() && pick.emit(set())"
      (keydown.enter)="canPick() && pick.emit(set())"
    >
      <div class="meta">
        <span class="ident">{{ set().identifier }}</span>
        @if (set().station?.number) {
          <span class="station">Station {{ set().station?.number }}</span>
        }
        <span class="badge">{{ stateLabel() }}</span>
      </div>
      @for (sl of slots(); track $index) {
        <div
          class="row"
          [class.winner]="isWinner(sl)"
          [class.loser]="isLoser(sl)"
          [class.draggable]="canDrag(sl)"
          [class.drop]="dropTarget() === $index"
          [attr.draggable]="canDrag(sl) || null"
          (dragstart)="dragStart($event, sl)"
          (dragover)="dragOver($event, sl, $index)"
          (dragleave)="dropTarget.set(null)"
          (drop)="drop($event, sl)"
        >
          <span class="seed">{{ sl.seed?.seedNum ?? '' }}</span>
          <span class="name" [class.long]="(sl.entrant?.name?.length ?? 0) > 17" [attr.title]="sl.entrant?.name ?? null">{{
            sl.entrant?.name ?? placeholder(sl)
          }}</span>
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
  /** Seeded first-round players can be dragged onto each other (seeding). */
  readonly seedEdit = input(false);
  /** A player was dropped on another: swap these seed IDs. */
  readonly seedSwap = output<{ from: string; to: string }>();
  /** Sets with both players can be clicked (TO: report). */
  readonly pickable = input(false);
  readonly pick = output<SetData>();
  protected readonly canPick = computed(
    () => this.pickable() && !this.seedEdit() && (this.set().slots ?? []).filter((s) => s.entrant).length === 2,
  );
  protected readonly dropTarget = signal<number | null>(null);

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

  protected canDrag(sl: SlotData) {
    return this.seedEdit() && sl.prereqType === 'seed' && !!sl.seed?.id && !!sl.entrant;
  }

  protected dragStart(e: DragEvent, sl: SlotData) {
    if (!this.canDrag(sl) || !e.dataTransfer) return;
    e.dataTransfer.setData(SEED_MIME, String(sl.seed!.id));
    e.dataTransfer.effectAllowed = 'move';
  }

  protected dragOver(e: DragEvent, sl: SlotData, i: number) {
    if (!this.canDrag(sl) || !e.dataTransfer?.types.includes(SEED_MIME)) return;
    e.preventDefault();
    this.dropTarget.set(i);
  }

  protected drop(e: DragEvent, sl: SlotData) {
    this.dropTarget.set(null);
    const from = e.dataTransfer?.getData(SEED_MIME);
    if (!from || !this.canDrag(sl)) return;
    e.preventDefault();
    const to = String(sl.seed!.id);
    if (from !== to) this.seedSwap.emit({ from, to });
  }
}

/** Drag data type for a seed ID (so unrelated drags are ignored). */
const SEED_MIME = 'application/x-bsg-seed';
