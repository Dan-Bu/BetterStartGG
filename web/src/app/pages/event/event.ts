import { Component, computed, inject, input, linkedSignal } from '@angular/core';
import { LiveService } from '../../core/live.service';
import { PhaseGroupInfo, PhaseInfo } from '../../core/models';
import { GroupView } from './group-view';

@Component({
  selector: 'app-event',
  imports: [GroupView],
  template: `
    @if (event(); as e) {
      <h1>{{ e.name }}</h1>
      <nav class="tabs">
        @for (p of phases(); track p.id) {
          <button [class.active]="p.id === phase()?.id" (click)="phaseId.set(p.id)">{{ p.name }}</button>
        }
      </nav>
      @if (groups().length > 1) {
        <nav class="tabs small">
          @for (g of groups(); track g.id) {
            <button [class.active]="g.id === group()?.id" (click)="groupId.set(g.id)">Pool {{ g.displayIdentifier }}</button>
          }
        </nav>
      }
      @if (group(); as g) {
        <app-group-view [groupId]="g.id" [bracketType]="g.bracketType ?? phase()?.bracketType ?? null" />
      }
    } @else {
      <p class="muted">Event not found (or not selected for this venue).</p>
    }
  `,
  styles: `
    .tabs { display: flex; gap: 0.25rem; flex-wrap: wrap; margin-bottom: 1rem; }
    .tabs button { background: var(--surface); border: 1px solid var(--border); color: var(--text); padding: 0.4rem 0.9rem; border-radius: 999px; cursor: pointer; }
    .tabs button.active { border-color: var(--accent); background: color-mix(in srgb, var(--accent) 20%, var(--surface)); }
    .tabs.small button { font-size: 0.85rem; padding: 0.25rem 0.7rem; }
  `,
})
export class EventPage {
  private readonly live = inject(LiveService);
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
}
