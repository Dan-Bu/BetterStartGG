import { Component, computed, input, linkedSignal, output, signal } from '@angular/core';
import { ReportPayload, SetData } from '../core/models';

interface Player {
  id: string;
  name: string;
}

/**
 * Score entry for one set: tap a score per player (winner follows from the
 * scores), or tap a name to only pick the winner, or DQ a player.
 */
@Component({
  selector: 'app-report-form',
  template: `
    <div class="form" (keydown.escape)="cancel.emit()">
      @for (p of players(); track p.id; let i = $index) {
        <div class="player" [class.win]="winner() === p.id" [class.dq]="dq() === p.id">
          <button type="button" class="name" (click)="pickWinner(p.id)" [title]="'Winner: ' + p.name">
            {{ p.name }}
          </button>
          <span class="scores" role="group" [attr.aria-label]="'Games won by ' + p.name">
            @for (n of scoreRange(); track n) {
              <button type="button" class="score" [class.on]="scores()[p.id] === n" (click)="setScore(p.id, n)">
                {{ n }}
              </button>
            }
          </span>
          @if (allowDq()) {
            <button type="button" class="dq-btn" [class.on]="dq() === p.id" (click)="toggleDq(p.id)" title="Disqualify">DQ</button>
          }
        </div>
      }
      <div class="actions">
        <button type="button" class="submit" [disabled]="!result()" (click)="submit()">{{ label() }}</button>
        <button type="button" class="ghost" (click)="cancel.emit()">Cancel</button>
      </div>
    </div>
  `,
  styles: `
    .form { display: grid; gap: .4rem; padding-top: .5rem; border-top: 1px solid var(--border); margin-top: .4rem; }
    .player { display: flex; flex-wrap: wrap; gap: .3rem; align-items: center; }
    .name { flex: 1 1 7rem; min-width: 0; background: none; color: var(--text); padding: .35rem .5rem; text-align: left; border: 1px solid var(--border);
            overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
    .player.win .name { border-color: var(--ok); color: var(--ok); font-weight: 700; }
    .player.dq .name { border-color: var(--bad); color: var(--bad); text-decoration: line-through; }
    .scores { display: flex; gap: .25rem; }
    .score, .dq-btn { padding: .35rem .5rem; background: var(--bg); color: var(--text); border: 1px solid var(--border); min-width: 2rem; }
    .score.on { background: var(--accent); border-color: var(--accent); }
    .dq-btn { color: var(--bad); font-size: .8rem; }
    .dq-btn.on { background: var(--bad); color: #fff; }
    .actions { display: flex; gap: .5rem; margin-top: .2rem; }
    .submit { flex: 1; }
    .ghost { background: none; border: 1px solid var(--border); color: var(--muted); }
  `,
})
export class ReportForm {
  readonly set = input.required<SetData>();
  /** TOs can DQ; players cannot. */
  readonly allowDq = input(true);
  readonly report = output<ReportPayload>();
  readonly cancel = output<void>();

  protected readonly chosen = signal<string | null>(null);
  protected readonly dq = signal<string | null>(null);

  protected readonly players = computed<Player[]>(() =>
    (this.set().slots ?? [])
      .filter((s) => s.entrant)
      .map((s) => ({ id: String(s.entrant!.id), name: s.entrant!.name ?? '?' })),
  );

  /** Games won per player; starts at 0–0, so a 2–0 is one tap on the 2. */
  // Keyed on the players only (a computed string, so equal keys stop here):
  // live updates of the set keep what was tapped.
  private readonly playerKey = computed(() => this.players().map((p) => p.id).join('|'));
  protected readonly scores = linkedSignal<string, Record<string, number>>({
    source: this.playerKey,
    computation: (ids) => zeros(ids.split('|').filter(Boolean)),
  });

  private zeros(): Record<string, number> {
    return zeros(this.players().map((p) => p.id));
  }

  /** 0 … games needed to win (best of 3 → 0-2; unknown → 0-3). */
  protected readonly scoreRange = computed(() => {
    const bo = this.set().bestOf;
    const max = bo && bo > 0 ? Math.ceil(bo / 2) : 3;
    return Array.from({ length: max + 1 }, (_, i) => i);
  });

  /** Winner: DQ'd player's opponent, else the higher score, else the tapped name. */
  protected readonly winner = computed(() => {
    const ps = this.players();
    if (ps.length !== 2) return null;
    const dq = this.dq();
    if (dq) return ps.find((p) => p.id !== dq)!.id;
    const sc = this.scores();
    const [a, b] = ps.map((p) => sc[p.id]);
    if (a != null && b != null && a !== b) return a > b ? ps[0].id : ps[1].id;
    return this.chosen();
  });

  protected readonly result = computed<ReportPayload | null>(() => {
    const w = this.winner();
    if (!w) return null;
    if (this.dq()) return { winnerId: w, isDQ: true };
    const sc = this.scores();
    const ps = this.players();
    const complete = ps.every((p) => sc[p.id] != null);
    // Scores only count if both are entered and agree with the winner.
    if (complete && sc[w] > Math.max(...ps.filter((p) => p.id !== w).map((p) => sc[p.id]))) {
      return { winnerId: w, scores: { ...sc } };
    }
    return { winnerId: w };
  });

  protected readonly label = computed(() => {
    const r = this.result();
    if (!r) return 'Pick scores or the winner';
    const ps = this.players();
    const name = (id: string) => ps.find((p) => p.id === id)?.name ?? '?';
    if (r.isDQ) return `DQ ${name(this.dq()!)} — ${name(r.winnerId)} advances`;
    if (r.scores) {
      const loser = ps.find((p) => p.id !== r.winnerId)!;
      return `Report: ${name(r.winnerId)} wins ${r.scores[r.winnerId]}–${r.scores[loser.id]}`;
    }
    return `Report: ${name(r.winnerId)} wins`;
  });

  protected setScore(id: string, n: number) {
    this.dq.set(null);
    this.scores.update((s) => ({ ...s, [id]: n }));
  }

  protected pickWinner(id: string) {
    this.dq.set(null);
    this.chosen.set(id);
    // A conflicting score would override the tap; drop scores that disagree.
    const sc = this.scores();
    const other = this.players().find((p) => p.id !== id)?.id;
    if (other && sc[id] != null && sc[other] != null && sc[id] < sc[other]) this.scores.set(this.zeros());
  }

  protected toggleDq(id: string) {
    this.dq.update((d) => (d === id ? null : id));
  }

  protected submit() {
    const r = this.result();
    if (r) this.report.emit(r);
  }
}

function zeros(ids: string[]): Record<string, number> {
  return Object.fromEntries(ids.map((id) => [id, 0]));
}
