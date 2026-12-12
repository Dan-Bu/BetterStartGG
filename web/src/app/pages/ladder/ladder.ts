import { Component, DestroyRef, computed, effect, inject, signal, untracked } from '@angular/core';
import { RouterLink } from '@angular/router';
import { LiveService } from '../../core/live.service';
import { SessionService } from '../../core/session.service';
import { LadderMatch, LadderView, ReportPayload, SetData } from '../../core/models';
import { ReportForm } from '../../shared/report-form';
import { Alert } from './alert';

/**
 * Ladder for players (phones): queue, "Match found" with sound and
 * vibration, accept within the window, play, report; the opponent confirms.
 */
@Component({
  selector: 'app-ladder',
  imports: [RouterLink, ReportForm],
  template: `
    @if (session.me(); as me) {
      @if (!me.loggedIn) {
        <section class="empty-card">
          <span class="icon"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M7 4h10v5a5 5 0 0 1-10 0zM7 6H4.5a3 3 0 0 0 3 4.5M17 6h2.5a3 3 0 0 1-3 4.5M12 14v3.5M8 21h8M9.5 17.5h5V21h-5z" /></svg></span>
          <h1>Ladder</h1>
          @if (me.loginConfigured) {
            <p>Queue up, get matched against someone your level, play, climb.</p>
            <button type="button" class="big" (click)="session.login('player', '/ladder')">Log in with start.gg</button>
            <p class="muted small">If start.gg shows an error after you sign in there, come back here and tap this again: the second try works.</p>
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
                @if (reporting() === m.id) {
                  <app-report-form [set]="matchSet()!" [allowDq]="false" [fullScore]="true" (report)="sendReport(m, $event)" (cancel)="reporting.set(null)" />
                } @else {
                  <button type="button" class="big" (click)="reporting.set(m.id)">Report result</button>
                }
              }
              @case ('reported') {
                @if (m.reportedBy === myId()) {
                  <div class="status">Result sent</div>
                  <div class="vs">{{ resultText(m) }} vs {{ opp(m).tag }}</div>
                  <p class="muted">
                    Waiting for {{ opp(m).tag }} to confirm. It counts automatically in {{ clock(left(m.confirmBy)) }}.
                  </p>
                  @if (reporting() === m.id) {
                    <app-report-form [set]="matchSet()!" [allowDq]="false" [fullScore]="true" (report)="sendReport(m, $event)" (cancel)="reporting.set(null)" />
                  } @else {
                    <div class="row">
                      <button type="button" class="big" [disabled]="busy()" (click)="queue(m.ladderId)">Queue again</button>
                      <button type="button" class="big ghost" (click)="reporting.set(m.id)">Change</button>
                    </div>
                  }
                } @else {
                  <div class="status">Confirm the result</div>
                  <p class="claim">{{ opp(m).tag }} reported <strong>{{ describe(m) }}</strong>. Is that right?</p>
                  <p class="muted small">Counts automatically in {{ clock(left(m.confirmBy)) }}.</p>
                  <div class="row">
                    <button type="button" class="big" [disabled]="busy()" (click)="confirm(m, true)">Yes, confirm</button>
                    <button type="button" class="big ghost" [disabled]="busy()" (click)="confirm(m, false)">No</button>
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
          <header class="player-head">
            <span class="avatar" aria-hidden="true">{{ initial(me.name) }}</span>
            <div class="who">
              <div class="name">{{ me.name }}</div>
              <div class="sub">Ladder · {{ openLadders().length }} open</div>
            </div>
          </header>
          @for (l of openLadders(); track l.id) {
            @let s = myStanding(l);
            <article class="card">
              <div class="head">
                <div>
                  <div class="title">{{ l.name }}</div>
                  <div class="muted small">{{ l.game || 'Any game' }} · best of {{ l.bestOf }}</div>
                </div>
                <span class="queue" [class.on]="l.queue.length">
                  <span class="live-dot"></span>{{ l.queue.length }} in queue
                </span>
              </div>
              <div class="stats">
                <div class="stat"><span class="v">{{ s?.rating ?? 1500 }}</span><span class="l">Rating</span></div>
                <div class="stat"><span class="v">{{ s?.place ? '#' + s!.place : '–' }}</span><span class="l">Rank</span></div>
                <div class="stat"><span class="v">{{ s ? s.wins + '–' + s.losses : '0–0' }}</span><span class="l">W–L</span></div>
              </div>
              <button type="button" class="big" [disabled]="busy()" (click)="queue(l.id)">Find a match</button>
            </article>
          } @empty {
            <p class="muted center idle">No ladder is open right now.</p>
          }
        }

        @if (mine().length) {
          <h2 class="list-label">Your matches</h2>
          <div class="history">
            @for (m of mine(); track m.id) {
              <div [class.void]="m.state !== 'done'">
                <span class="wl" [class.w]="won(m)" [class.l]="lost(m)">{{ won(m) ? 'W' : lost(m) ? 'L' : '–' }}</span>
                <span class="what">
                  vs {{ opp(m).tag }}
                  @if (m.state !== 'done') {
                    <span class="muted small">· {{ m.state === 'voided' ? 'undone' : 'not played' }}</span>
                  }
                </span>
                @if (m.state === 'done') {
                  <span class="score">{{ myScore(m) }}</span>
                  <span class="delta" [class.up]="won(m)">{{ won(m) ? '+' : '−' }}{{ m.delta }}</span>
                }
              </div>
            }
          </div>
        }
      }
    }

    @for (l of ladders(); track l.id) {
      @if (l.standings.length || l.seasonPoints?.length) {
        <h2 class="list-label">{{ l.name }} <span class="sub">{{ subtitle(l) }}</span></h2>
        <div class="board">
          @if (l.mode === 'season_events' && l.seasonPoints?.length) {
            <h3>Season</h3>
            <table class="ranking">
              <tr><th>#</th><th>Player</th><th class="num">Points</th><th class="num">Events</th></tr>
              @for (p of l.seasonPoints!.slice(0, 20); track p.userId) {
                <tr [class.me]="p.userId === myId()">
                  <td><span class="rank" [class]="'r' + p.place">{{ p.place }}</span></td>
                  <td class="tag">{{ p.tag }}</td><td class="num">{{ p.points }}</td><td class="num">{{ p.events }}</td>
                </tr>
              }
            </table>
            <h3>This event</h3>
          }
          @if (!l.standings.length) {
            <p class="muted small nobody">Nobody has played this event yet.</p>
          } @else {
          <table class="ranking">
            <tr><th>#</th><th>Player</th><th class="num">Rating</th><th class="num">W–L</th></tr>
            @for (s of l.standings; track s.userId) {
              <tr [class.me]="s.userId === myId()" [class.fresh]="!s.place">
                <td><span class="rank" [class]="s.place ? 'r' + s.place : 'none'">{{ s.place || '–' }}</span></td>
                <td class="tag">{{ s.tag }}</td><td class="num">{{ s.rating }}</td><td class="num">{{ s.wins }}–{{ s.losses }}</td>
              </tr>
            }
          </table>
          }
        </div>
      }
    }

    <p class="foot">
      <a routerLink="/ladders">All ladders: matches and leaderboards</a>
      @if (session.isTO()) {
        · <a routerLink="/ladder/manage">Manage ladders</a>
      }
    </p>

  `,
  styles: `
    :host { display: block; max-width: 30rem; margin: 0 auto; }
    .center { text-align: center; }
    .idle { padding: 1.5rem 1rem; border: 1px dashed var(--border-strong); border-radius: var(--radius); }
    .big { width: 100%; min-height: 3rem; padding: .8rem; font-size: 1.05rem; margin-top: .6rem; }
    .row { display: flex; gap: .6rem; }
    .claim { margin: .6rem 0 .2rem; }
    .card { background: var(--surface); border: 1px solid var(--border); border-radius: var(--radius-lg);
            padding: 1rem 1.1rem; margin-bottom: .9rem; box-shadow: var(--shadow); }
    /* Purple only while the ladder needs you: searching, playing. */
    .card.match, .card.searching { border-left: 3px solid var(--accent);
            background-image: linear-gradient(90deg, rgb(123 107 255 / .1), transparent 60%); }
    .head { display: flex; align-items: flex-start; justify-content: space-between; gap: .75rem; }
    .title { font-size: 1.2rem; font-weight: 700; letter-spacing: -.01em; }
    .queue { display: inline-flex; align-items: center; gap: .35rem; font-size: .78rem; color: var(--muted); white-space: nowrap;
             padding: .2rem .55rem; border: 1px solid var(--border); border-radius: 999px; }
    .queue.on { color: var(--accent-hover); border-color: rgb(123 107 255 / .4); }
    .live-dot { width: .45rem; height: .45rem; border-radius: 50%; background: var(--faint); }
    .queue.on .live-dot { background: var(--accent); animation: blink 1s ease-in-out infinite alternate; }
    @keyframes blink { to { opacity: .3; } }
    .card.accept { border-left-color: var(--warn); animation: pulse 1s ease-in-out infinite alternate;
                   background-image: linear-gradient(90deg, rgb(255 181 71 / .1), transparent 60%); }
    .card.reported, .card.disputed { border-left-color: var(--warn); background-image: none; }
    @keyframes pulse { from { box-shadow: 0 0 0 0 transparent; } to { box-shadow: 0 0 1.4rem 0 rgb(255 181 71 / .4); } }
    .status { font-weight: 700; text-transform: uppercase; font-size: .75rem; letter-spacing: .08em; color: var(--accent-hover); }
    .accept .status { color: var(--warn); font-size: 1.05rem; }
    .vs { font-size: 1.3rem; font-weight: 650; letter-spacing: -.01em; margin: .3rem 0; }
    .countdown { font-size: 3rem; font-weight: 800; text-align: center; font-variant-numeric: tabular-nums; letter-spacing: -.03em; }
    .countdown.low { color: var(--bad); }
    .searching { text-align: center; }
    .spinner { width: 2.5rem; height: 2.5rem; margin: .8rem auto; border-radius: 50%; border: 3px solid var(--border);
               border-top-color: var(--accent); animation: spin .9s linear infinite; }
    @keyframes spin { to { transform: rotate(360deg); } }
    .list-label .sub { text-transform: none; letter-spacing: 0; font-weight: 500; color: var(--faint); }
    .board { background: var(--surface); border: 1px solid var(--border); border-radius: var(--radius); padding: .35rem .5rem; }
    .board h3 { font-size: .7rem; font-weight: 700; text-transform: uppercase; letter-spacing: .08em; color: var(--faint); margin: .7rem .5rem .2rem; }
    .history .void { opacity: .6; }
    .nobody { margin: .2rem .5rem .6rem; }
    .delta { font-size: .8rem; font-weight: 700; color: var(--bad); font-variant-numeric: tabular-nums; min-width: 2.2rem; text-align: right; }
    .delta.up { color: var(--ok); }
    .foot { margin-top: 1.5rem; font-size: .9rem; text-align: center; }
  `,
})
export class LadderPage {
  protected readonly live = inject(LiveService);
  protected readonly session = inject(SessionService);
  protected readonly error = signal('');
  protected readonly busy = signal(false);
  /** Match whose report form is open. */
  protected readonly reporting = signal<number | null>(null);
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
    let lastStep = '';
    effect(() => {
      const m = this.myMatch();
      if (m?.state === 'accept' && m.id !== lastOffer) {
        lastOffer = m.id;
        if (!m.accepted[this.me_(m)]) untracked(() => this.alert.ring());
      }
      if (m?.state !== 'accept') this.alert.stopTitle();
      // A new match or a new step closes the report form.
      const step = m ? `${m.id}:${m.state}:${m.reportedBy ?? ''}` : '';
      if (step !== lastStep) {
        lastStep = step;
        untracked(() => this.reporting.set(null));
      }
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

  protected initial(name?: string) {
    return (name ?? '?').trim().charAt(0) || '?';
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

  /** My match as a set for the report form: me first, then my opponent. */
  protected readonly matchSet = computed<SetData | null>(() => {
    const m = this.myMatch();
    if (!m) return null;
    const i = this.me_(m);
    const slot = (id: string, name: string) => ({
      slotIndex: null, prereqType: null, prereqId: null, prereqPlacement: null, seed: null, standing: null,
      entrant: { id, name },
    });
    return {
      id: String(m.id), identifier: null, round: null, fullRoundText: null, state: null, winnerId: null,
      displayScore: null, startedAt: null, completedAt: null, updatedAt: null, wPlacement: null, lPlacement: null,
      totalGames: null, bestOf: m.bestOf, station: null,
      slots: [slot('me', m.players[i].tag), slot('opp', m.players[1 - i].tag)],
    };
  });

  protected sendReport(m: LadderMatch, r: ReportPayload) {
    if (!r.scores) return;
    this.reporting.set(null);
    return this.report(m, r.scores['me'], r.scores['opp']);
  }

  /** "Wolf wins 3–1", from the reported score. */
  protected describe(m: LadderMatch) {
    const w = m.score[0] > m.score[1] ? 0 : 1;
    return `${m.players[w].tag} wins ${m.score[w]}–${m.score[1 - w]}`;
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
