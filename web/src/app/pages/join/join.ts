import { Component, DestroyRef, computed, inject, signal } from '@angular/core';
import { LiveService } from '../../core/live.service';
import { SessionService } from '../../core/session.service';
import { ReportPayload, SetClaim, SetData, SetState } from '../../core/models';
import { ReportForm } from '../../shared/report-form';
import { describeClaim } from '../../shared/claims';
import { describeSlot, isByeSet } from '../../bracket/layout';

interface MySet {
  key: string;
  groupId: string;
  eventName: string;
  set: SetData;
  /** My slot index in the set. */
  me: number;
  opponent: string;
}

/**
 * Player page: log in with start.gg (registering happens on start.gg's own page),
 * see your current and next set and report it. A report goes to start.gg
 * once the opponent (or a TO) confirms it.
 */
@Component({
  selector: 'app-join',
  imports: [ReportForm],
  template: `
    @if (session.me(); as me) {
      @if (!me.loggedIn) {
        <section class="center">
          <h1>My matches</h1>
          @if (me.loginConfigured) {
            <p>Log in with your start.gg account to see your matches and report results.</p>
            <button type="button" class="big" (click)="session.login('player', '/join')">Log in with start.gg</button>
            <p class="muted small">Your login stays on this device.</p>
          } @else {
            <p class="muted">Login is not set up at this event. Register on start.gg, or tell the TO.</p>
          }
          @if (registerUrl(); as url) {
            <p class="muted small">Not signed up yet? <a [href]="url" target="_blank" rel="noopener">Register on start.gg</a></p>
          }
        </section>
      } @else {
        @if (joinable().length && registerUrl(); as url) {
          <article class="set join">
            <div class="status">Not registered yet</div>
            <div class="vs">{{ joinableNames() }}</div>
            <a class="big button" [href]="url" target="_blank" rel="noopener">Register here!</a>
            <p class="muted small">
              Registration happens on start.gg. Come back here afterwards: you show up within a minute.
              <button type="button" class="link" (click)="session.refresh()">Check now</button>
            </p>
          </article>
        }
        @if (!me.entrants.length && !joinable().length) {
          <p>
            You are not registered in this event's brackets with this start.gg account.
            If you just registered, wait a minute and
            <button type="button" class="link" (click)="session.refresh()">check again</button>.
          </p>
        }

        @if (error()) {
          <p class="error" role="alert">{{ error() }}</p>
        }

        @for (m of mySets().now; track m.key) {
          <article class="set now" [class.called]="m.set.state === SetState.Called" [class.live]="m.set.state === SetState.InProgress">
            <div class="status">
              @switch (m.set.state) {
                @case (SetState.Called) { Your match is called }
                @case (SetState.InProgress) { Playing }
                @default { Up next }
              }
              @if (m.set.station?.number) {
                <span class="station">Station {{ m.set.station?.number }}</span>
              }
            </div>
            <div class="vs">vs <strong>{{ m.opponent }}</strong></div>
            <div class="muted small">{{ m.eventName }} · {{ m.set.fullRoundText }}</div>
            @let c = claimOf(m);
            @if (reporting() === m.key) {
              <app-report-form [set]="m.set" [allowDq]="false" (report)="report(m, $event)" (cancel)="reporting.set(null)" />
            } @else if (c?.state === 'disputed') {
              <p class="claim bad">{{ c!.tag }} reported {{ describe(c!, m) }}; {{ c!.disputedBy }} disagrees. The TO decides.</p>
            } @else if (c && mine(c, m)) {
              <p class="claim">You reported {{ describe(c, m) }}. Waiting for {{ m.opponent }} to confirm.</p>
              <button type="button" class="ghost" (click)="reporting.set(m.key)">Change</button>
            } @else if (c) {
              <p class="claim">{{ c.tag }} reported <strong>{{ describe(c, m) }}</strong>. Is that right?</p>
              <div class="row">
                <button type="button" class="big" [disabled]="busy()" (click)="confirm(m, true)">Yes, confirm</button>
                <button type="button" class="big ghost" [disabled]="busy()" (click)="confirm(m, false)">No</button>
              </div>
            } @else {
              <button type="button" class="big" (click)="reporting.set(m.key)">Report result</button>
            }
          </article>
        }

        @for (m of mySets().waiting; track m.key) {
          <article class="set waiting">
            <div class="status">Next</div>
            <div class="vs">vs <span class="muted">{{ m.opponent }}</span></div>
            <div class="muted small">{{ m.eventName }} · {{ m.set.fullRoundText }}</div>
          </article>
        }

        @if (me.entrants.length && !mySets().now.length && !mySets().waiting.length) {
          <p class="muted center">No open matches. {{ mySets().done.length ? 'Thanks for playing!' : 'Brackets have not started yet.' }}</p>
        }

        @if (mySets().done.length) {
          <h2>Results</h2>
          @for (m of mySets().done; track m.key) {
            <div class="done" [class.won]="won(m)">
              <span>{{ won(m) ? 'Won' : 'Lost' }} vs {{ m.opponent }}</span>
              <span class="muted">{{ score(m) }}</span>
            </div>
          }
        }
      }
    }
  `,
  styles: `
    :host { display: block; max-width: 30rem; margin: 0 auto; }
    .center { text-align: center; }
    section.center { margin-top: 2rem; }
    .small { font-size: .85rem; }
    .big { width: 100%; padding: .8rem; font-size: 1.05rem; margin-top: .6rem; }
    a.big { display: block; box-sizing: border-box; text-align: center; font-weight: 600; }
    button.link { background: none; border: 0; padding: 0; color: var(--accent); text-decoration: underline; font-size: inherit; }
    .set { background: var(--surface); border: 1px solid var(--border); border-left: 4px solid var(--border); border-radius: 10px;
           padding: .8rem 1rem; margin-bottom: .8rem; }
    .set.called { border-left-color: var(--warn); }
    .set.called .status { color: var(--warn); }
    .set.live { border-left-color: var(--accent); }
    .set.waiting { opacity: .8; }
    .set.join { border-left-color: var(--accent); }
    .ok { color: var(--ok); }
    .claim { margin: .6rem 0 .2rem; }
    .claim.bad { color: var(--warn); }
    .row { display: flex; gap: .6rem; }
    .ghost { background: transparent; border: 1px solid var(--border); color: var(--text); }
    .status { display: flex; justify-content: space-between; font-weight: 700; text-transform: uppercase; font-size: .85rem; letter-spacing: .04em; }
    .station { color: var(--text); }
    .vs { font-size: 1.3rem; margin: .2rem 0; }
    h2 { font-size: 1rem; margin-top: 1.5rem; }
    .done { display: flex; gap: .6rem; padding: .4rem 0; border-top: 1px solid var(--border); }
    .done.won span:first-child { color: var(--ok); }
  `,
})
export class JoinPage {
  protected readonly live = inject(LiveService);
  protected readonly session = inject(SessionService);
  protected readonly SetState = SetState;
  protected readonly error = signal('');
  protected readonly reporting = signal<string | null>(null);
  protected readonly busy = signal(false);

