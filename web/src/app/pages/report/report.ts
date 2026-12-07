import { Component, computed, inject, signal } from '@angular/core';
import { LiveService } from '../../core/live.service';
import { SessionService } from '../../core/session.service';
import { OutboxItem, ReportPayload, SetData, SetState } from '../../core/models';
import { describeSlot, isByeSet } from '../../bracket/layout';
import { ReportForm } from '../../shared/report-form';

interface MySet {
  key: string;
  groupId: string;
  eventName: string;
  set: SetData;
  /** My slot index in the set. */
  me: number;
  opponent: string;
  open?: OutboxItem;
}

/**
 * Player page (phones, via QR code): log in with start.gg, see your current
 * and next set, report your result. Reports go out with your own login.
 */
@Component({
  selector: 'app-report',
  imports: [ReportForm],
  template: `
    @if (session.me(); as me) {
      @if (!me.loggedIn) {
        <section class="center">
          <h1>Join and report</h1>
          @if (me.loginConfigured) {
            <p>Log in with your start.gg account to join an event, see your matches and report results.</p>
            <button type="button" class="big" (click)="session.login('player', '/report')">Log in with start.gg</button>
            <p class="muted small">Your login stays on this device. You can also report in the start.gg app as usual.</p>
          } @else {
            <p class="muted">Login is not set up at this event. Report in the start.gg app, or tell the TO.</p>
          }
        </section>
      } @else {
        @for (e of joinable(); track e.id) {
          <article class="set join">
            <div class="status">Not registered yet</div>
            <div class="vs">{{ e.name }}</div>
            <div class="muted small">{{ e.videogame?.displayName }} · {{ e.numEntrants }} entrants</div>
            <button type="button" class="big" [disabled]="joining() === e.id" (click)="join(e.id)">
              {{ joining() === e.id ? 'Registering…' : 'Join ' + e.name }}
            </button>
          </article>
        }
        @if (joined()) {
          <p class="ok" role="status">{{ joined() }}</p>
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
            @if (m.open) {
              <p class="sync" [class.bad]="m.open.status !== 'pending'">
                {{ m.open.status === 'pending' ? 'Sending your result to start.gg…' : 'The TO is checking this result.' }}
              </p>
            } @else if (reporting() === m.key) {
              <app-report-form [set]="m.set" (report)="report(m, $event)" (cancel)="reporting.set(null)" />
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
              @if (m.open) {
                <span class="muted small">{{ m.open.status === 'pending' ? 'sending…' : 'TO checking' }}</span>
              }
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
    button.link { background: none; border: 0; padding: 0; color: var(--accent); text-decoration: underline; font-size: inherit; }
    .set { background: var(--surface); border: 1px solid var(--border); border-left: 4px solid var(--border); border-radius: 10px;
           padding: .8rem 1rem; margin-bottom: .8rem; }
    .set.called { border-left-color: var(--warn); }
    .set.called .status { color: var(--warn); }
    .set.live { border-left-color: var(--accent); }
    .set.waiting { opacity: .8; }
    .set.join { border-left-color: var(--accent); }
    .ok { color: var(--ok); }
    .status { display: flex; justify-content: space-between; font-weight: 700; text-transform: uppercase; font-size: .85rem; letter-spacing: .04em; }
    .station { color: var(--text); }
    .vs { font-size: 1.3rem; margin: .2rem 0; }
    .sync { margin: .6rem 0 0; color: var(--warn); }
    .sync.bad { color: var(--bad); }
    h2 { font-size: 1rem; margin-top: 1.5rem; }
    .done { display: flex; gap: .6rem; padding: .4rem 0; border-top: 1px solid var(--border); }
    .done.won span:first-child { color: var(--ok); }
  `,
})
export class ReportPage {
  protected readonly live = inject(LiveService);
  protected readonly session = inject(SessionService);
  protected readonly SetState = SetState;
  protected readonly reporting = signal<string | null>(null);
  protected readonly error = signal('');
  protected readonly joining = signal<string | null>(null);
  protected readonly joined = signal('');

  /** Events that have not started and that I am not in yet. */
  protected readonly joinable = computed(() => {
    const mine = new Set((this.session.me()?.entrants ?? []).map((e) => e.eventId));
    return this.live.events().filter((e) => e.state === 'CREATED' && !mine.has(e.id));
  });

  protected async join(eventId: string) {
    this.error.set('');
    this.joined.set('');
    this.joining.set(eventId);
    const err = await this.session.post('/api/join', { eventIds: [eventId] });
    this.joining.set(null);
    if (err) {
      this.error.set(err);
      return;
    }
    const name = this.live.events().find((e) => e.id === eventId)?.name ?? 'the event';
    this.joined.set(`You're in ${name}. The TO places you in the bracket before it starts.`);
    await this.session.refresh();
  }

  /** My sets, split into: playable now, waiting for an opponent, finished. */
  protected readonly mySets = computed(() => {
    const me = this.session.me();
    const mine = new Set((me?.entrants ?? []).map((e) => e.entrantId));
    const now: MySet[] = [];
    const waiting: MySet[] = [];
    const done: MySet[] = [];
    if (!mine.size) return { now, waiting, done };

    const open = new Map<string, OutboxItem>();
    for (const it of this.live.outbox()?.items ?? []) {
      const k = `${it.groupId}|${it.identifier}`;
      if (['pending', 'conflict', 'failed'].includes(it.status) && !open.has(k)) open.set(k, it);
    }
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
              open: open.get(key),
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

  protected async report(m: MySet, r: ReportPayload) {
    this.error.set('');
    const err = await this.session.act({ kind: 'report', groupId: m.groupId, identifier: m.set.identifier ?? m.set.id, report: r });
    if (err) this.error.set(err);
    else this.reporting.set(null);
  }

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
