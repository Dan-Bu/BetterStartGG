import { Component, computed, inject, input, linkedSignal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { LiveService } from '../../core/live.service';
import { SessionService } from '../../core/session.service';
import { PhaseGroupInfo, PhaseInfo } from '../../core/models';
import { GroupView } from './group-view';
import { StartBracket } from '../../shared/start-bracket';

@Component({
  selector: 'app-event',
  imports: [GroupView, RouterLink, StartBracket],
  template: `
    @if (event(); as e) {
      @if (live.events().length > 1) {
        <nav class="switch" aria-label="Events">
          @for (x of live.events(); track x.id) {
            <a [routerLink]="['/event', x.id]" [class.active]="x.id === e.id">{{ x.name }}</a>
          }
        </nav>
      }
      <h1>{{ e.name }}</h1>
      <p class="sub">{{ e.videogame?.displayName }}{{ e.videogame?.displayName ? ' · ' : '' }}{{ e.numEntrants }} entrants</p>
      <nav class="tabs">
        @for (p of phases(); track p.id) {
          <button [class.active]="p.id === phase()?.id" (click)="phaseId.set(p.id)">{{ p.name }}</button>
        }
        @if (session.isTO() && phase(); as ph) {
          <a class="seeding" [routerLink]="['/event', e.id, 'seeding', ph.id]">Seeding list</a>
          @if (startable().length) {
            <app-start-bracket
              [groups]="startable()"
              [label]="startable().length > 1 ? 'Start all pools' : 'Start bracket'"
            />
          }
        }
      </nav>
      @if (groups().length > 1) {
        <nav class="tabs small">
          @for (g of groups(); track g.id) {
            <button [class.active]="g.id === group()?.id" (click)="groupId.set(g.id)">Pool {{ g.displayIdentifier }}</button>
          }
        </nav>
      }
      @if (waitingFor(); as from) {
        <p class="waiting">Players come from <strong>{{ from }}</strong>. This bracket fills in when that phase is done.</p>
      }
      @if (group(); as g) {
        <app-group-view
          [groupId]="g.id"
          [bracketType]="g.bracketType ?? phase()?.bracketType ?? null"
          [phaseId]="phase()?.id ?? ''"
          [seedEdit]="seedEdit()"
          [canReport]="session.isTO() && !seedEdit() && !waitingFor()"
        />
      }
    } @else {
      <p class="muted">Event not found (or not selected for this venue).</p>
    }
  `,
  styles: `
    h1 { margin-bottom: .15rem; }
    .sub { margin: 0 0 1rem; color: var(--muted); font-size: .9rem; }
    /* Phones: hop between events (the top bar has them on wide screens). */
    .switch { display: none; gap: .4rem; overflow-x: auto; margin: 0 0 1rem; padding-bottom: .2rem; scrollbar-width: none; }
    .switch a { flex: none; padding: .4rem .85rem; border-radius: 999px; border: 1px solid var(--border); background: var(--surface);
                color: var(--muted); text-decoration: none; font-size: .85rem; font-weight: 600; white-space: nowrap; }
    .switch a.active { color: var(--text); border-color: rgb(123 107 255 / .55); background: var(--accent-soft); }
    @media (max-width: 48rem) { .switch { display: flex; } }
    .tabs { display: flex; gap: 0.25rem; flex-wrap: wrap; margin-bottom: 1rem; }
    .tabs button { min-height: 2rem; background: var(--surface); border: 1px solid var(--border); color: var(--muted); padding: .35rem .95rem;
                   border-radius: 999px; font-weight: 600; font-size: .875rem; }
    .tabs button:hover:not(:disabled) { background: var(--surface-2); border-color: var(--border-strong); color: var(--text); }
    .tabs button.active, .tabs button.active:hover:not(:disabled) { border-color: rgb(123 107 255 / .55); background: var(--accent-soft); color: var(--text); }
    .tabs.small button { min-height: 1.75rem; font-size: .8rem; padding: .2rem .75rem; }
    .waiting { margin: 0 0 1rem; padding: .6rem .8rem; border: 1px solid var(--border); border-radius: var(--radius); background: var(--surface); color: var(--muted); }
    .waiting strong { color: var(--text); }
    .seeding { margin-left: auto; align-self: center; font-size: .9rem; }
  `,
})
export class EventPage {
  protected readonly live = inject(LiveService);
  protected readonly session = inject(SessionService);
  readonly eventId = input.required<string>();

  protected readonly event = computed(() => this.live.events().find((e) => e.id === this.eventId()) ?? null);
  protected readonly phases = computed<PhaseInfo[]>(() =>
    [...(this.event()?.phases ?? [])].sort((a, b) => (a.phaseOrder ?? 0) - (b.phaseOrder ?? 0)),
  );
  protected readonly phaseId = linkedSignal(() => this.phases()[0]?.id ?? '');
  protected readonly phase = computed(() => this.phases().find((p) => p.id === this.phaseId()) ?? null);
  protected readonly groups = computed<PhaseGroupInfo[]>(() => this.phase()?.phaseGroups?.nodes ?? []);
  protected readonly groupId = linkedSignal(() => this.groups()[0]?.id ?? '');
  protected readonly group = computed(() => this.groups().find((g) => g.id === this.groupId()) ?? null);
  /**
   * A later phase whose players come from an earlier one (pools → bracket)
   * and nobody has arrived yet: the name of the phase it waits for.
   */
  protected readonly waitingFor = computed(() => {
    const ph = this.phase();
    const i = ph ? this.phases().indexOf(ph) : -1;
    if (!ph || i <= 0 || ph.state !== 'CREATED') return null;
    const sets = this.groups().flatMap((g) => this.live.setsOf(g.id));
    if (sets.some((s) => s.slots?.some((sl) => sl.entrant))) return null;
    return this.phases()[i - 1].name ?? 'the previous phase';
  });
  /** Unstarted groups of the phase, for "Start bracket". */
  protected readonly startable = computed(() =>
    this.phase()?.state === 'CREATED' && !this.waitingFor()
      ? this.groups().filter((g) => (g.state ?? 1) === 1).map((g) => g.id)
      : [],
  );
  /** TOs can swap seeds in the bracket until the phase starts. */
  protected readonly seedEdit = computed(
    () =>
      this.session.isTO() && this.phase()?.state === 'CREATED' && (this.group()?.state ?? 1) === 1 && !this.waitingFor(),
  );
}
