import { Component, DestroyRef, computed, effect, inject, signal, untracked } from '@angular/core';
import { NgTemplateOutlet } from '@angular/common';
import { RouterLink } from '@angular/router';
import { LiveService } from '../../core/live.service';
import { SessionService } from '../../core/session.service';
import { LadderMatch, LadderView } from '../../core/models';
import { Alert, scoreOptions } from './alert';

/**
 * Ladder for players (phones): queue, "Match found" with sound and
 * vibration, accept within the window, play, report; the opponent confirms.
 */
@Component({
  selector: 'app-ladder',
  imports: [RouterLink, NgTemplateOutlet],
  template: `
    @if (session.me(); as me) {
      @if (!me.loggedIn) {
        <section class="center">
          <h1>Ladder</h1>
          @if (me.loginConfigured) {
            <p>Log in with your start.gg account to queue for ladder matches.</p>
            <button type="button" class="big" (click)="session.login('player', '/ladder')">Log in with start.gg</button>
          } @else {
            <p class="muted">Login is not set up at this event. Ask the TO.</p>
          }
        </section>
      } @else {
        @if (error()) {
          <p class="error" role="alert">{{ error() }}</p>
        }

        @if (myMatch(); as m) {
          <article class="card match" [class]="m.state">
            @switch (m.state) {
              @case ('accept') {
                <div class="status">Match found</div>
                <div class="vs">vs <strong>{{ opp(m).tag }}</strong>&nbsp;<span class="muted">({{ round(opp(m).rating) }})</span></div>
                <div class="muted small">{{ ladderName(m) }} · best of {{ m.bestOf }}</div>
                <div class="countdown" [class.low]="left(m.acceptBy) <= 10">{{ left(m.acceptBy) }}</div>
                @if (m.accepted[me_(m)]) {
                  <p>Accepted. Waiting for {{ opp(m).tag }}…</p>
                } @else {
                  <div class="row">
                    <button type="button" class="big" [disabled]="busy()" (click)="accept(m, true)">Accept</button>
                    <button type="button" class="big ghost" [disabled]="busy()" (click)="accept(m, false)">Decline</button>
                  </div>
                }
              }
              @case ('playing') {
                <div class="status">Playing</div>
                <div class="vs">vs <strong>{{ opp(m).tag }}</strong></div>
                <div class="muted small">{{ ladderName(m) }} · best of {{ m.bestOf }} · find a free setup</div>
                <ng-container *ngTemplateOutlet="reportForm; context: { m: m }" />
              }
              @case ('reported') {
                @if (m.reportedBy === myId()) {
                  <div class="status">Result sent</div>
                  <div class="vs">{{ resultText(m) }} vs {{ opp(m).tag }}</div>
                  <p class="muted">
                    Waiting for {{ opp(m).tag }} to confirm. It counts automatically in {{ clock(left(m.confirmBy)) }}.
                  </p>
                  <button type="button" class="big" [disabled]="busy()" (click)="queue(m.ladderId)">Queue again</button>
                  <details>
                    <summary class="muted small">Wrong score?</summary>
                    <ng-container *ngTemplateOutlet="reportForm; context: { m: m }" />
                  </details>
                } @else {
                  <div class="status">Confirm the result</div>
                  <div class="vs">{{ opp(m).tag }} says: {{ resultText(m) }}</div>
                  <p class="muted small">Counts automatically in {{ clock(left(m.confirmBy)) }}.</p>
                  <div class="row">
                    <button type="button" class="big" [disabled]="busy()" (click)="confirm(m, true)">Correct</button>
                    <button type="button" class="big ghost" [disabled]="busy()" (click)="confirm(m, false)">Wrong</button>
                  </div>
                }
              }
              @case ('disputed') {
                <div class="status">Result disputed</div>
                <div class="vs">vs {{ opp(m).tag }}</div>
                <p class="muted">The TO decides this one. You can queue again meanwhile.</p>
                <button type="button" class="big" [disabled]="busy()" (click)="queue(m.ladderId)">Queue again</button>
              }
            }
          </article>
        } @else if (myQueue(); as q) {
          <article class="card searching">
            <div class="status">Searching</div>
            <div class="vs">{{ q.ladder.name }}</div>
            <div class="spinner" aria-hidden="true"></div>
            <p>
              {{ clock(waited(q.since)) }} ·
              {{ q.ladder.queue.length }} {{ q.ladder.queue.length === 1 ? 'player' : 'players' }} in the queue
            </p>
            <p class="muted small">Keep this page open. Your phone rings when a match is found.</p>
            <button type="button" class="big ghost" [disabled]="busy()" (click)="leave()">Leave queue</button>
          </article>
        }

        @if (!myMatch() && !myQueue()) {
          <h1>Ladder</h1>
          @for (l of openLadders(); track l.id) {
            <article class="card">
              <div class="vs">{{ l.name }}</div>
              <div class="muted small">
                {{ l.game || 'Any game' }} · best of {{ l.bestOf }} · {{ l.queue.length }} in queue
                @if (myStanding(l); as s) {
                  · you: {{ s.place ? '#' + s.place : 'unranked' }} ({{ s.rating }})
                }
              </div>
              <button type="button" class="big" [disabled]="busy()" (click)="queue(l.id)">Queue</button>
            </article>
          } @empty {
            <p class="muted">No ladder is open right now.</p>
          }
        }

        @if (mine().length) {
          <h2>Your matches</h2>
          @for (m of mine(); track m.id) {
            <div class="line" [class.won]="won(m)" [class.lost]="lost(m)">
              <span>{{ m.state === 'cancelled' ? 'Not played' : m.state === 'voided' ? 'Undone' : won(m) ? 'Won' : 'Lost' }} vs {{ opp(m).tag }}</span>
              @if (m.state === 'done') {
                <span class="muted">{{ myScore(m) }} · {{ won(m) ? '+' : '−' }}{{ m.delta }}</span>
              } @else if (m.note) {
                <span class="muted small">{{ m.note }}</span>
              }
            </div>
          }
        }
      }
    }

    @for (l of ladders(); track l.id) {
      @if (l.standings.length || l.seasonPoints?.length) {
        <h2>{{ l.name }} <span class="muted small">{{ subtitle(l) }}</span></h2>
        @if (l.mode === 'season_events' && l.seasonPoints?.length) {
          <table>
            <tr><th>#</th><th>Player</th><th>Points</th><th>Events</th></tr>
            @for (p of l.seasonPoints!.slice(0, 20); track p.userId) {
              <tr [class.me]="p.userId === myId()"><td>{{ p.place }}</td><td>{{ p.tag }}</td><td>{{ p.points }}</td><td>{{ p.events }}</td></tr>
            }
          </table>
          <h3 class="muted small">This event</h3>
        }
        <table>
          <tr><th>#</th><th>Player</th><th>Rating</th><th>W–L</th></tr>
          @for (s of l.standings; track s.userId) {
            <tr [class.me]="s.userId === myId()"><td>{{ s.place || '–' }}</td><td>{{ s.tag }}</td><td>{{ s.rating }}</td><td>{{ s.wins }}–{{ s.losses }}</td></tr>
          }
        </table>
      }
    }

    <p>
      <a routerLink="/ladders">All ladders: matches and leaderboards</a>
      @if (session.isTO()) {
        · <a routerLink="/ladder/manage">Manage ladders</a>
      }
    </p>

    <ng-template #reportForm let-m="m">
      <p class="small">Your score:</p>
      <div class="scores">
        @for (o of options(m); track o.label) {
          <button type="button" [class.win]="o.mine > o.theirs" [class.sel]="picked() === o.label" (click)="picked.set(o.label)">
            {{ o.label }}
          </button>
        }
      </div>
      @if (pickedOption(m); as o) {
        <button type="button" class="big" [disabled]="busy()" (click)="report(m, o.mine, o.theirs)">
          Send: I {{ o.mine > o.theirs ? 'won' : 'lost' }} {{ o.label }}
        </button>
      }
    </ng-template>
  `,
  styles: `
    :host { display: block; max-width: 30rem; margin: 0 auto; }
    .center { text-align: center; margin-top: 2rem; }
    .small { font-size: .85rem; }
    .big { width: 100%; padding: .8rem; font-size: 1.05rem; margin-top: .6rem; }
    .ghost { background: transparent; border: 1px solid var(--border); color: var(--text); }
    .row { display: flex; gap: .6rem; }
    .card { background: var(--surface); border: 1px solid var(--border); border-left: 4px solid var(--accent);
            border-radius: 10px; padding: .9rem 1rem; margin-bottom: .9rem; }
    .card.accept { border-left-color: var(--warn); animation: pulse 1s ease-in-out infinite alternate; }
    .card.reported, .card.disputed { border-left-color: var(--warn); }
    @keyframes pulse { from { box-shadow: 0 0 0 0 transparent; } to { box-shadow: 0 0 1.2rem 0 color-mix(in srgb, var(--warn) 45%, transparent); } }
    .status { font-weight: 700; text-transform: uppercase; font-size: .85rem; letter-spacing: .04em; color: var(--accent); }
    .accept .status { color: var(--warn); font-size: 1.1rem; }
    .vs { font-size: 1.3rem; margin: .2rem 0; }
    .countdown { font-size: 3rem; font-weight: 800; text-align: center; font-variant-numeric: tabular-nums; }
    .countdown.low { color: var(--bad); }
    .searching { text-align: center; }
    .spinner { width: 2.5rem; height: 2.5rem; margin: .8rem auto; border-radius: 50%; border: 4px solid var(--border);
               border-top-color: var(--accent); animation: spin 1s linear infinite; }
    @keyframes spin { to { transform: rotate(360deg); } }
    .scores { display: grid; grid-template-columns: repeat(auto-fill, minmax(4.5rem, 1fr)); gap: .4rem; }
    .scores button { background: var(--bg); border: 1px solid var(--border); color: var(--text); padding: .6rem 0; }
    .scores button.win { border-color: color-mix(in srgb, var(--ok) 50%, var(--border)); }
    .scores button.sel { background: var(--accent); border-color: var(--accent); color: #fff; }
    details { margin-top: .6rem; }
    h2 { font-size: 1.05rem; margin-top: 1.5rem; }
    h3 { font-weight: normal; margin: .8rem 0 .2rem; }
    .line { display: flex; justify-content: space-between; gap: .6rem; padding: .35rem 0; border-top: 1px solid var(--border); }
    .line.won span:first-child { color: var(--ok); }
    table { width: 100%; border-collapse: collapse; font-size: .95rem; }
    th { text-align: left; color: var(--muted); font-weight: normal; font-size: .8rem; }
    td, th { padding: .25rem .3rem; border-bottom: 1px solid var(--border); }
    tr.me td { color: var(--accent); font-weight: 600; }
  `,
})
export class LadderPage {
  protected readonly live = inject(LiveService);
  protected readonly session = inject(SessionService);
  protected readonly error = signal('');
  protected readonly busy = signal(false);
  protected readonly picked = signal<string | null>(null);
  /** Ticks 4× a second for countdowns. */
  private readonly tick = signal(0);
  private readonly alert = new Alert();

