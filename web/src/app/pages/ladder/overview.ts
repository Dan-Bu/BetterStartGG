import { Component, DestroyRef, computed, inject, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { LiveService } from '../../core/live.service';
import { LadderMatch, LadderView } from '../../core/models';

/**
 * Overview of every open ladder: matches being played right now and each
 * ladder's leaderboard. Read-only and live; fits a second screen or a TV.
 */
@Component({
  selector: 'app-ladder-overview',
  imports: [RouterLink],
  template: `
    <header class="top">
      <h1>Ladders</h1>
      <a routerLink="/ladder" class="button">Play</a>
    </header>
    @if (!open().length) {
      <p class="muted">No ladder is open right now.</p>
    }
    <div class="grid">
      @for (l of open(); track l.id) {
        <section class="ladder">
          <header>
            <h2>{{ l.name }}</h2>
            <span class="muted small">{{ subtitle(l) }}</span>
            <span class="queue" [class.on]="l.queue.length">{{ l.queue.length }} in queue</span>
          </header>

          <div class="body">
            <div class="board">
              @if (l.mode === 'season_events' && l.seasonPoints?.length) {
                <h3>Season leaderboard</h3>
                <table>
                  <tr><th>#</th><th>Player</th><th>Points</th><th>Events</th></tr>
                  @for (p of l.seasonPoints!; track p.userId) {
                    <tr><td>{{ p.place }}</td><td>{{ p.tag }}</td><td>{{ p.points }}</td><td>{{ p.events }}</td></tr>
                  }
                </table>
                <h3>This event</h3>
              } @else {
                <h3>Leaderboard</h3>
              }
              @if (l.standings.length) {
                <table>
                  <tr><th>#</th><th>Player</th><th>Rating</th><th>W–L</th><th></th></tr>
                  @for (s of l.standings; track s.userId) {
                    <tr [class.fresh]="!s.place">
                      <td>{{ s.place || '–' }}</td>
                      <td>{{ s.tag }}</td>
                      <td>{{ s.rating }}</td>
                      <td>{{ s.wins }}–{{ s.losses }}</td>
                      <td class="status">{{ status(l, s.userId) }}</td>
                    </tr>
                  }
                </table>
              } @else {
                <p class="muted small">Nobody has joined yet.</p>
              }
            </div>

            <div class="matches">
              <h3>Now playing</h3>
              @for (m of matchesOf(l.id); track m.id) {
                <div class="match" [class]="m.state">
                  <span class="p" [class.win]="m.state === 'reported' && m.score[0] > m.score[1]">
                    {{ m.players[0].tag }} <span class="muted small">{{ round(m.players[0].rating) }}</span>
                  </span>
                  <span class="mid">
                    @if (m.state === 'reported' || m.state === 'disputed') {
                      {{ m.score[0] }}–{{ m.score[1] }}
                    } @else {
                      vs
                    }
                  </span>
                  <span class="p right" [class.win]="m.state === 'reported' && m.score[1] > m.score[0]">
                    <span class="muted small">{{ round(m.players[1].rating) }}</span> {{ m.players[1].tag }}
                  </span>
                  <span class="state muted small">{{ stateLabel(m) }}</span>
                </div>
              } @empty {
                <p class="muted small">No match right now.</p>
              }
            </div>
          </div>
        </section>
      }
    </div>
  `,
  styles: `
    .top { display: flex; align-items: center; gap: 1rem; }
    .top h1 { margin-right: auto; }
    /* Cards just wide enough for leaderboard and matches side by side; as many per row as fit. */
    .grid { display: grid; gap: 1rem; grid-template-columns: repeat(auto-fill, minmax(min(38rem, 100%), 1fr)); align-items: start; }
    .ladder { container-type: inline-size; }
    .body { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); gap: 1.25rem; align-items: start; }
    @container (max-width: 32rem) { .body { grid-template-columns: 1fr; } }
    .ladder { background: var(--surface); border: 1px solid var(--border); border-radius: 10px; padding: 1rem; }
    .ladder > header { display: flex; flex-wrap: wrap; align-items: baseline; gap: .25rem .6rem; }
    h2 { margin: 0; font-size: 1.2rem; }
    h3 { font-size: .8rem; text-transform: uppercase; letter-spacing: .05em; color: var(--muted); margin: 1rem 0 .4rem; }
    .small { font-size: .8rem; }
    .queue { margin-left: auto; font-size: .8rem; color: var(--muted); }
    .queue.on { color: var(--accent); font-weight: 600; }
    .match { display: grid; grid-template-columns: 1fr auto 1fr; align-items: center; gap: .1rem .6rem;
             padding: .45rem .6rem; margin-bottom: .4rem; border: 1px solid var(--border); border-left: 4px solid var(--accent);
             border-radius: 6px; background: var(--bg); }
    .match.accept, .match.reported { border-left-color: var(--warn); }
    .match.disputed { border-left-color: var(--bad); }
    .p { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-weight: 600; }
    .p.right { text-align: right; }
    .p.win { color: var(--ok); }
    .mid { color: var(--muted); font-variant-numeric: tabular-nums; }
    .state { grid-column: 1 / -1; text-align: center; }
    table { width: 100%; border-collapse: collapse; font-size: .95rem; }
    th { text-align: left; color: var(--muted); font-weight: normal; font-size: .8rem; }
    td, th { padding: .25rem .3rem; border-bottom: 1px solid var(--border); }
    td:first-child { color: var(--muted); width: 2rem; }
    tr.fresh td { color: var(--muted); }
    tr td.status { text-align: right; font-size: .8rem; color: var(--accent); white-space: nowrap; }
  `,
})
export class LadderOverview {
  private readonly live = inject(LiveService);
  /** Re-renders running times every few seconds. */
  private readonly tick = signal(0);

  protected readonly open = computed(() => (this.live.ladder()?.ladders ?? []).filter((l) => l.open));
  private readonly matches = computed(() => this.live.ladder()?.matches ?? []);

  constructor() {
    const t = setInterval(() => this.tick.update((n) => n + 1), 5000);
    inject(DestroyRef).onDestroy(() => clearInterval(t));
  }

  /** Running matches of a ladder: offers, games, results waiting for confirmation, disputes. */
  protected matchesOf(ladderId: number): LadderMatch[] {
    return this.matches()
      .filter((m) => m.ladderId === ladderId)
      .sort((a, b) => a.createdAt - b.createdAt);
  }

  /** "in queue" / "playing" next to a leaderboard name. */
  protected status(l: LadderView, userId: string): string {
    if (this.matches().some((m) => m.ladderId === l.id && m.players.some((p) => p.userId === userId))) return 'playing';
    return l.queue.some((q) => q.userId === userId) ? 'in queue' : '';
  }

  protected stateLabel(m: LadderMatch): string {
    this.tick();
    const mins = Math.floor((this.live.serverNow() - m.createdAt) / 60000);
    const since = mins < 1 ? 'just now' : `${mins} min`;
    switch (m.state) {
      case 'accept':
        return 'match found, waiting to accept';
      case 'playing':
        return `playing · Bo${m.bestOf} · ${since}`;
      case 'reported':
        return 'result reported, waiting for confirmation';
      case 'disputed':
        return 'disputed: TO decides';
      default:
        return m.state;
    }
  }

  protected subtitle(l: LadderView): string {
    const parts = [l.game];
    if (l.mode === 'event' && l.eventName) parts.push(l.eventName);
    else if (l.mode === 'season_events' && l.seasonName) parts.push(l.seasonName);
    else if (l.mode === 'season') parts.push(`season ${l.season}`);
    return parts.filter(Boolean).join(' · ');
  }

  protected round(n: number) {
    return Math.round(n);
  }
}
