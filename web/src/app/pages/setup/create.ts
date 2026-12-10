import { Component, DestroyRef, inject, input, output, signal } from '@angular/core';
import { DatePipe } from '@angular/common';
import { FormsModule } from '@angular/forms';
import { EventInfo, Overview } from '../../core/models';
import { BuiltIn, PhaseSpec, builtIn, diffPhases, label, norm, phasesOf } from './templates';

/** What the setup page should select once an event or tournament is ready. */
export interface UseSelection {
  slug: string;
  eventIds: string[];
}

/** start.gg's create-event wizard in tournament admin (slug is `tournament/<name>`). */
const adminEventsUrl = (slug: string) => `https://www.start.gg/admin/${slug}/event-create`;
const POLL_MS = 10_000;

async function call<T>(url: string, body?: unknown): Promise<T> {
  let res: Response;
  try {
    res = await fetch(url, body === undefined ? {} : {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    });
  } catch {
    throw new Error('Cannot reach the BetterStartGG server.');
  }
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error ?? `Error ${res.status}`);
  return data as T;
}

async function copy(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    return false; // plain http on the LAN has no clipboard API
  }
}

/**
 * Adding an event: start.gg's API cannot create one, so it is created on
 * start.gg; BetterStartGG detects it and adds the phases from a template.
 */
@Component({
  selector: 'app-setup-create',
  imports: [FormsModule, DatePipe],
  template: `
    @if (overview(); as ov) {
      <section class="section-card">
        <h2>Add an event to {{ ov.name }}</h2>
        @switch (ev().step) {
          @case ('form') {
            <p class="lead">
              start.gg's API cannot create events. You create it on start.gg (name and game), then BetterStartGG adds the
              brackets from a template.
            </p>
            <form class="row" (ngSubmit)="startEvent(ov)">
              <input name="ename" [(ngModel)]="eventName" placeholder="Event name, e.g. Tekken 8 Singles" required />
              <select name="tpl" [(ngModel)]="templateKey" aria-label="Bracket template">
                <option value="double">Double elimination</option>
                <option value="single">Single elimination</option>
                <option value="pools">Pools → Top 8</option>
                @for (e of ov.events ?? []; track e.id) {
                  <option [value]="'event:' + e.id">Like {{ e.name }}</option>
                }
              </select>
              @if (templateKey === 'pools') {
                <label class="pools">Pools <input name="pools" type="number" min="2" max="64" [(ngModel)]="pools" /></label>
              }
              <button type="submit" [disabled]="!eventName.trim()">Copy name and open start.gg</button>
            </form>
            <p class="muted small">Brackets: {{ describe(template(ov)) }}</p>
          }
          @case ('waiting') {
            <p>
              {{ copied() ? 'Name copied.' : 'Name:' }} <code>{{ eventName }}</code>. Create the event on start.gg
              (<a [href]="adminUrl(ov)" target="_blank" rel="noopener">open start.gg again</a>).
            </p>
            <p class="muted">Looking for it every 10 s; start.gg can take a minute to show new events.{{ ev().checked ? ' Last check ' + (ev().checked | date: 'HH:mm:ss') + '.' : '' }}</p>
            <p><button type="button" class="ghost" (click)="resetEvent()">Cancel</button></p>
          }
          @case ('found') {
            @if (ev().event; as e) {
              <p>Found <strong>{{ e.name }}</strong> on start.gg.</p>
              @if (ev().add.length) {
                <p>Brackets to add: {{ describe(ev().add) }}</p>
              } @else {
                <p class="muted">It already has the template's brackets.</p>
              }
              @for (n of ev().notes; track n) {
                <p class="muted small">⚠ {{ n }}</p>
              }
              <p>
                <button type="button" [disabled]="busy()" (click)="useEvent(ov, e)">Use this event</button>
                <button type="button" class="ghost" (click)="resetEvent()">Cancel</button>
              </p>
            }
          }
        }
        @if (ev().error) {
          <p class="error">{{ ev().error }}</p>
        }
      </section>
    }

  `,
  styles: `
    .row {
      display: flex;
      flex-wrap: wrap;
      gap: 0.5rem;
      align-items: center;
      input:not([type='number']) {
        flex: 1;
        min-width: 14rem;
      }
      input[type='number'] {
        width: 4rem;
      }
      select {
        font: inherit;
        padding: 0.45rem;
        background: var(--bg);
        color: var(--text);
        border: 1px solid var(--border);
        border-radius: 6px;
      }
    }
    .small {
      font-size: 0.85rem;
    }
    .ok {
      color: var(--ok);
    }
    button.ghost {
      background: none;
      border: 1px solid var(--border);
      color: var(--muted);
    }
    button.alt {
      background: var(--border);
    }
  `,
})
export class SetupCreate {
  /** The tournament picked on the setup page. */
  readonly overview = input<Overview | null>(null);
  /** Select these events (and tournament) on the setup page. */
  readonly use = output<UseSelection>();