  protected readonly myId = computed(() => this.session.me()?.userId ?? '');
  protected readonly ladders = computed(() => this.live.ladder()?.ladders ?? []);
  protected readonly openLadders = computed(() => this.ladders().filter((l) => l.open));

  protected readonly myMatch = computed<LadderMatch | null>(() => {
    const id = this.myId();
    if (!id) return null;
    const open = (this.live.ladder()?.matches ?? []).filter((m) => m.players.some((p) => p.userId === id));
    // The one that needs me most: an offer, then playing, then confirming.
    const rank = (m: LadderMatch) =>
      m.state === 'accept' ? 0 : m.state === 'playing' ? 1 : m.state === 'reported' && m.reportedBy !== id ? 2 : 3;
    return open.sort((a, b) => rank(a) - rank(b))[0] ?? null;
  });

  protected readonly myQueue = computed(() => {
    const id = this.myId();
    for (const l of this.ladders()) {
      const e = l.queue.find((q) => q.userId === id);
      if (e) return { ladder: l, since: e.since };
    }
    return null;
  });

  protected readonly mine = computed(() => {
    const id = this.myId();
    return (this.live.ladder()?.recent ?? []).filter((m) => m.players.some((p) => p.userId === id)).slice(0, 10);
  });

  constructor() {
    const timer = setInterval(() => this.tick.update((n) => n + 1), 250);
    // Ring when a new offer for me shows up.
    let lastOffer = 0;
    effect(() => {
      const m = this.myMatch();
      if (m?.state === 'accept' && m.id !== lastOffer) {
        lastOffer = m.id;
        if (!m.accepted[this.me_(m)]) untracked(() => this.alert.ring());
      }
      if (m?.state !== 'accept') this.alert.stopTitle();
      if (m?.state === 'playing' || !m) this.picked.set(null);
    });
    // Keep the screen on while waiting, so the phone does not sleep through a match.
    effect(() => {
      const waiting = !!this.myQueue() || this.myMatch()?.state === 'accept';
      void this.alert.keepAwake(waiting);
    });
    inject(DestroyRef).onDestroy(() => {
      clearInterval(timer);
      void this.alert.keepAwake(false);
      this.alert.stopTitle();
    });
  }

