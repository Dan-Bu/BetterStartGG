import { Component, computed, inject, input, signal } from '@angular/core';
import { LiveService } from '../../core/live.service';
import { SessionService } from '../../core/session.service';
import { Bracket } from '../../bracket/bracket';

/**
 * Loads one phase group's sets (live) and renders its bracket. With
 * seedEdit, a TO can drag first-round players onto each other to swap seeds.
 */
@Component({
  selector: 'app-group-view',
  imports: [Bracket],
  template: `
    @if (seedEdit()) {
      <p class="hint" [class.error]="error()" role="status">
        {{ error() || (busy() ? 'Swapping seeds on start.gg…' : 'Seeding: drag a player onto another first-round player to swap them.') }}
      </p>
    }
    <app-bracket [sets]="sets()" [bracketType]="bracketType()" [seedEdit]="seedEdit() && !busy()" (seedSwap)="swap($event)" />
  `,
  styles: `
    .hint { margin: 0 0 .75rem; font-size: .9rem; color: var(--muted); }
    .hint.error { color: var(--bad); }
  `,
})
export class GroupView {
  private readonly live = inject(LiveService);
  private readonly session = inject(SessionService);
  readonly groupId = input.required<string>();
  readonly bracketType = input<string | null>(null);
  readonly phaseId = input<string>('');
  readonly seedEdit = input(false);

  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly sets = computed(() => this.live.setsOf(this.groupId()));

  protected async swap(ev: { from: string; to: string }) {
    this.busy.set(true);
    this.error.set('');
    const err = await this.session.post(`/api/phases/${encodeURIComponent(this.phaseId())}/swap`, {
      seed1: ev.from,
      seed2: ev.to,
    });
    this.busy.set(false);
    this.error.set(err);
  }
}
