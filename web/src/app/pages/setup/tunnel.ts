import { Component, computed, inject, signal } from '@angular/core';
import { LiveService } from '../../core/live.service';
import { SessionService } from '../../core/session.service';

/** Switch for internet access (Cloudflare quick tunnel) on the setup page. */
@Component({
  selector: 'app-tunnel-settings',
  template: `
    <section class="section-card tunnel">
      <h2>Players from anywhere</h2>
      <p class="lead">
        Lets players play the ladder and join events over mobile data, not only on the venue Wi-Fi.
        Callout opens a free Cloudflare tunnel (no account needed) and shows its address and QR code
        on the home page and the projector. TO tools stay on the venue network.
      </p>
      <label class="switch">
        <input type="checkbox" [checked]="enabled()" [disabled]="busy()" (change)="set($any($event.target).checked)" />
        <span>{{ enabled() ? 'On' : 'Off' }}</span>
        <span class="state" [class]="t()?.state">{{ stateText() }}</span>
      </label>
      @if (t()?.url && t()?.state === 'running') {
        <p>Address: <a [href]="t()!.url" target="_blank" rel="noopener"><code>{{ t()!.url }}</code></a></p>
      }
      @if (t()?.error) {
        <p class="error">{{ t()!.error }}</p>
      }
      @if (error()) {
        <p class="error">{{ error() }}</p>
      }
      <p class="muted small">
        Needs internet at the venue. The address changes every time Callout starts. The first time, Callout
        downloads Cloudflare's <code>cloudflared</code> (about 40 MB) into its data folder.
      </p>
    </section>
  `,
  styles: `
    .switch { display: flex; align-items: center; gap: .6rem; font-weight: 600; }
    /* Checkbox drawn as a switch. */
    .switch input { appearance: none; position: relative; width: 2.6rem; height: 1.5rem; border-radius: 999px; flex: none;
                    background: var(--surface-2); border: 1px solid var(--border-strong); transition: background-color var(--ease), border-color var(--ease); }
    .switch input::after { content: ''; position: absolute; top: 2px; left: 2px; width: calc(1.5rem - 6px); height: calc(1.5rem - 6px);
                           border-radius: 50%; background: var(--muted); transition: transform var(--ease), background-color var(--ease); }
    .switch input:checked { background: var(--accent); border-color: var(--accent); }
    .switch input:checked::after { transform: translateX(1.1rem); background: #fff; }
    .switch input:focus-visible { outline: none; box-shadow: var(--ring); }
    .state { font-weight: normal; color: var(--muted); }
    .state.running { color: var(--ok); }
    .state.error { color: var(--bad); }
    .small { font-size: .85rem; }
  `,
})
export class TunnelSettings {
  private readonly live = inject(LiveService);
  private readonly session = inject(SessionService);
  protected readonly t = this.live.tunnel;
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly enabled = computed(() => !!this.t()?.enabled);

  protected readonly stateText = computed(() => {
    switch (this.t()?.state) {
      case 'downloading':
        return `Downloading cloudflared… ${this.t()?.progress ?? ''}`.trim();
      case 'starting':
        return 'Starting…';
      case 'running':
        return 'Running';
      case 'error':
        return 'Problem, retrying';
      default:
        return '';
    }
  });

  protected async set(on: boolean) {
    this.busy.set(true);
    this.error.set('');
    const err = await this.session.post('/api/tunnel', { enabled: on });
    this.busy.set(false);
    if (err) this.error.set(err);
  }
}