  protected me_(m: LadderMatch) {
    return m.players[0].userId === this.myId() ? 0 : 1;
  }

  protected opp(m: LadderMatch) {
    return m.players[1 - this.me_(m)];
  }

  protected ladderName(m: LadderMatch) {
    return this.ladders().find((l) => l.id === m.ladderId)?.name ?? 'Ladder';
  }

  protected myStanding(l: LadderView) {
    return l.standings.find((s) => s.userId === this.myId()) ?? null;
  }

  protected subtitle(l: LadderView) {
    if (l.mode === 'event') return l.eventName ? `· ${l.eventName}` : '';
    if (l.mode === 'season_events') return l.seasonName ? `· ${l.seasonName}` : '';
    return `· season ${l.season}`;
  }

  protected round(n: number) {
    return Math.round(n);
  }

  /** Seconds until a server timestamp. */
  protected left(at?: number) {
    this.tick();
    return at ? Math.max(0, Math.ceil((at - this.live.serverNow()) / 1000)) : 0;
  }

  protected waited(since: number) {
    this.tick();
    return Math.max(0, Math.floor((this.live.serverNow() - since) / 1000));
  }

  protected clock(sec: number) {
    return `${Math.floor(sec / 60)}:${String(sec % 60).padStart(2, '0')}`;
  }

