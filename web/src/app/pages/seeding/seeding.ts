import { Component, DestroyRef, computed, effect, inject, input, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { LiveService } from '../../core/live.service';
import { SessionService } from '../../core/session.service';
import { PhaseSeeds, Seed } from '../../core/models';
import { StartBracket } from '../../shared/start-bracket';
import { AddPlayer } from './add-player';

/**
 * Seeding list of one phase: drag rows (or use ↑/↓, or type a number) and
 * save the new order to start.gg. Only before the phase has started.
 */
@Component({
  selector: 'app-seeding',
  imports: [RouterLink, StartBracket, AddPlayer],
  template: `
    <p><a [routerLink]="['/event', eventId()]">← {{ eventName() }}</a></p>
    <h1>Seeding · {{ phaseName() }}</h1>

    @if (!session.isTO()) {
      <p class="muted">Only tournament organizers can change seeding.</p>
    } @else if (error() && !data()) {
      <p class="error">{{ error() }}</p>
    } @else if (!data()) {
      <p class="muted">Loading seeds from start.gg…</p>
    } @else {
      @if (!data()!.editable) {
        <p class="muted">This phase has started on start.gg, so its seeding can no longer change.</p>
      } @else {
        <div class="bar">
          <button type="button" [disabled]="!dirty() || busy()" (click)="save()">{{ busy() ? 'Saving…' : 'Save to start.gg' }}</button>
          <button type="button" class="ghost" [disabled]="!dirty() || busy()" (click)="revert()">Undo changes</button>
          <button type="button" class="ghost" [disabled]="busy()" (click)="reload()">Reload seeds</button>
          <app-start-bracket
            [groups]="unstartedGroups()"
            [label]="unstartedGroups().length > 1 ? 'Start all pools' : 'Start bracket'"
            [disabled]="dirty() || !unstartedGroups().length"
            [disabledReason]="dirty() ? 'Save the seeding first' : 'Nothing to start'"
            (started)="reload()"
          />
          <span class="muted small">
            {{ dirty() ? movedCount() + ' moved, not saved yet' : 'Drag players, use the arrows, or type a new seed number.' }}
          </span>
        </div>
      }
      @if (error()) {
        <p class="error" role="alert">{{ error() }}</p>
      }
      @if (saved()) {
        <p class="ok" role="status">Saved. The bracket shows the new seeding; start.gg's own page catches up within a minute.</p>
      }

      <ol class="list" [class.locked]="!data()!.editable">
        @for (s of order(); track s.id; let i = $index) {
          <li
            [class.moved]="s.seedNum !== i + 1"
            [class.over]="overIndex() === i"
            [attr.draggable]="data()!.editable"
            (dragstart)="dragStart($event, i)"
            (dragover)="dragOver($event, i)"
            (dragleave)="overIndex.set(null)"
            (drop)="drop($event, i)"
            (dragend)="overIndex.set(null)"
          >
            <span class="grip" aria-hidden="true">⋮⋮</span>
            @if (data()!.editable) {
              <input
                class="num"
                type="number"
                min="1"
                [max]="order().length"
                [value]="i + 1"
                (change)="moveTo(i, $any($event.target).valueAsNumber)"
                [attr.aria-label]="'Seed of ' + s.name"
              />
            } @else {
              <span class="num">{{ i + 1 }}</span>
            }
            <span class="name">{{ s.name }}</span>
            @if (s.seedNum !== i + 1) {
              <span class="was muted small">was {{ s.seedNum }}</span>
            }
            @if (pools()) {
              <span class="muted small">Pool {{ poolLabel(s.groupId) }}</span>
            }
            @if (data()!.editable) {
              <span class="arrows">
                <button type="button" class="ghost" [disabled]="i === 0" (click)="move(i, i - 1)" aria-label="Move up">↑</button>
                <button type="button" class="ghost" [disabled]="i === order().length - 1" (click)="move(i, i + 1)" aria-label="Move down">↓</button>
              </span>
            }
          </li>
        }
      </ol>
      @if (pools()) {
        <p class="muted small">Pools are filled by seed number when you save; start.gg decides who goes into which pool.</p>
      }
      @if (data()!.editable && isFirstPhase()) {
        <app-add-player [eventId]="eventId()" [team]="(event()?.teamRosterSize?.maxPlayers ?? 1) > 1" [tournamentSlug]="live.snapshot()?.config?.tournamentSlug ?? ''" [taken]="seedNames()" (added)="reloadSoon()" />
      }
    }
  `,
  styles: `
    .bar { display: flex; gap: .6rem; align-items: center; flex-wrap: wrap; margin-bottom: .8rem; }
    .small { font-size: .85rem; }
    .ok { color: var(--ok); }
    .list { list-style: none; padding: 0; margin: 0; max-width: 40rem; }
    li { display: flex; align-items: center; gap: .6rem; padding: .4rem .6rem; border: 1px solid var(--border);
         border-radius: var(--radius-sm); margin-bottom: .3rem; background: var(--surface); cursor: grab;
         transition: border-color var(--ease), background-color var(--ease); }
    li:hover { border-color: var(--border-strong); }
    .locked li { cursor: default; }
    .locked .grip { visibility: hidden; }
    li.moved { border-color: rgb(123 107 255 / .6); background: var(--accent-soft); }
    li.over { border-top: 3px solid var(--accent); }
    .grip { color: var(--muted); }
    .num { width: 3.6rem; min-height: 1.9rem; text-align: right; font-variant-numeric: tabular-nums; padding: .2rem .45rem; }
    .name { flex: 1; font-weight: 600; }
    .arrows { display: flex; gap: .25rem; }
    .arrows button { min-height: 1.9rem; padding: .2rem .55rem; }
  `,
})
export class SeedingPage {
  protected readonly live = inject(LiveService);
  protected readonly session = inject(SessionService);
  readonly eventId = input.required<string>();
  readonly phaseId = input.required<string>();

  protected readonly data = signal<PhaseSeeds | null>(null);
  protected readonly order = signal<Seed[]>([]);
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly saved = signal(false);
  protected readonly overIndex = signal<number | null>(null);
  private dragFrom = -1;

  protected readonly event = computed(() => this.live.events().find((e) => e.id === this.eventId()) ?? null);
  protected readonly eventName = computed(() => this.event()?.name ?? 'Event');
  private readonly phase = computed(() => this.event()?.phases?.find((p) => p.id === this.phaseId()) ?? null);
  protected readonly phaseName = computed(() => this.phase()?.name ?? '');
  private readonly groups = computed(() => this.phase()?.phaseGroups?.nodes ?? []);
  protected readonly pools = computed(() => this.groups().length > 1);
  protected readonly seedNames = computed(() => this.order().map((s) => s.name));
  protected readonly unstartedGroups = computed(() => this.groups().filter((g) => (g.state ?? 1) === 1).map((g) => g.id));
  /** New entrants are seeded into the first phase. */
  protected readonly isFirstPhase = computed(() => {
    const order = (this.event()?.phases ?? []).map((p) => p.phaseOrder ?? 0);
    return (this.phase()?.phaseOrder ?? 0) <= Math.min(...order);
  });
  private reloadTimers: ReturnType<typeof setTimeout>[] = [];
  protected readonly dirty = computed(() => this.order().some((s, i) => s.seedNum !== i + 1));
  protected readonly movedCount = computed(() => this.order().filter((s, i) => s.seedNum !== i + 1).length);

  constructor() {
    inject(DestroyRef).onDestroy(() => this.reloadTimers.forEach(clearTimeout));
    effect(() => {
      if (this.session.isTO()) void this.load(this.phaseId());
    });
  }

  private async load(phaseId: string) {
    this.error.set('');
    try {
      const res = await fetch(`/api/phases/${encodeURIComponent(phaseId)}/seeds`);
      const body = await res.json();
      if (!res.ok) {
        this.error.set(body.error ?? `Error ${res.status}`);
        return;
      }
      this.data.set(body);
      this.order.set(body.seeds);
    } catch {
      this.error.set('Cannot reach the Callout laptop.');
    }
  }

  protected reload() {
    if (this.dirty() && !confirm('Discard unsaved seeding changes?')) return;
    void this.load(this.phaseId());
  }

  /** start.gg shows a new registration in the seeding after up to a minute. */
  protected reloadSoon() {
    this.reloadTimers.forEach(clearTimeout);
    this.reloadTimers = [20_000, 65_000].map((ms) =>
      setTimeout(() => {
        if (!this.dirty()) void this.load(this.phaseId());
      }, ms),
    );
  }

  protected poolLabel(groupId: string) {
    return this.groups().find((g) => g.id === groupId)?.displayIdentifier ?? '?';
  }

  protected move(from: number, to: number) {
    if (to < 0 || to >= this.order().length || from === to) return;
    this.saved.set(false);
    this.order.update((list) => {
      const next = [...list];
      const [s] = next.splice(from, 1);
      next.splice(to, 0, s);
      return next;
    });
  }

  protected moveTo(from: number, seed: number) {
    if (Number.isFinite(seed)) this.move(from, Math.min(Math.max(1, Math.round(seed)), this.order().length) - 1);
  }

  protected revert() {
    const d = this.data();
    if (d) this.order.set(d.seeds);
    this.error.set('');
  }

  protected async save() {
    this.busy.set(true);
    this.error.set('');
    const err = await this.session.post(`/api/phases/${encodeURIComponent(this.phaseId())}/seeding`, {
      order: this.order().map((s) => s.id),
    });
    this.busy.set(false);
    if (err) {
      this.error.set(err);
      return;
    }
    // The saved order is the new baseline.
    const next = this.order().map((s, i) => ({ ...s, seedNum: i + 1 }));
    this.order.set(next);
    this.data.update((d) => (d ? { ...d, seeds: next } : d));
    this.saved.set(true);
  }

  protected dragStart(e: DragEvent, i: number) {
    if (!this.data()?.editable) return;
    this.dragFrom = i;
    e.dataTransfer?.setData('text/plain', String(i));
    if (e.dataTransfer) e.dataTransfer.effectAllowed = 'move';
  }

  protected dragOver(e: DragEvent, i: number) {
    if (this.dragFrom < 0) return;
    e.preventDefault();
    this.overIndex.set(i);
  }

  protected drop(e: DragEvent, i: number) {
    e.preventDefault();
    this.overIndex.set(null);
    if (this.dragFrom >= 0) this.move(this.dragFrom, i);
    this.dragFrom = -1;
  }
}
