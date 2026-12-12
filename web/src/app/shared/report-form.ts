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
    .form { display: grid; gap: .45rem; padding-top: .6rem; border-top: 1px solid var(--border); margin-top: .5rem; }
    .player { display: flex; flex-wrap: wrap; gap: .3rem; align-items: center; }
    button { min-height: 2.1rem; }
    .name { flex: 1 1 7rem; min-width: 0; justify-content: flex-start; background: var(--bg); color: var(--text); padding: .35rem .6rem;
            border: 1px solid var(--border); font-weight: 500; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
    .name:hover:not(:disabled) { background: var(--surface-2); border-color: var(--border-strong); }
    .player.win .name { border-color: var(--ok); color: var(--ok); background: rgb(55 211 154 / .08); font-weight: 700; }
    .player.dq .name { border-color: var(--bad); color: var(--bad); text-decoration: line-through; }
    .scores { display: flex; gap: .25rem; }
    .score, .dq-btn { padding: .35rem .55rem; min-width: 2.1rem; background: var(--bg); color: var(--text); border: 1px solid var(--border);
                      font-variant-numeric: tabular-nums; }
    .score:hover:not(:disabled), .dq-btn:hover:not(:disabled) { background: var(--surface-2); border-color: var(--border-strong); }
    .score.on, .score.on:hover:not(:disabled) { background: var(--accent); border-color: var(--accent); color: #fff; }
    .dq-btn { color: var(--bad); font-size: .8rem; }
    .dq-btn.on, .dq-btn.on:hover:not(:disabled) { background: var(--bad); border-color: var(--bad); color: #fff; }
    .actions { display: flex; gap: .5rem; margin-top: .25rem; }
    .submit { flex: 1; }
  `,
})
export class ReportForm {
  readonly set = input.required<SetData>();
  /** TOs can DQ; players cannot. */
  readonly allowDq = input(true);
  /** Only a full score counts (the winner has all the games needed): ladder Elo needs it. */
  readonly fullScore = input(false);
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
    if (this.fullScore()) {
      const need = this.scoreRange().length - 1;
      const loser = ps.find((p) => p.id !== w)!.id;
      return complete && sc[w] === need && sc[loser] < need ? { winnerId: w, scores: { ...sc } } : null;
    }
    // Scores only count if both are entered and agree with the winner.
    if (complete && sc[w] > Math.max(...ps.filter((p) => p.id !== w).map((p) => sc[p.id]))) {
      return { winnerId: w, scores: { ...sc } };
    }
    return { winnerId: w };
  });

  protected readonly label = computed(() => {
    const r = this.result();
    if (!r) return this.fullScore() ? 'Pick the score' : 'Pick scores or the winner';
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
    if (this.fullScore()) {
      // The winner has all the games; the loser keeps a score below that.
      const need = this.scoreRange().length - 1;
      const other = this.players().find((p) => p.id !== id)?.id;
      this.scores.update((s) => ({ ...s, [id]: need, ...(other && s[other] >= need ? { [other]: 0 } : {}) }));
      return;
    }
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