  protected readonly busy = signal(false);

  // --- Add an event ---
  protected eventName = '';
  protected templateKey = 'double';
  protected pools = 4;
  protected readonly copied = signal(false);
  protected readonly ev = signal<{
    step: 'form' | 'waiting' | 'found';
    known?: Set<string>;
    want?: PhaseSpec[];
    event?: EventInfo;
    add: PhaseSpec[];
    notes: string[];
    checked?: number;
    error?: string;
  }>({ step: 'form', add: [], notes: [] });

  private timer: ReturnType<typeof setInterval> | undefined;

  constructor() {
    inject(DestroyRef).onDestroy(() => this.stopPolling());
  }

  protected readonly label = label;

  protected adminUrl(ov: Overview) {
    return adminEventsUrl(ov.slug ?? '');
  }

  protected template(ov: Overview): PhaseSpec[] {
    if (this.templateKey.startsWith('event:')) {
      const e = (ov.events ?? []).find((x) => `event:${x.id}` === this.templateKey);
      if (e && e.phases?.length) return phasesOf(e);
    }
    return builtIn(this.templateKey as BuiltIn, this.pools);
  }

  protected describe(ps: PhaseSpec[]): string {
    return ps.map((p) => `${p.name} (${label(p.bracketType)}${p.groupCount > 1 ? `, ${p.groupCount} pools` : ''})`).join(' → ');
  }

  // ---------------------------------------------------------------- events

  protected startEvent(ov: Overview) {
    const name = this.eventName.trim();
    if (!name) return;
    window.open(adminEventsUrl(ov.slug ?? ''), '_blank', 'noopener');
    void copy(name).then((ok) => this.copied.set(ok));
    this.ev.set({
      step: 'waiting',
      known: new Set((ov.events ?? []).map((e) => e.id)),
      want: this.template(ov),
      add: [],
      notes: [],
    });
    this.poll(() => this.checkEvent(ov.slug ?? ''));
  }

  private async checkEvent(slug: string) {
    const st = this.ev();
    if (st.step !== 'waiting') return;
    try {
      const ov = await call<Overview>('/api/setup/lookup', { tournament: slug });
      const fresh = (ov.events ?? []).filter((e) => !st.known?.has(e.id));
      const want = norm(this.eventName);
      // Same name, or the only new event (the TO may have renamed it).
      const e = fresh.find((x) => norm(x.name) === want) ?? (fresh.length === 1 ? fresh[0] : undefined);
      if (this.ev().step !== 'waiting') return;
      if (!e) {
        this.ev.update((s) => ({ ...s, checked: Date.now(), error: undefined }));
        return;
      }
      this.stopPolling();
      const diff = diffPhases(st.want ?? [], e.phases);
      this.ev.set({ ...st, step: 'found', event: e, ...diff, checked: Date.now(), error: undefined });
    } catch (err) {
      this.ev.update((s) => ({ ...s, checked: Date.now(), error: (err as Error).message }));
    }
  }

  protected async useEvent(ov: Overview, e: EventInfo) {
    const st = this.ev();
    this.busy.set(true);
    try {
      if (st.add.length) await call('/api/setup/phases', { eventId: e.id, phases: st.add });
      this.use.emit({ slug: ov.slug ?? '', eventIds: [e.id] });
      this.resetEvent();
      this.eventName = '';
    } catch (err) {
      this.ev.update((s) => ({ ...s, error: (err as Error).message }));
    } finally {
      this.busy.set(false);
    }
  }

  protected resetEvent() {
    this.stopPolling();
    this.ev.set({ step: 'form', add: [], notes: [] });
  }

  // ---------------------------------------------------------------- polling

  private poll(fn: () => Promise<void>) {
    this.stopPolling();
    void fn();
    this.timer = setInterval(() => void fn(), POLL_MS);
  }

  private stopPolling() {
    clearInterval(this.timer);
    this.timer = undefined;
  }
}
