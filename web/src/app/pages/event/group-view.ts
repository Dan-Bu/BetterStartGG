import { Component, computed, inject, input } from '@angular/core';
import { LiveService } from '../../core/live.service';
import { Bracket } from '../../bracket/bracket';

/** Loads one phase group's sets (live) and renders its bracket. */
@Component({
  selector: 'app-group-view',
  imports: [Bracket],
  template: `<app-bracket [sets]="sets()" [bracketType]="bracketType()" />`,
})
export class GroupView {
  private readonly live = inject(LiveService);
  readonly groupId = input.required<string>();
  readonly bracketType = input<string | null>(null);

  protected readonly sets = computed(() => this.live.setsOf(this.groupId()));
}
