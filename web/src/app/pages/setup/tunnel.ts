import { Component, computed, inject, signal } from '@angular/core';
import { LiveService } from '../../core/live.service';
import { SessionService } from '../../core/session.service';

/** Switch for internet access (Cloudflare quick tunnel) on the setup page. */
@Component({
  selector: 'app-tunnel-settings',
  template: `
    <section class="tunnel">
      <h2>Players from anywhere</h2>
      <p class="muted">
        Lets players report results and play the ladder over mobile data, not only on the venue Wi-Fi.
        BetterStartGG opens a free Cloudflare tunnel (no account needed) and shows its address and QR code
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
        Needs internet at the venue. The address changes every time BetterStartGG starts. The first time, BetterStartGG
        downloads Cloudflare's <code>cloudflared</code> (about 40 MB) into its data folder.
      </p>
    </section>
  `,
  styles: `
    .tunnel { margin: 1.5rem 0; }
    .switch { display: flex; align-items: center; gap: .6rem; font-weight: 600; }
    .switch input { width: 1.2rem; height: 1.2rem; }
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
        return 'Downloading cloudflared…';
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
