import { Component, input, output, signal } from '@angular/core';

/**
 * "Start bracket": start.gg has no start button in its API, but calling a set
 * starts the bracket. The server calls the opening sets onto free stations.
 */
@Component({
  selector: 'app-start-bracket',
  template: `
    <button type="button" class="start" [disabled]="busy() || disabled()" [title]="disabled() ? disabledReason() : ''" (click)="start()">
      {{ busy() ? 'Starting…' : label() }}
    </button>
    @if (message()) {
      <span class="msg" [class.error]="failed()" role="status">{{ message() }}</span>
    }
  `,
  styles: `
    :host { display: inline-flex; gap: .6rem; align-items: center; flex-wrap: wrap; }
    .start { background: var(--ok); color: #04140d; }
    .start:hover:not(:disabled) { background: #5ee0b0; }
    .msg { font-size: .85rem; color: var(--ok); }
    .msg.error { color: var(--bad); }
  `,
})
export class StartBracket {
  /** Phase group IDs to start. */
  readonly groups = input.required<string[]>();
  readonly label = input('Start bracket');
  readonly disabled = input(false);
  readonly disabledReason = input('');
  readonly started = output<number>();

  protected readonly busy = signal(false);
  protected readonly message = signal('');
  protected readonly failed = signal(false);

  protected async start() {
    const n = this.groups().length;
    const what = n > 1 ? `${n} pools` : 'this bracket';
    if (!confirm(`Start ${what}?\n\nSeeding is locked from now on. The first matches are called to free stations; the rest wait on the TO dashboard.`)) {
      return;
    }
    this.busy.set(true);
    this.message.set('');
    this.failed.set(false);
    let called = 0;
    for (const g of this.groups()) {
      try {
        const res = await fetch(`/api/groups/${encodeURIComponent(g)}/start`, { method: 'POST' });
        const body = await res.json().catch(() => ({}));
        if (!res.ok) {
          this.failed.set(true);
          this.message.set(body.error ?? `Error ${res.status}`);
          break;
        }
        called += body.called ?? 0;
      } catch {
        this.failed.set(true);
        this.message.set('Cannot reach the Callout laptop.');
        break;
      }
    }
    this.busy.set(false);
    if (!this.failed()) {
      this.message.set(`Started: ${called} match${called === 1 ? '' : 'es'} called. start.gg follows within a minute.`);
      this.started.emit(called);
    }
  }
}