  protected claimOf(m: MySet): SetClaim | undefined {
    return this.live.claimFor(m.groupId, m.set.identifier ?? String(m.set.id));
  }

  /** The claim is my own report. */
  protected mine(c: SetClaim, m: MySet) {
    return String(m.set.slots?.[m.me]?.entrant?.id) === c.entrantId;
  }

  protected describe(c: SetClaim, m: MySet) {
    return describeClaim(c, m.set);
  }

  protected async report(m: MySet, r: ReportPayload) {
    this.error.set('');
    const res = await this.session.request<{ result: string }>('POST', '/api/claims', {
      groupId: m.groupId,
      identifier: m.set.identifier ?? String(m.set.id),
      report: { winnerId: r.winnerId, scores: r.scores },
    });
    if (res.error) {
      this.error.set(res.error);
      return;
    }
    this.reporting.set(null);
    if (res.data?.result === 'disputed') this.error.set(`${m.opponent} reported a different result. The TO decides.`);
  }

  protected async confirm(m: MySet, ok: boolean) {
    this.error.set('');
    this.busy.set(true);
    const err = await this.session.post('/api/claims/confirm', {
      groupId: m.groupId,
      identifier: m.set.identifier ?? String(m.set.id),
      ok,
    });
    this.busy.set(false);
    if (err) this.error.set(err);
  }

