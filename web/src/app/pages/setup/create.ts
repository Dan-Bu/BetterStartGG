import { Component, DestroyRef, inject, input, output, signal } from '@angular/core';
import { DatePipe } from '@angular/common';
import { FormsModule } from '@angular/forms';
import { EventInfo, Overview } from '../../core/models';
import { BuiltIn, PhaseSpec, PresetPlan, builtIn, diffPhases, label, norm, phasesOf, planPreset } from './templates';

/** Next tournament of a series (GET /api/setup/series). */
export interface SeriesNext {
  series: string;
  name: string;
  startAt: number;
  templateSlug: string;
  templateName: string;
  count: number;
}

/** Progress of the "next in series" flow. */
interface SeriesState {
  next: SeriesNext;
  step: 'waiting' | 'found' | 'done';
  copied: boolean;
  template?: Overview;
  target?: Overview;
  plan?: PresetPlan;
  checked?: number;
  error?: string;
}

/** What the setup page should select once an event or tournament is ready. */
export interface UseSelection {
  slug: string;
  eventIds: string[];
}

const CREATE_URL = 'https://www.start.gg/create';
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
 * Helpers around what start.gg's API cannot do: creating events and
 * tournaments happens on start.gg, BetterStartGG detects the result and sets
 * up phases and stations from a template.
 */