  protected options(m: LadderMatch) {
    return scoreOptions(m.bestOf);
  }

  protected pickedOption(m: LadderMatch) {
    return this.options(m).find((o) => o.label === this.picked()) ?? null;
  }

  protected resultText(m: LadderMatch) {
    const i = this.me_(m);
    const mine = m.score[i];
    const theirs = m.score[1 - i];
    return `${mine > theirs ? 'you won' : 'you lost'} ${mine}–${theirs}`;
  }

  protected won(m: LadderMatch) {
    return m.state === 'done' && m.winner === this.me_(m);
  }

  protected lost(m: LadderMatch) {
    return m.state === 'done' && m.winner !== this.me_(m);
  }

  protected myScore(m: LadderMatch) {
    const i = this.me_(m);
    return `${m.score[i]}–${m.score[1 - i]}`;
  }

  private async run(f: () => Promise<string>) {
    this.error.set('');
    this.busy.set(true);
    const err = await f();
    this.busy.set(false);
    if (err) this.error.set(err);
    return !err;
  }

  protected queue(ladderId: number) {
    this.alert.unlock(); // a tap: browsers allow sound from now on
    return this.run(() => this.session.post(`/api/ladder/${ladderId}/queue`, {}));
  }

  protected leave() {
    return this.run(() => this.session.send('DELETE', '/api/ladder/queue'));
  }

  protected accept(m: LadderMatch, accept: boolean) {
    this.alert.stopTitle();
    return this.run(() => this.session.post(`/api/ladder/matches/${m.id}/accept`, { accept }));
  }

  protected report(m: LadderMatch, mine: number, theirs: number) {
    return this.run(() => this.session.post(`/api/ladder/matches/${m.id}/report`, { mine, theirs }));
  }

  protected confirm(m: LadderMatch, ok: boolean) {
    return this.run(() => this.session.post(`/api/ladder/matches/${m.id}/confirm`, { ok }));
  }
}