  /** Events that have not started and that I am not in yet. */
  protected readonly joinable = computed(() => {
    const mine = new Set((this.session.me()?.entrants ?? []).map((e) => e.eventId));
    return this.live.events().filter((e) => e.state === 'CREATED' && !mine.has(e.id));
  });
  protected readonly joinableNames = computed(() => this.joinable().map((e) => e.name).join(' · '));

  /** start.gg's sign-up page of this tournament. */
  protected readonly registerUrl = computed(() => {
    const slug = this.live.snapshot()?.overview?.slug;
    return slug ? `https://www.start.gg/${slug}/register` : null;
  });

  constructor() {
    // Back from registering on start.gg: look again whether we're in now.
    const back = () => {
      if (document.visibilityState === 'visible' && this.joinable().length) void this.session.refresh();
    };
    document.addEventListener('visibilitychange', back);
    const timer = setInterval(back, 30_000);
    inject(DestroyRef).onDestroy(() => {
      document.removeEventListener('visibilitychange', back);
      clearInterval(timer);
    });
  }

  /** My sets, split into: playable now, waiting for an opponent, finished. */
  protected readonly mySets = computed(() => {
    const me = this.session.me();
    const mine = new Set((me?.entrants ?? []).map((e) => e.entrantId));
    const now: MySet[] = [];
    const waiting: MySet[] = [];
    const done: MySet[] = [];
    if (!mine.size) return { now, waiting, done };

    const myEvents = new Set((me?.entrants ?? []).map((e) => e.eventId));
    for (const e of this.live.events()) {
      if (!myEvents.has(e.id)) continue;
      for (const ph of e.phases ?? []) {
        for (const g of ph.phaseGroups?.nodes ?? []) {
          const sets = this.live.setsOf(g.id);
          const byId = new Map(sets.map((s) => [String(s.id), s]));
          for (const s of sets) {
            if (isByeSet(s)) continue;
            const slots = s.slots ?? [];
            const idx = slots.findIndex((sl) => sl.entrant && mine.has(String(sl.entrant.id)));
            if (idx < 0) continue;
            const other = slots[1 - idx];
            const key = `${g.id}|${s.identifier ?? s.id}`;
            const m: MySet = {
              key,
              groupId: g.id,
              eventName: e.name ?? '',
              set: s,
              me: idx,
              opponent: other?.entrant?.name ?? (other ? describeSlot(other, byId) : '?'),
            };
            if (s.state === SetState.Completed) done.push(m);
            else if (other?.entrant) now.push(m);
            else waiting.push(m);
          }
        }
      }
    }
    const rank = (s: SetData) => (s.state === SetState.InProgress ? 0 : s.state === SetState.Called ? 1 : 2);
    now.sort((a, b) => rank(a.set) - rank(b.set));
    done.sort((a, b) => (b.set.completedAt ?? 0) - (a.set.completedAt ?? 0));
    return { now, waiting, done };
  });

  protected won(m: MySet) {
    const e = m.set.slots?.[m.me]?.entrant;
    return !!e && String(m.set.winnerId) === String(e.id);
  }

  protected score(m: MySet) {
    if (m.set.displayScore === 'DQ') return 'DQ';
    const v = (i: number) => m.set.slots?.[i]?.standing?.stats?.score?.value;
    const a = v(m.me);
    const b = v(1 - m.me);
    return a != null && b != null && a >= 0 && b >= 0 ? `${a}–${b}` : '';
  }
}