@Component({
  selector: 'app-setup-create',
  imports: [FormsModule, DatePipe],
  template: `
    @if (overview(); as ov) {
      <section class="create">
        <h2>Add an event to {{ ov.name }}</h2>
        @switch (ev().step) {
          @case ('form') {
            <p class="muted">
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

    <section class="create">
      <h2>Next tournament in a series</h2>
      @if (series(); as list) {
        @if (active(); as a) {
          <div class="card">
            <strong>{{ a.next.name }}</strong>
            @if (a.next.startAt) {
              <span class="muted">Suggested date: {{ a.next.startAt * 1000 | date: 'EEE d MMM y, HH:mm' }}</span>
            }
            @switch (a.step) {
              @case ('waiting') {
                <p>
                  {{ a.copied ? 'Name copied.' : 'Name:' }} <code>{{ a.next.name }}</code>. Create the tournament on start.gg
                  (<a [href]="createUrl" target="_blank" rel="noopener">open start.gg again</a>). If start.gg offers to copy
                  "{{ a.next.templateName }}", use it: BetterStartGG fills in whatever is still missing.
                </p>
                <p class="muted">
                  Looking for it every 10 s.{{ a.checked ? ' Last check ' + (a.checked | date: 'HH:mm:ss') + '.' : '' }}
                </p>
                <form class="row" (ngSubmit)="foundTournament(link)">
                  <input name="link" [(ngModel)]="link" placeholder="Or paste its start.gg link" />
                  <button type="submit" class="alt" [disabled]="!link.trim() || busy()">Use link</button>
                </form>
              }
              @case ('found') {
                @if (a.plan; as plan) {
                  <p>Found <strong>{{ a.target?.name }}</strong>. Compared with {{ a.next.templateName }}:</p>
                  <ul class="plan">
                    @for (e of plan.events; track e.template.id) {
                      @if (!e.target) {
                        <li>☐ Add event <strong>{{ e.template.name }}</strong> on start.gg ({{ e.template.videogame?.displayName }}), then use "Add an event" here.</li>
                      } @else if (e.add.length) {
                        <li>＋ {{ e.target.name }}: add {{ describe(e.add) }}</li>
                      } @else {
                        <li class="muted">✓ {{ e.target.name }}</li>
                      }
                      @for (n of e.notes; track n) {
                        <li class="muted small">⚠ {{ e.target?.name }}: {{ n }}</li>
                      }
                    }
                    @if (plan.stations.length) {
                      <li>＋ Stations {{ plan.stations.join(', ') }}</li>
                    }
                  </ul>
                  <p class="muted small">
                    Applying switches BetterStartGG to {{ a.target?.name }}. Entry fees, registration and game settings stay on start.gg.
                  </p>
                  <p>
                    <button type="button" [disabled]="busy()" (click)="applyPreset()">Switch and apply</button>
                    <button type="button" class="ghost" (click)="closeSeries()">Cancel</button>
                  </p>
                }
              }
              @case ('done') {
                <p class="ok">{{ a.target?.name }} is set up.</p>
                @if (a.plan; as plan) {
                  @for (e of plan.events; track e.template.id) {
                    @if (!e.target) {
                      <p>☐ Still to do: add <strong>{{ e.template.name }}</strong> on start.gg, then "Add an event" above.</p>
                    }
                  }
                }
                <p><button type="button" class="ghost" (click)="closeSeries()">Close</button></p>
              }
            }
            @if (a.error) {
              <p class="error">{{ a.error }}</p>
            }
          </div>
        } @else {
          @for (n of list; track n.templateSlug) {
            <div class="card">
              <strong>{{ n.name }}</strong>
              <span class="muted">
                @if (n.startAt) { {{ n.startAt * 1000 | date: 'EEE d MMM' }} · }
                after {{ n.templateName }} · {{ n.count }} so far
              </span>
              <button type="button" (click)="startSeries(n)">Create on start.gg</button>
            </div>
          } @empty {
            <p class="muted">No numbered series among your tournaments ("Weekly 4", "Tournament #12" …).</p>
          }
        }
      } @else if (seriesError()) {
        <p class="error">{{ seriesError() }}</p>
      } @else {
        <p class="muted">Looking for series…</p>
      }
    </section>
  `,
  styles: `
    .create {
      margin-top: 2rem;
    }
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
    .card {
      display: grid;
      gap: 0.35rem;
      justify-items: start;
      padding: 0.75rem;
      margin-bottom: 0.5rem;
      background: var(--surface);
      border: 1px solid var(--border);
      border-radius: 8px;
      p {
        margin: 0.2rem 0;
      }
    }
    .plan {
      margin: 0.2rem 0;
      padding-left: 1.2rem;
      li {
        margin: 0.15rem 0;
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

  protected readonly createUrl = CREATE_URL;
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

  // --- Next in series ---
  protected readonly series = signal<SeriesNext[] | null>(null);
  protected readonly seriesError = signal('');
  protected link = '';
  protected readonly active = signal<SeriesState | null>(null);

  private readonly timers: Record<'event' | 'series', ReturnType<typeof setInterval> | undefined> = {
    event: undefined,
    series: undefined,
  };

  constructor() {
    void this.loadSeries();
    inject(DestroyRef).onDestroy(() => {
      this.stopPolling('event');
      this.stopPolling('series');
    });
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
    this.poll('event', () => this.checkEvent(ov.slug ?? ''));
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
      this.stopPolling('event');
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
    this.stopPolling('event');
    this.ev.set({ step: 'form', add: [], notes: [] });
  }

  // ---------------------------------------------------------------- series

  private async loadSeries() {
    try {
      this.series.set(await call<SeriesNext[]>('/api/setup/series'));
    } catch (err) {
      this.seriesError.set((err as Error).message);
    }
  }

  protected startSeries(n: SeriesNext) {
    window.open(CREATE_URL, '_blank', 'noopener');
    this.active.set({ next: n, step: 'waiting', copied: false });
    void copy(n.name).then((ok) => this.patch({ copied: ok }));
    void call<Overview>('/api/setup/lookup', { tournament: n.templateSlug })
      .then((t) => this.patch({ template: t }))
      .catch((err) => this.patch({ error: `Cannot read ${n.templateName}: ${(err as Error).message}` }));
    this.link = '';
    this.poll('series', () => this.checkTournament());
  }

  protected closeSeries() {
    this.stopPolling('series');
    this.active.set(null);
  }

  private patch(p: Partial<SeriesState>) {
    this.active.update((a) => (a ? { ...a, ...p } : a));
  }

  private async checkTournament() {
    const a = this.active();
    if (!a || a.step !== 'waiting') return;
    try {
      const { slug } = await call<{ slug: string }>('/api/setup/find-tournament', { name: a.next.name });
      if (slug) await this.foundTournament(slug);
      else this.patch({ checked: Date.now() });
    } catch (err) {
      this.patch({ checked: Date.now(), error: (err as Error).message });
    }
  }

  protected async foundTournament(slugOrLink: string) {
    const a = this.active();
    if (!a || a.step !== 'waiting') return;
    this.busy.set(true);
    try {
      const target = await call<Overview>('/api/setup/lookup', { tournament: slugOrLink.trim() });
      const template = a.template ?? (await call<Overview>('/api/setup/lookup', { tournament: a.next.templateSlug }));
      if (target.slug === template.slug) throw new Error(`That is ${template.name}, the previous one.`);
      this.stopPolling('series');
      this.patch({ step: 'found', template, target, plan: planPreset(template, target), error: undefined });
    } catch (err) {
      this.patch({ error: (err as Error).message });
    } finally {
      this.busy.set(false);
    }
  }

  /** Switches to the new tournament, then adds the missing phases and stations. */
  protected async applyPreset() {
    const a = this.active();
    if (!a?.target?.slug || !a.plan) return;
    this.busy.set(true);
    try {
      // Stations belong to the configured tournament, so switch first.
      await call('/api/setup', { tournamentSlug: a.target.slug, eventIds: [] });
      for (const e of a.plan.events) {
        if (e.target && e.add.length) await call('/api/setup/phases', { eventId: e.target.id, phases: e.add });
      }
      for (const n of a.plan.stations) await call('/api/stations', { number: n });
      this.patch({ step: 'done', error: undefined });
      this.use.emit({
        slug: a.target.slug,
        eventIds: a.plan.events.flatMap((e) => (e.target ? [e.target.id] : [])),
      });
    } catch (err) {
      this.patch({ error: (err as Error).message });
    } finally {
      this.busy.set(false);
    }
  }

  // ---------------------------------------------------------------- polling

  private poll(which: 'event' | 'series', fn: () => Promise<void>) {
    this.stopPolling(which);
    void fn();
    this.timers[which] = setInterval(() => void fn(), POLL_MS);
  }

  private stopPolling(which: 'event' | 'series') {
    clearInterval(this.timers[which]);
    this.timers[which] = undefined;
  }
}
